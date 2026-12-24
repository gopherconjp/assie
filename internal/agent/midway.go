package agent

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"

	"github.com/gopherconjp/assie/internal/claude"
)

type exchange struct {
	where      Dest
	log        *slog.Logger
	send       func(replyTo, text string) error
	save       func(session string)
	failed     func(error) (continues bool)
	told       func()
	unanswered func(messageID string, reason error)

	mu      sync.Mutex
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
	to      string
	text    string
	err     error
	waiting []string
}

func (a *Agent) newExchange(ctx context.Context, where Dest, msgs []Msg, isNew bool) *exchange {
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
		save:       func(session string) { a.saveSession(where, session) },
		failed:     func(err error) bool { return a.dropIfBroken(where, claude.CauseOf(err)) },
		told:       func() { a.toldNew(where) },
		isNew:      isNew,
		unanswered: func(messageID string, reason error) { a.tellOwnerUnanswered(ctx, where, messageID, reason) },
		first:      last,
		origin:     last,
		notice:     answerNotice(msgs),
		replies:    map[string]string{},
	}
}

func (x *exchange) taken(id string) {
	x.mu.Lock()
	defer x.mu.Unlock()
	if x.next {
		x.origin, x.notice, x.next = id, "", false
		return
	}
	x.waiting = append(x.waiting, id)
}

const leftUnanswered = "この DM には、返事をしないまま作業が終わりました。作業の返事にも答えがなければ、もう一度送ってください。"

var errNotMidway = errors.New("この DM には返事を送れません。送れるのは、オーナーとの DM の作業中に、その作業へ途中で届いた DM の ID を渡したときだけです")

func (a *Agent) replyMidway(_ context.Context, t *turn, args ReplyArgs) (string, error) {
	text := strings.TrimSpace(args.Text)
	if text == "" {
		return "", errors.New("返事が空です")
	}
	if t.midway == nil || !a.queue.handedOver(args.MessageID) {
		return "", errNotMidway
	}
	if err := t.midway.reply(args.MessageID, text); err != nil {
		return "", fmt.Errorf("返事を送れませんでした: %w", err)
	}
	return "この DM への返信として送りました。最後の返事には繰り返さないでください。", nil
}

func (x *exchange) reply(id, text string) error {
	x.mu.Lock()
	defer x.mu.Unlock()
	if x.replies[id] == text {
		return nil
	}
	if err := x.send(id, text); err != nil {
		return err
	}
	x.replies[id] = text
	return nil
}

func (x *exchange) finished(res claude.Result, err error, more bool) {
	x.mu.Lock()
	defer x.mu.Unlock()
	if x.held != nil && (x.held.to != x.first || len(x.held.waiting) > 0) {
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
				x.failed(err)
			}
		}
		x.held = &outcome{to: x.origin, err: err}
	case x.held == nil:
		x.hold(res, err)
	case err != nil && x.held.err == nil:
		x.sendHeld()
		x.hold(res, err)
	}
	x.held.text += closed
	return x.sendHeld()
}

func (x *exchange) hold(res claude.Result, err error) {
	x.counted = err != nil
	if err == nil {
		x.save(res.SessionID)
	}
	o := &outcome{to: x.origin, text: strings.TrimSpace(res.Text), err: err, waiting: x.waiting}
	switch {
	case err != nil:
		x.log.Error("converse", "err", err)
		detail := ": " + err.Error()
		if x.where != OwnerDM {
			detail = "。詳しくは Bot のログにあります。"
		}
		next := nextIsNew
		if x.failed(err) {
			next = nextContinues
		}
		o.text = "うまく動きませんでした（" + next + "）" + detail + x.notice
	case x.replies[o.to] != "" && (o.text == "" || o.text == x.replies[o.to]):
		o.text = ""
	case o.text == "":
		o.text = "（返事が空でした）"
	}
	x.waiting, x.held = nil, o
}

func (x *exchange) sendHeld() (sent bool) {
	o := x.held
	x.held = nil
	defer x.tellUnanswered(o.waiting)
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
		x.told()
	}
	if failed := errors.Join(o.err, err); failed != nil && x.where.member != "" {
		x.unanswered(o.to, failed)
	}
	return err == nil
}

func (x *exchange) tellUnanswered(ids []string) {
	for _, id := range ids {
		if x.replies[id] == "" {
			_ = x.send(id, leftUnanswered)
		}
	}
}

func midwayPrompt(cli string, m Msg) string {
	var b strings.Builder
	fmt.Fprintf(&b, "作業の途中で、オーナーから次の DM が届いた。答えられるようになったらすぐ、`%s reply %s '<返事>'` を打って返事をする（返事は一重引用符で囲む）。この DM への返信として届き、送れたかどうかが分かる。作業の途中に文章で書いても届かない。最後の返事には繰り返さない。頼まれた作業の返事をもう終えていたら、打たずに、そのまま返事を書く。DM で止められていなければ、元の作業を続ける。\n\n", cli, m.ID)
	repliedSection(&b, ownerReplied, m)
	section(&b, "届いた DM", m.request())
	return b.String()
}
