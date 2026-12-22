package agent

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gopherconjp/discord-agent/internal/store"
)

type Msg struct {
	ChannelID string
	ID        string
	Text      string
	ReplyTo   *store.Event
	Recent    []store.Event
}

const help = "使えるコマンド:\n- `!board` 開いている項目の一覧\n- `!reflect` 未処理の通知を今すぐ消化\n- `!skip` 消化が止まっている発言を飛ばす\n- `!reset` 会話を新しく始める\n- それ以外は、そのままエージェントへの依頼になります（チャンネルでは bot をメンションして頼む）"

func (a *Agent) Converse(ctx context.Context, m Msg) error {
	switch strings.TrimSpace(m.Text) {
	case "!help":
		return a.chat.Send(ctx, m.ChannelID, m.ID, help)
	case "!board":
		return a.chat.Send(ctx, m.ChannelID, m.ID, a.boardSummary())
	case "!skip":
		link, err := a.skip()
		if err != nil {
			return err
		}
		if link == "" {
			return a.chat.Send(ctx, m.ChannelID, m.ID, "止まっている発言はありません。")
		}
		a.RequestReflect()
		return a.chat.Send(ctx, m.ChannelID, m.ID, "飛ばしました: "+link)
	case "!reflect":
		a.RequestReflect()
		return a.chat.Ack(ctx, m.ChannelID, m.ID)
	case "!reset":
		a.submitOrLog(ctx, func(ctx context.Context) {
			a.updateSession(func(s *store.State) {
				delete(s.Sessions, m.ChannelID)
				delete(s.Handoffs, m.ChannelID)
			})
			a.send(ctx, m.ChannelID, m.ID, "会話を新しく始めます。")
		})
		return nil
	}
	if err := a.chat.Ack(ctx, m.ChannelID, m.ID); err != nil {
		a.log.Warn("ack", "err", err)
	}
	a.convMu.Lock()
	queued := len(a.conv[m.ChannelID]) > 0
	a.conv[m.ChannelID] = append(a.conv[m.ChannelID], m)
	a.convMu.Unlock()
	if !queued {
		a.submitOrLog(ctx, func(ctx context.Context) { a.converse(ctx, m.ChannelID) })
	}
	return nil
}

func (a *Agent) converse(ctx context.Context, where string) {
	a.convMu.Lock()
	msgs := a.conv[where]
	delete(a.conv, where)
	a.convMu.Unlock()
	if len(msgs) == 0 {
		return
	}
	last := msgs[len(msgs)-1]
	var session, handoff string
	a.st.View(func(s store.State) { session, handoff = s.Sessions[where], s.Handoffs[where] })
	if session != "" {
		handoff = ""
	}
	var board []store.Item
	if where == "" && !isSlashCommand(msgs) {
		board = a.openBoard()
	}
	stop := a.typing(ctx, where)
	res, err := a.runAgent(ctx, conversePrompt(where != "", handoff, board, msgs), session)
	stop()
	if err != nil {
		a.send(ctx, where, last.ID, "うまく動きませんでした（`!reset` で会話を新しく始められます）: "+err.Error())
		return
	}
	a.updateSession(func(s *store.State) {
		s.Sessions[where] = res.SessionID
		delete(s.Handoffs, where)
	})
	reply := strings.TrimSpace(res.Text)
	if where == "" {
		reply = a.closeFromReply(ctx, reply)
	}
	if reply == "" {
		reply = "（返事が空でした）"
	}
	a.send(ctx, where, last.ID, reply)
	if res.ContextUsed >= a.cfg.Claude.RotateAt {
		a.rotate(ctx, where, res.SessionID)
	}
}

func isSlashCommand(msgs []Msg) bool {
	return len(msgs) == 1 && strings.HasPrefix(msgs[0].Text, "/")
}

func (a *Agent) openBoard() []store.Item {
	var out []store.Item
	a.st.View(func(s store.State) {
		for _, it := range boardFor(s, a.now(), false) {
			out = append(out, store.Item{ID: it.ID, Kind: it.Kind, Status: it.Status, Title: it.Title})
		}
	})
	return out
}

type closing struct {
	id     int
	reason string
}

var closeItemRE = regexp.MustCompile(`^` + closeItem + `\s+#?(\d+)(?:\s+(.*))?$`)

func splitClosings(reply string) (string, []closing) {
	lines := strings.Split(strings.TrimSpace(reply), "\n")
	var out []closing
	for len(lines) > 0 {
		line := strings.TrimSpace(lines[len(lines)-1])
		if line != "" {
			m := closeItemRE.FindStringSubmatch(line)
			if m == nil {
				break
			}
			id, err := strconv.Atoi(m[1])
			if err != nil {
				break
			}
			out = append(out, closing{id: id, reason: m[2]})
		}
		lines = lines[:len(lines)-1]
	}
	slices.Reverse(out)
	return strings.Join(lines, "\n"), out
}

func (a *Agent) closeFromReply(ctx context.Context, reply string) string {
	text, closings := splitClosings(reply)
	if len(closings) == 0 {
		return reply
	}
	var b strings.Builder
	b.WriteString(text)
	for _, c := range closings {
		it, ok := a.changeItem(ctx, c.id, func(it *store.Item) bool {
			if it.Status != store.StatusOpen && it.Status != store.StatusFailed {
				return false
			}
			it.Status = store.StatusDone
			it.Result = "会話で済ませた"
			if c.reason != "" {
				it.Result += ": " + oneLine(c.reason)
			}
			return true
		})
		a.log.Info("close from conversation", "item", c.id, "closed", ok, "reason", c.reason)
		if ok {
			fmt.Fprintf(&b, "\n✅ ボードの #%d「%s」を閉じました。", it.ID, it.Title)
		} else {
			fmt.Fprintf(&b, "\n⚠️ ボードの #%d は閉じられませんでした（開いている項目ではありません）。", c.id)
		}
	}
	return strings.TrimSpace(b.String())
}

const typingEvery = 8 * time.Second

func (a *Agent) typing(ctx context.Context, channelID string) func() {
	ctx, cancel := context.WithCancel(ctx)
	var wg sync.WaitGroup
	wg.Go(func() {
		tick := time.NewTicker(typingEvery)
		defer tick.Stop()
		for {
			if err := a.chat.Typing(ctx, channelID); err != nil && ctx.Err() == nil {
				a.log.Debug("typing", "err", err)
			}
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
			}
		}
	})
	return func() {
		cancel()
		wg.Wait()
	}
}

const handoffPrompt = `会話が長くなったので、ここで新しい会話に引き継ぐ。次の会話の始めに渡す引き継ぎを書く。
- 進めている作業と、その次の一手
- 決まったこと・オーナーの好み（知見メモに書くべきものは、ここで notes.md にも書いておく）
- まだ答えていない依頼・確認待ちのこと
経緯は書かず、箇条書きで 20 行まで。返事は引き継ぎの本文だけにする（オーナーには送られない）。`

func (a *Agent) rotate(ctx context.Context, where, session string) {
	res, err := a.runAgent(ctx, handoffPrompt, session)
	text := strings.TrimSpace(res.Text)
	if err != nil || text == "" {
		a.log.Warn("handoff", "where", where, "err", err)
		return
	}
	a.updateSession(func(s *store.State) {
		delete(s.Sessions, where)
		s.Handoffs[where] = text
	})
	a.log.Info("rotated conversation", "where", where, "context_used", fmt.Sprintf("%.2f", res.ContextUsed))
}

func conversePrompt(inChannel bool, handoff string, board []store.Item, msgs []Msg) string {
	var b strings.Builder
	if handoff != "" {
		section(&b, "前の会話からの引き継ぎ", handoff)
	}
	if len(board) > 0 {
		section(&b, "ボードの開いている項目（番号と題名）", wrapExternal(boardViews(board)))
	}
	last := msgs[len(msgs)-1]
	if inChannel {
		b.WriteString("チャンネルで bot が呼ばれた。返事はそのチャンネルの依頼への返信になり、運営メンバーも読む。\n\n")
		if len(last.Recent) > 0 {
			section(&b, "このチャンネルの直近の発言（古い順）", wrapExternal(eventViews(last.Recent)))
		}
	}
	var replied []store.Event
	for _, m := range msgs {
		if m.ReplyTo != nil {
			replied = append(replied, *m.ReplyTo)
		}
	}
	if len(replied) > 0 {
		section(&b, "オーナーが返信した先の発言", wrapExternal(eventViews(replied)))
	}
	if b.Len() == 0 && len(msgs) == 1 {
		return last.Text
	}
	if len(msgs) == 1 {
		section(&b, "オーナーからの依頼", last.Text)
		return b.String()
	}
	var req strings.Builder
	for i, m := range msgs {
		fmt.Fprintf(&req, "(%d) %s\n", i+1, m.Text)
	}
	section(&b, "オーナーからの依頼（続けて届いた順。まとめて1通で返す）", req.String())
	return b.String()
}

func (a *Agent) submitOrLog(ctx context.Context, job func(context.Context)) {
	if !a.submit(ctx, job) {
		a.log.Warn("shutting down; dropped a conversation")
	}
}

func (a *Agent) updateSession(fn func(*store.State)) {
	if err := a.st.Update(func(s *store.State) error { fn(s); return nil }); err != nil {
		a.log.Error("save session", "err", err)
	}
}

func (a *Agent) send(ctx context.Context, channelID, replyTo, text string) {
	if err := a.chat.Send(ctx, channelID, replyTo, text); err != nil {
		a.log.Error("send", "err", err)
	}
}
