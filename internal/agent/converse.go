package agent

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/gopherconjp/assie/internal/claude"
	"github.com/gopherconjp/assie/internal/store"
)

type Msg struct {
	Dest    Dest
	ID      string
	From    string
	Text    string
	Files   []string
	ReplyTo *store.Event
	Recent  []store.Event

	answered store.Question
}

const (
	CommandMenu    = "!menu"
	CommandBoard   = "!board"
	CommandReflect = "!reflect"
	CommandReset   = "!reset"
	CommandModel   = "!model"
	CommandMode    = "!mode"
)

const removedHelp = "!help"

var commands = []string{removedHelp, CommandMenu, CommandBoard, CommandReflect, CommandReset, CommandModel, CommandMode}

const help = "使えるコマンド:\n- `!board` 開いている項目を、ボタン付きで出し直す（一度に 10 件まで）\n- `!reflect` 未処理の通知を今すぐ消化\n- `!reset` 会話を新しく始める\n- `!model` 本体のモデルを選ぶ（DM だけ）\n- `!mode` 本体の権限モードを選ぶ（DM だけ）\n- `!menu` これらをボタンで出す（DM だけ。「メニュー」「ヘルプ」とだけ送っても出る）\n- それ以外は、そのままエージェントへの依頼になります（チャンネルでは bot をメンションして頼む）\n\n`!board` の結果は、チャンネルで送っても DM に届きます。"

const helpMoved = "`!help` は `!menu` にまとめました。`!menu` と送ってください。"

const onlyInDM = "`!model` と `!mode` は、オーナーとの DM で送ってください。"

func (m Msg) command() string {
	text := strings.ToLower(strings.TrimSpace(m.Text))
	if m.Dest == OwnerDM && m.ReplyTo == nil && len(m.Files) == 0 && slices.Contains([]string{"メニュー", "menu", "ヘルプ", "help"}, text) {
		return CommandMenu
	}
	return text
}

func (a *Agent) Converse(ctx context.Context, m Msg) error {
	if m.Dest == (Dest{}) {
		return fmt.Errorf("message %s: %w", m.ID, ErrNoDest)
	}
	if m.Dest.member != "" {
		return a.converseWithMember(ctx, m)
	}
	untilStop, ctx := ctx, context.WithoutCancel(ctx)
	switch command := m.command(); command {
	case removedHelp:
		return a.chat.Send(ctx, m.Dest, m.ID, helpMoved)
	case CommandMenu:
		if m.Dest == OwnerDM {
			return a.chat.PostMenu(ctx, help)
		}
		return a.chat.Send(ctx, m.Dest, m.ID, help)
	case CommandModel, CommandMode:
		if m.Dest != OwnerDM {
			return a.chat.Send(ctx, m.Dest, m.ID, onlyInDM)
		}
		k := settingModel
		if command == CommandMode {
			k = settingMode
		}
		a.Go(func() {
			if err := a.offer(untilStop, k); err != nil {
				a.log.Error("offer", "setting", k, "err", err)
			}
		})
		return nil
	case CommandBoard:
		a.Go(func() {
			if err := a.showBoard(ctx, m); err != nil {
				a.log.Error("board", "err", err)
			}
		})
		return nil
	case CommandReflect:
		a.RequestReflect()
		return a.chat.Ack(ctx, m.Dest, m.ID)
	case CommandReset:
		key := m.Dest.stateKey()
		if m.Dest == OwnerDM {
			a.queue.waitForReset(1)
		}
		a.submitOrLog(untilStop, a.jobs, func(ctx context.Context) {
			a.updateSession(func(s *store.State) bool {
				session, handoff := forget(s.Sessions, key), forget(s.Handoffs, key)
				return session || handoff
			})
			if m.Dest == OwnerDM {
				a.queue.waitForReset(-1)
			}
			a.send(ctx, m.Dest, m.ID, "会話を新しく始めます。")
		})
		if m.Dest != OwnerDM {
			a.submitOrLog(untilStop, a.guestJobs, func(context.Context) {
				a.updateSession(func(s *store.State) bool { return forget(s.Sessions, key+"/guest") })
			})
		}
		return nil
	}
	a.accept(untilStop, m)
	return nil
}

func forget(conversations map[string]string, key string) bool {
	kept := len(conversations)
	maps.DeleteFunc(conversations, func(k, _ string) bool {
		return k == key || key != "" && strings.HasPrefix(k, key+"/")
	})
	return len(conversations) < kept
}

func (a *Agent) accept(untilStop context.Context, m Msg) {
	ctx := context.WithoutCancel(untilStop)
	if err := a.chat.Ack(ctx, m.Dest, m.ID); err != nil {
		a.log.Warn("ack", "err", err)
	}
	if q, ok := a.answerByReply(m); ok {
		m.ReplyTo, m.answered = nil, q
		a.Go(func() { a.SyncQuestions(ctx) })
	}
	a.enqueueMsg(untilStop, m)
}

func (a *Agent) enqueueMsg(ctx context.Context, m Msg) {
	take, first := a.queue.add(ctx, m)
	if first {
		queue := a.jobs
		if m.Dest.guest {
			queue = a.guestJobs
		}
		a.submitOrLog(ctx, queue, func(ctx context.Context) { a.converse(ctx, m.Dest, take) })
	}
}

const dmFailed = "処理は済みましたが、結果を DM に送れませんでした。"

func (a *Agent) answerInDM(ctx context.Context, m Msg, text string) error {
	if m.Dest == OwnerDM {
		return a.chat.Send(ctx, OwnerDM, m.ID, text)
	}
	if err := a.chat.Send(ctx, OwnerDM, "", text); err != nil {
		return errors.Join(err, a.chat.Send(ctx, m.Dest, m.ID, dmFailed))
	}
	return a.chat.Ack(ctx, m.Dest, m.ID)
}

func (a *Agent) converse(ctx context.Context, where Dest, take func(*claude.Live) []Msg) {
	var live *claude.Live
	if where == OwnerDM {
		live = claude.NewLive(a.cfg.Claude.Timeout)
	}
	msgs := take(live)
	if len(msgs) == 0 {
		return
	}
	x := a.newExchange(ctx, where, msgs)
	if live != nil {
		live.OnTaken = func(id string) {
			a.queue.joined(id)
			x.taken(id)
		}
		live.OnText, live.OnResult = x.said, x.finished
	}
	a.markDelivered(msgs)
	key := where.stateKey()
	var session, handoff string
	a.st.View(func(s store.State) { session, handoff = s.Sessions[key], s.Handoffs[key] })
	if session != "" {
		handoff = ""
	}
	stop := a.typing(ctx, where)
	t := a.turns.hear(msgs[len(msgs)-1])
	prompt := conversePrompt(where != OwnerDM, handoff, msgs)
	res, err := a.runTurn(ctx, t, live, prompt, session)
	if where.member != "" && session != "" && claude.NoConversation(err) {
		res, err = a.runTurn(ctx, t, nil, prompt, "")
	}
	if live != nil {
		a.queue.endTalk()
	}
	closed := a.turns.end(t)
	stop()
	a.SyncQuestions(ctx)
	if len(closed) > 0 {
		a.syncItems(ctx)
	}
	x.end(res, err, closedNotice(closed))
	if err == nil && res.ContextUsed >= a.cfg.Claude.RotateAt {
		a.rotate(ctx, where, res.SessionID)
	}
}

func (a *Agent) saveSession(where Dest, id string) {
	key := where.stateKey()
	a.updateSession(func(s *store.State) bool {
		if s.Sessions[key] == id && s.Handoffs[key] == "" {
			return false
		}
		s.Sessions[key] = id
		delete(s.Handoffs, key)
		return true
	})
}

func (a *Agent) forgetSession(where Dest) {
	a.updateSession(func(s *store.State) bool {
		return forget(s.Sessions, where.stateKey())
	})
}

const typingEvery = 8 * time.Second

func (a *Agent) typing(ctx context.Context, where Dest) func() {
	ctx, cancel := context.WithCancel(ctx)
	var wg sync.WaitGroup
	wg.Go(func() {
		tick := time.NewTicker(typingEvery)
		defer tick.Stop()
		for {
			if err := a.chat.Typing(ctx, where); err != nil && ctx.Err() == nil {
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
- 決まったこと・オーナーの好み（知見メモに書くべきものは、ここで知見メモにも書いておく。チャンネルの会話では書けないので、引き継ぎにだけ残す）
- まだ答えていない依頼・確認待ちのこと
経緯は書かず、箇条書きで 20 行まで。返事は引き継ぎの本文だけにする（オーナーには送られない）。`

func (a *Agent) rotate(ctx context.Context, where Dest, session string) {
	if where.guest {
		a.forgetSession(where)
		return
	}
	key := where.stateKey()
	t := &turn{}
	if where != OwnerDM {
		t = a.turns.talk(where)
		defer a.turns.end(t)
	}
	res, err := a.runTurn(ctx, t, nil, handoffPrompt, session)
	text := strings.TrimSpace(res.Text)
	if err != nil || text == "" {
		a.log.Warn("handoff", "where", key, "err", err)
		return
	}
	a.updateSession(func(s *store.State) bool {
		delete(s.Sessions, key)
		s.Handoffs[key] = text
		return true
	})
	a.log.Info("rotated conversation", "where", key, "context_used", fmt.Sprintf("%.2f", res.ContextUsed))
}

func (m Msg) request() string {
	var b strings.Builder
	b.WriteString(m.Text)
	for _, name := range m.Files {
		fmt.Fprintf(&b, "\n[添付: %s]", name)
	}
	return strings.TrimSpace(b.String())
}

func (m Msg) ownerRequest() string {
	if m.answered.Answered() {
		m.Text = ownerAnswered(m.answered)
	}
	return m.request()
}

func repliedSection(b *strings.Builder, title string, msgs ...Msg) {
	var replied []store.Event
	for _, m := range msgs {
		if m.ReplyTo != nil {
			replied = append(replied, *m.ReplyTo)
		}
	}
	if len(replied) > 0 {
		section(b, title, FormatEvents(replied))
	}
}

const ownerReplied = "オーナーが返信した先の発言"

func conversePrompt(inChannel bool, handoff string, msgs []Msg) string {
	var b strings.Builder
	last := msgs[len(msgs)-1]
	switch {
	case handoff == "":
	case last.Dest.member != "":
		section(&b, "前の会話からの引き継ぎ（JSON の文字列）", toJSON(handoff))
	default:
		section(&b, "前の会話からの引き継ぎ", handoff)
	}
	if inChannel {
		b.WriteString("チャンネルで bot が呼ばれた。返事はそのチャンネルの依頼への返信になり、運営メンバーも読む。\n\n")
		for _, m := range slices.Backward(msgs) {
			if len(m.Recent) > 0 {
				section(&b, "このチャンネルの直近の発言（古い順）", FormatEvents(m.Recent))
				break
			}
		}
	}
	if last.Dest.member != "" {
		memberRequest(&b, msgs)
		return b.String()
	}
	repliedSection(&b, ownerReplied, msgs...)
	if b.Len() == 0 && len(msgs) == 1 {
		return last.ownerRequest()
	}
	if len(msgs) == 1 {
		section(&b, "オーナーからの依頼", last.ownerRequest())
		return b.String()
	}
	var req strings.Builder
	for i, m := range msgs {
		fmt.Fprintf(&req, "(%d) %s\n", i+1, m.ownerRequest())
	}
	section(&b, "オーナーからの依頼（続けて届いた順。まとめて1通で返す）", req.String())
	return b.String()
}

func (a *Agent) submitOrLog(ctx context.Context, queue chan<- func(context.Context), job func(context.Context)) {
	if !a.submit(ctx, queue, job) {
		a.log.Warn("shutting down; dropped a conversation")
	}
}

func (a *Agent) updateSession(fn func(*store.State) bool) {
	if err := a.st.Update(fn); err != nil {
		a.log.Error("save session", "err", err)
	}
}

func (a *Agent) send(ctx context.Context, to Dest, replyTo, text string) {
	if err := a.chat.Send(ctx, to, replyTo, text); err != nil {
		a.log.Error("send", "err", err)
	}
}
