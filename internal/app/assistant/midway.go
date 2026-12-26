package assistant

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"sync"

	"github.com/gopherconjp/assie/internal/adapter/claude"
	"github.com/gopherconjp/assie/internal/adapter/claude/prompt"
	"github.com/gopherconjp/assie/internal/app/assistant/query"
	"github.com/gopherconjp/assie/internal/app/assistant/talk"
	"github.com/gopherconjp/assie/internal/pkg/mcp"
)

const (
	DMMCPCommand = "dm-mcp"
	DMMCPServer  = "assie-dm"
	ToolReply    = "reply"
)

var replyTool = mcp.ToolName(DMMCPServer, ToolReply)

type exchange struct { //nolint:structsize // 役割ごとに分ける予定
	where        talk.Place
	log          *slog.Logger
	send         func(replyTo, text string) error
	save         func(session string)
	onFail       func(error) (continues bool)
	onTell       func()
	onUnanswered func(messageID string, reason error)

	mu      sync.Mutex
	live    *claude.Live
	first   string
	origin  string
	notice  string
	waiting []string
	replies map[string]string
	next    bool
	isNew   bool
	counted bool
	held    *outcome
}

type outcome struct {
	to   string
	text string
	err  error
}

func (a *Assistant) newExchange(ctx context.Context, where talk.Place, msgs []Msg, isNew bool) *exchange {
	last := msgs[len(msgs)-1].ID
	return &exchange{
		where: where,
		log:   a.log,
		send: func(replyTo, text string) error {
			err := a.chat.Send(ctx, where, replyTo, a.accountHider(where)(text))
			if err != nil {
				a.log.Error("send", "err", err)
			}
			return err
		},
		save:         func(session string) { a.saveSession(where, session) },
		onFail:       func(err error) bool { return a.dropIfBroken(where, claude.CauseOf(err)) },
		onTell:       func() { a.forgetLost(where) },
		isNew:        isNew,
		onUnanswered: func(messageID string, reason error) { a.tellOwnerUnanswered(ctx, where, messageID, reason) },
		first:        last,
		origin:       last,
		notice:       answerNotice(msgs),
		replies:      map[string]string{},
	}
}

func (x *exchange) onTake(id string) {
	x.mu.Lock()
	defer x.mu.Unlock()
	if x.next {
		x.origin, x.notice, x.next = id, "", false
		return
	}
	if x.replies[id] == "" {
		x.waiting = append(x.waiting, id)
	}
}

const leftUnanswered = "この DM には、返事をしないまま作業が終わりました。作業の返事にも答えがなければ、もう一度送ってください。"

var ErrPartlySent = errors.New("一部だけが届きました")

var errNotMidway = errors.New("この DM には返事を送れません。送れるのは、オーナーとの DM の作業中に、その作業へ途中で届いた DM の ID を渡したときだけです")

func (a *Assistant) replyMidway(_ context.Context, t *turn, args query.ReplyArgs) (string, error) {
	text := strings.TrimSpace(args.Text)
	if text == "" {
		return "", errors.New("返事が空です")
	}
	if t.midway == nil {
		return "", errNotMidway
	}
	err := t.midway.reply(args.MessageID, text)
	if errors.Is(err, errNotMidway) {
		return "", err
	}
	if errors.Is(err, ErrPartlySent) {
		return "", fmt.Errorf("返事の%w。同じ返事を送り直さず、欠けた所があることと要点を短く送ってください", err)
	}
	if err != nil {
		return "", fmt.Errorf("返事を送れませんでした: %w", err)
	}
	return "この DM への返信として送りました。最後の返事には繰り返さないでください。", nil
}

func (x *exchange) reply(id, text string) error {
	x.mu.Lock()
	defer x.mu.Unlock()
	if x.live == nil || !x.live.Pushed(id) {
		return errNotMidway
	}
	if x.replies[id] == text {
		return nil
	}
	err := x.send(id, text)
	if err == nil || errors.Is(err, ErrPartlySent) {
		x.replies[id] = text
		x.waiting = slices.DeleteFunc(x.waiting, func(w string) bool { return w == id })
	}
	return err
}

func (x *exchange) onFinish(res claude.Result, err error, more bool) {
	x.mu.Lock()
	defer x.mu.Unlock()
	if x.held != nil && (x.held.to != x.first || len(x.waiting) > 0) {
		x.sendHeld()
	}
	x.hold(res, err)
	x.next = more
	if more {
		x.sendHeld()
	}
}

func (x *exchange) end(res claude.Result, err error, closed string) (answered bool) {
	x.mu.Lock()
	defer x.mu.Unlock()
	switch {
	case x.next:
		if err != nil {
			x.log.Error("converse", "err", err)
			if !x.counted {
				x.onFail(err)
			}
		}
		x.held = &outcome{to: x.origin, err: err}
	case x.held == nil:
		x.hold(res, err)
	case err != nil && x.held.err == nil:
		x.sendHeld()
		x.hold(res, err)
	}
	x.live = nil
	x.held.text += closed
	answered = x.sendHeld()
	for _, id := range x.waiting {
		_ = x.send(id, leftUnanswered)
	}
	return answered
}

func (x *exchange) hold(res claude.Result, err error) {
	x.counted = err != nil
	if err == nil {
		x.save(res.SessionID)
	}
	o := &outcome{to: x.origin, text: strings.TrimSpace(res.Text), err: err}
	switch {
	case err != nil:
		x.log.Error("converse", "err", err)
		detail := ": " + err.Error()
		if x.where != talk.OwnerDM {
			detail = "。詳しくは Bot のログにあります。"
		}
		next := nextIsNew
		if x.onFail(err) {
			next = nextContinues
		}
		o.text = "うまく動きませんでした（" + next + "）" + detail + x.notice
	case x.replies[o.to] != "" && (o.text == "" || slices.Contains(slices.Collect(maps.Values(x.replies)), o.text)):
		o.text = ""
	case o.text == "":
		o.text = "（返事が空でした）"
	}
	x.held = o
}

func (x *exchange) sendHeld() (sent bool) {
	o := x.held
	x.held = nil
	tells := x.isNew && o.err == nil
	if tells {
		o.text += "\n\n" + startedOver
	}
	text := strings.TrimSpace(o.text)
	if text == "" {
		return false
	}
	err := x.send(o.to, text)
	if tells && err == nil {
		x.isNew = false
		x.onTell()
	}
	if failed := errors.Join(o.err, err); failed != nil && x.where.Member() != "" {
		x.onUnanswered(o.to, failed)
	}
	return err == nil
}

func midwayPrompt(m Msg) string {
	var b strings.Builder
	fmt.Fprintf(&b, "作業の途中で、オーナーから次の DM が届いた。答えられるようになったらすぐ、道具 `%s` で返事を送る（dm は %s）。送れたかどうかが返る。文章で書いても、この DM への返事にはならない。選択肢のボタンで尋ねたときも、尋ねたことをこの道具で返す。最後の返事には、送った返事を繰り返さず、元の作業の結果を書く。元の作業の返事をもう終えていて、ほかに伝えることがなければ、最後の返事は送った文と同じにする（二重には届かない）。DM で止められていなければ、元の作業を続ける。\n\n", replyTool, m.ID)
	writeRepliedSection(&b, ownerReplied, m)
	prompt.WriteSection(&b, "届いた DM", m.request())
	return b.String()
}
