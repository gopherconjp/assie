package agent

import (
	"context"
	"fmt"
	"strings"

	"github.com/gopherconjp/discord-agent/internal/store"
)

// Msg はオーナーからの依頼1通。
type Msg struct {
	// ChannelID は依頼を受けた場所。DM なら空、チャンネルで呼ばれたらそのチャンネル（スレッド）の ID。
	// 返事はそこへ送り、会話もそこごとに続ける。
	ChannelID string
	ID        string
	Text      string
	// ReplyTo はオーナーが返信した先の発言。ボードの項目への返信なら、その項目の内容。
	ReplyTo *store.Event
	// Recent はチャンネルで呼ばれたときの、そのチャンネルの直近の発言（古い順）。
	Recent []store.Event
}

const help = "使えるコマンド:\n- `!board` 開いている項目の一覧\n- `!reflect` 未処理の通知を今すぐ消化\n- `!skip` 消化が止まっている発言を飛ばす\n- `!reset` 会話を新しく始める\n- それ以外は、そのままエージェントへの依頼になります（チャンネルでは bot をメンションして頼む）"

// Converse はオーナーからの依頼を扱う。コマンドはその場で返し、それ以外は作業列に積んで本体に渡す。
// 前の作業を待つあいだに同じ場所へ届いた依頼は、1回にまとめて返す。外すと、続けて送った依頼に1通ずつ返事が来て、
// 古い前提の返事と新しい返事が続けて届く。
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
		// 作業列に積み、動いている会話が終わってから消す。外すと、終わった会話が古い会話 ID を書き戻す。
		a.submitOrLog(ctx, func(ctx context.Context) {
			a.updateSession(func(s *store.State) {
				delete(s.Sessions, m.ChannelID)
				delete(s.Handoffs, m.ChannelID)
			})
			a.send(ctx, m.ChannelID, m.ID, "会話を新しく始めます。")
		})
		return nil
	}
	// 作業に入る前に、受け取ったことを返す。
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

// converse は where で待っている依頼をまとめて本体に渡し、最後の依頼に返事をする。作業列（work）の中から呼ぶ。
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
	res, err := a.runAgent(ctx, conversePrompt(where != "", handoff, msgs), session)
	if err != nil {
		// やり直しは自動でしない。途中まで外へ手を動かしていると、二重に実行してしまう。
		a.send(ctx, where, last.ID, "うまく動きませんでした（`!reset` で会話を新しく始められます）: "+err.Error())
		return
	}
	a.updateSession(func(s *store.State) {
		s.Sessions[where] = res.SessionID
		delete(s.Handoffs, where)
	})
	reply := strings.TrimSpace(res.Text)
	if reply == "" {
		reply = "（返事が空でした）"
	}
	a.send(ctx, where, last.ID, reply)
	if res.ContextUsed >= a.cfg.Claude.RotateAt {
		a.rotate(ctx, where, res.SessionID)
	}
}

const handoffPrompt = `会話が長くなったので、ここで新しい会話に引き継ぐ。次の会話の始めに渡す引き継ぎを書く。
- 進めている作業と、その次の一手
- 決まったこと・オーナーの好み（知見メモに書くべきものは、ここで notes.md にも書いておく）
- まだ答えていない依頼・確認待ちのこと
経緯は書かず、箇条書きで 20 行まで。返事は引き継ぎの本文だけにする（オーナーには送られない）。`

// rotate は会話に引き継ぎを書かせ、次の依頼から新しい会話にする。書けなければ今の会話を続ける。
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

func conversePrompt(inChannel bool, handoff string, msgs []Msg) string {
	var b strings.Builder
	if handoff != "" {
		section(&b, "前の会話からの引き継ぎ", handoff)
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
