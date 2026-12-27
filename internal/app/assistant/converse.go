package assistant

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/gopherconjp/assie/internal/adapter/claude"
	"github.com/gopherconjp/assie/internal/adapter/claude/prompt"
	"github.com/gopherconjp/assie/internal/app/assistant/talk"
	"github.com/gopherconjp/assie/internal/app/store"
)

type Msg struct {
	Place   talk.Place
	ID      string
	From    string
	Text    string
	Files   []string
	ReplyTo *store.Event
	Recent  []store.Event
	Done    func(answered bool)

	answered store.Question
}

const (
	CommandMenu  = "!menu"
	CommandBoard = "!board"
	CommandModel = "!model"
	CommandMode  = "!mode"
)

var commands = []string{CommandMenu, CommandBoard, CommandModel, CommandMode}

const help = "使えるコマンド:\n- `!board` 開いている項目を、ボタン付きで出し直す（一度に 10 件まで）\n- `!model` 本体のモデルを選ぶ（DM だけ）\n- `!mode` 本体の権限モードを選ぶ（DM だけ）\n- `!menu` これらをボタンで出す（DM だけ。「メニュー」「ヘルプ」とだけ送っても出る）\n- それ以外は、そのままエージェントへの依頼になります（チャンネルでは bot をメンションして頼む）\n\n`!board` の結果は、チャンネルで送っても DM に届きます。"

const onlyInDM = "`!model` と `!mode` は、オーナーとの DM で送ってください。"

func (m Msg) finish(answered bool) {
	if m.Done != nil {
		m.Done(answered)
	}
}

func (a *Assistant) answerCommand(ctx context.Context, m Msg, text string) error {
	err := a.chat.Send(ctx, m.Place, m.ID, text)
	m.finish(err == nil)
	return err
}

func (m Msg) command() string {
	text := strings.ToLower(strings.TrimSpace(m.Text))
	if m.Place == talk.OwnerDM && m.ReplyTo == nil && len(m.Files) == 0 && slices.Contains([]string{"メニュー", "menu", "ヘルプ", "help"}, text) {
		return CommandMenu
	}
	return text
}

func (a *Assistant) Converse(untilStop context.Context, m Msg) error {
	if m.Place == (talk.Place{}) {
		return fmt.Errorf("message %s: %w", m.ID, talk.ErrNoPlace)
	}
	ctx := context.WithoutCancel(untilStop)
	if m.Place.Member() != "" {
		return a.converseWithMember(untilStop, ctx, m)
	}
	switch command := m.command(); command {
	case CommandMenu:
		if m.Place == talk.OwnerDM {
			return a.chat.PostMenu(ctx, help)
		}
		return a.answerCommand(ctx, m, help)
	case CommandModel, CommandMode:
		if m.Place != talk.OwnerDM {
			return a.answerCommand(ctx, m, onlyInDM)
		}
		k := settingModel
		if command == CommandMode {
			k = settingMode
		}
		a.Go(func() {
			if err := a.offer(untilStop, ctx, k); err != nil {
				a.log.Error("offer", "setting", k, "err", err)
			}
		})
		return nil
	case CommandBoard:
		a.Go(func() {
			err := a.showBoard(ctx, m)
			if err != nil {
				a.log.Error("board", "err", err)
			}
			m.finish(err == nil)
		})
		return nil
	}
	a.accept(untilStop, ctx, m)
	return nil
}

func (a *Assistant) accept(untilStop, ctx context.Context, m Msg) {
	if err := a.chat.Ack(ctx, m.Place, m.ID); err != nil {
		a.log.Warn("ack", "err", err)
	}
	if q, ok := a.answerByReply(m); ok {
		m.ReplyTo, m.answered = nil, q
		a.Go(func() { a.questions.Sync(ctx) })
	}
	a.enqueueMsg(untilStop, m)
}

func (a *Assistant) enqueueMsg(untilStop context.Context, m Msg) {
	take, first := a.queue.add(untilStop, m)
	if first {
		queue := a.jobs
		if m.Place.Guest() {
			queue = a.guestJobs
		}
		a.submitOrLog(untilStop, queue, func(ctx context.Context) { a.converse(ctx, m.Place, take) })
	}
}

const dmFailed = "処理は済みましたが、結果を DM に送れませんでした。"

func (a *Assistant) answerInDM(ctx context.Context, m Msg, text string) error {
	if m.Place == talk.OwnerDM {
		return a.chat.Send(ctx, talk.OwnerDM, m.ID, text)
	}
	if err := a.chat.Send(ctx, talk.OwnerDM, "", text); err != nil {
		return errors.Join(err, a.chat.Send(ctx, m.Place, m.ID, dmFailed))
	}
	return a.chat.Ack(ctx, m.Place, m.ID)
}

const noLongerMember = "運営メンバーの一覧が変わったので、この依頼は進めませんでした。必要なら、もう一度メンションして頼んでください。"

func (a *Assistant) converse(ctx context.Context, where talk.Place, take func(*claude.Live) []Msg) {
	var live *claude.Live
	if where == talk.OwnerDM && a.self != "" {
		live = claude.NewLive(a.cfg.Claude.Timeout)
	}
	msgs := take(live)
	if len(msgs) == 0 {
		return
	}
	a.markDelivered(msgs)
	if where.Member() != "" && !where.Guest() && !a.IsMember(where.Member()) {
		a.log.Info("dropped a request from a removed member", "message", msgs[len(msgs)-1].ID)
		a.send(ctx, where, msgs[len(msgs)-1].ID, noLongerMember)
		return
	}
	key := where.Key()
	var session, handoff string
	var lost bool
	a.st.View(func(s store.State) { session, handoff, lost = s.Sessions[key], s.Handoffs[key], s.Lost[key] })
	ask := func(handoff string) string { return conversePrompt(where != talk.OwnerDM, handoff, msgs) }
	var text string
	switch {
	case session != "":
		text = ask("")
	case lost:
		text = ask(lostConversation(handoff))
	default:
		text = ask(handoff)
	}
	x := a.newExchange(ctx, where, msgs, lost)
	if live != nil {
		live.OnTaken = func(id string) {
			a.queue.dropJoined(id)
			x.onTake(id)
		}
		x.live, live.OnResult = live, x.onFinish
	}
	stop := a.typing(ctx, where)
	t := a.turns.hear(msgs[len(msgs)-1])
	t.midway = x
	res, err := a.runTurn(ctx, t, live, text, session)
	if session != "" && brokeBeforeActing(err) {
		a.log.Warn("asking again in a new conversation", "where", key, "err", err)
		a.dropIfBroken(where, claude.CauseConversation)
		x.isNew = true
		res, err = a.runTurn(ctx, t, nil, ask(lostConversation(handoff)), "")
	}
	if live != nil {
		a.queue.endTalk()
	}
	closed := a.turns.end(t)
	stop()
	a.questions.Sync(ctx)
	if len(closed) > 0 {
		a.syncItems(ctx)
	}
	answered := x.end(res, err, closedNotice(closed))
	for _, m := range msgs {
		m.finish(answered)
	}
	if err == nil && res.ContextUsed >= a.cfg.Claude.RotateAt {
		a.rotate(ctx, where, res.SessionID)
	}
}

func (a *Assistant) saveSession(where talk.Place, id string) {
	key := where.Key()
	a.updateSession(func(s *store.State) bool {
		if s.Sessions[key] == id && s.Failures[key] == 0 {
			return false
		}
		s.Sessions[key] = id
		delete(s.Failures, key)
		return true
	})
}

const typingEvery = 8 * time.Second

func (a *Assistant) typing(ctx context.Context, where talk.Place) func() {
	ctx, cancel := context.WithCancel(ctx)
	var wg sync.WaitGroup
	wg.Go(func() {
		tick := time.NewTicker(typingEvery)
		defer tick.Stop()
		for {
			if err := a.chat.ShowTyping(ctx, where); err != nil && ctx.Err() == nil {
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

func (a *Assistant) rotate(ctx context.Context, where talk.Place, session string) {
	key := where.Key()
	if where.Guest() {
		a.updateSession(func(s *store.State) bool {
			delete(s.Sessions, key)
			return true
		})
		return
	}
	t := &turn{}
	if where != talk.OwnerDM {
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

func writeRepliedSection(b *strings.Builder, title string, msgs ...Msg) {
	var replied []store.Event
	for _, m := range msgs {
		if m.ReplyTo != nil {
			replied = append(replied, *m.ReplyTo)
		}
	}
	if len(replied) > 0 {
		prompt.WriteSection(b, title, prompt.FormatEvents(replied))
	}
}

const ownerReplied = "オーナーが返信した先の発言"

func conversePrompt(inChannel bool, handoff string, msgs []Msg) string {
	var b strings.Builder
	last := msgs[len(msgs)-1]
	switch {
	case handoff == "":
	case last.Place.Member() != "":
		prompt.WriteSection(&b, "前の会話からの引き継ぎ（JSON の文字列）", prompt.ToJSON(handoff))
	default:
		prompt.WriteSection(&b, "前の会話からの引き継ぎ", handoff)
	}
	if inChannel {
		b.WriteString("チャンネルで bot が呼ばれた。返事はそのチャンネルの依頼への返信になり、運営メンバーも読む。\n\n")
		for _, m := range slices.Backward(msgs) {
			if len(m.Recent) > 0 {
				prompt.WriteSection(&b, "このチャンネルの直近の発言（古い順）", prompt.FormatEvents(m.Recent))
				break
			}
		}
	}
	if last.Place.Member() != "" {
		writeMemberRequest(&b, msgs)
		return b.String()
	}
	writeRepliedSection(&b, ownerReplied, msgs...)
	if b.Len() == 0 && len(msgs) == 1 {
		return last.ownerRequest()
	}
	if len(msgs) == 1 {
		prompt.WriteSection(&b, "オーナーからの依頼", last.ownerRequest())
		return b.String()
	}
	var req strings.Builder
	for i, m := range msgs {
		fmt.Fprintf(&req, "(%d) %s\n", i+1, m.ownerRequest())
	}
	prompt.WriteSection(&b, "オーナーからの依頼（続けて届いた順。まとめて1通で返す）", req.String())
	return b.String()
}

func (a *Assistant) submitOrLog(untilStop context.Context, queue chan<- func(context.Context), job func(context.Context)) {
	if !a.submit(untilStop, queue, job) {
		a.log.Warn("shutting down; dropped a conversation")
	}
}

func (a *Assistant) updateSession(fn func(*store.State) bool) {
	if err := a.st.Update(fn); err != nil {
		a.log.Error("save session", "err", err)
	}
}

func (a *Assistant) send(ctx context.Context, to talk.Place, replyTo, text string) {
	if err := a.chat.Send(ctx, to, replyTo, text); err != nil {
		a.log.Error("send", "err", err)
	}
}
