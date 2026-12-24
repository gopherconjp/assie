package agent

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"slices"
	"strings"

	"github.com/gopherconjp/assie/internal/claude"
	"github.com/gopherconjp/assie/internal/prompt"
)

type exchange struct {
	where      Dest
	log        *slog.Logger
	send       func(replyTo, text string) error
	save       func(session string)
	failed     func(error) (continues bool)
	told       func()
	unanswered func(messageID string, reason error)

	first   string
	origin  string
	notice  string
	waiting []string
	targets map[string]string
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
		targets:    map[string]string{},
		replies:    map[string]string{},
	}
}

func (x *exchange) taken(id string) {
	x.targets[id] = id
	x.waiting = append(x.waiting, id)
	if x.next {
		x.origin, x.notice, x.next = id, "", false
	}
}

var markedReply = regexp.MustCompile(`(?s)<reply dm="([^"]*)">(.*?)</reply>`)

func (x *exchange) said(text string) {
	for _, m := range markedReply.FindAllStringSubmatch(text, -1) {
		if n := len(x.waiting); n > 0 && x.targets[m[1]] == "" {
			x.targets[m[1]] = x.waiting[n-1]
		}
		id, reply := x.targets[m[1]], strings.TrimSpace(m[2])
		if id == "" || reply == "" || reply == x.replies[id] {
			continue
		}
		x.replies[id] = reply
		x.waiting = slices.DeleteFunc(x.waiting, func(w string) bool { return w == id })
		_ = x.send(id, reply)
	}
}

func (x *exchange) unmarked(text string) string {
	return strings.TrimSpace(markedReply.ReplaceAllStringFunc(text, func(s string) string {
		if x.targets[markedReply.FindStringSubmatch(s)[1]] == "" {
			return s
		}
		return ""
	}))
}

func (x *exchange) finished(res claude.Result, err error, more bool) {
	if x.held != nil && x.held.to != x.first {
		x.sendHeld()
	}
	x.hold(res, err)
	x.next = more
	if more {
		x.sendHeld()
	}
}

func (x *exchange) end(res claude.Result, err error, closed string) (answered bool) {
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
	o := &outcome{to: x.origin, text: x.unmarked(res.Text), err: err}
	if n := len(x.waiting); n > 0 {
		o.to = x.waiting[n-1]
	}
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
	case strings.TrimSpace(res.Text) == "":
		o.text = "（返事が空でした）"
	}
	x.waiting, x.held = nil, o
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
		x.told()
	}
	if failed := errors.Join(o.err, err); failed != nil && x.where.member != "" {
		x.unanswered(o.to, failed)
	}
	return err == nil
}

func midwayPrompt(m Msg) string {
	var b strings.Builder
	fmt.Fprintf(&b, "作業の途中で、オーナーから次の DM が届いた。返事は <reply dm=\"%s\"> と </reply> で囲んで書く。囲んだ文だけが、書いた時点でこの DM への返信として届く（作業の途中に書くほかの文は届かない）。答えられるようになったらすぐ、1 回だけ書く。最後の返事には繰り返さない。DM で止められていなければ、元の作業を続ける。\n\n", m.ID)
	repliedSection(&b, ownerReplied, m)
	prompt.Section(&b, "届いた DM", m.request())
	return b.String()
}
