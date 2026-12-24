package agent

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/gopherconjp/assie/internal/claude"
)

type exchange struct {
	a     *Agent
	ctx   context.Context
	where Dest
	live  *claude.Live
	left  []Msg

	first   string
	origin  string
	notice  string
	waiting []string
	targets map[string]string
	replies map[string]string
	next    bool
	held    *outcome
}

type outcome struct {
	to   string
	text string
	err  error
}

func (a *Agent) newExchange(ctx context.Context, where Dest, msgs []Msg) *exchange {
	last := msgs[len(msgs)-1].ID
	x := &exchange{a: a, ctx: ctx, where: where, first: last, origin: last, notice: answerNotice(msgs), targets: map[string]string{}, replies: map[string]string{}}
	if where != OwnerDM {
		return x
	}
	x.live = claude.NewLive(a.cfg.Claude.Timeout)
	x.live.OnTaken, x.live.OnText, x.live.OnResult = x.taken, x.said, x.finished
	a.talking = x
	return x
}

func (a *Agent) handOver(ctx context.Context, m Msg) (takeLeft func() []Msg, first bool) {
	x := a.talking
	if x == nil || m.Dest != OwnerDM || m.answered.Answered() || ctx.Err() != nil || a.resets > 0 || len(a.conv[OwnerDM]) > 0 {
		return nil, false
	}
	if !x.live.Push(m.ID, midwayPrompt(m)) {
		return nil, false
	}
	first = len(x.left) == 0
	x.left = append(x.left, m)
	return x.takeLeft, first
}

func (x *exchange) takeLeft() []Msg {
	left := x.left
	x.left = nil
	return left
}

func (x *exchange) close() {
	if x.live != nil {
		x.live.Close()
	}
}

func (a *Agent) stopJoining() {
	a.convMu.Lock()
	defer a.convMu.Unlock()
	if a.talking != nil {
		a.talking.close()
	}
}

func (a *Agent) waitForReset(n int) {
	a.convMu.Lock()
	defer a.convMu.Unlock()
	a.resets += n
}

func (x *exchange) taken(id string) {
	x.a.convMu.Lock()
	x.left = slices.DeleteFunc(x.left, func(m Msg) bool { return m.ID == id })
	x.a.convMu.Unlock()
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
		x.a.send(x.ctx, x.where, id, reply)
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

func (x *exchange) end(res claude.Result, err error, closed string) {
	switch {
	case x.next:
		if err != nil {
			x.a.log.Error("converse", "err", err)
		}
		x.held = &outcome{to: x.origin}
	case x.held == nil:
		x.hold(res, err)
	case err != nil && x.held.err == nil:
		x.sendHeld()
		x.hold(res, err)
	}
	x.held.text += closed
	x.sendHeld()
}

func (x *exchange) hold(res claude.Result, err error) {
	if err == nil {
		x.a.saveSession(x.where, res.SessionID)
	}
	o := &outcome{to: x.origin, text: x.unmarked(res.Text), err: err}
	if n := len(x.waiting); n > 0 {
		o.to = x.waiting[n-1]
	}
	switch {
	case err != nil:
		x.a.log.Error("converse", "err", err)
		detail := ": " + err.Error()
		if x.where != OwnerDM {
			detail = "。詳しくは Bot のログにあります。"
		}
		reset := "`!reset` で会話を新しく始められます"
		if x.where.member != "" {
			reset = "オーナーがこのチャンネルで `!reset` と頼むと、会話を新しく始められます"
		}
		o.text = "うまく動きませんでした（" + reset + "）" + detail + x.notice
	case strings.TrimSpace(res.Text) == "":
		o.text = "（返事が空でした）"
	}
	x.waiting, x.held = nil, o
}

func (x *exchange) sendHeld() {
	o := x.held
	x.held = nil
	text := strings.TrimSpace(o.text)
	if text == "" {
		return
	}
	err := x.a.chat.Send(x.ctx, x.where, o.to, text)
	if err != nil {
		x.a.log.Error("send", "err", err)
	}
	if failed := errors.Join(o.err, err); failed != nil && x.where.member != "" {
		x.a.send(x.ctx, OwnerDM, "", fmt.Sprintf("<#%s> で <@%s> が頼んだ依頼に、答えを返せませんでした: %v", x.where.channelID, x.where.member, failed))
	}
}

func midwayPrompt(m Msg) string {
	var b strings.Builder
	fmt.Fprintf(&b, "作業の途中で、オーナーから次の DM が届いた。返事は <reply dm=\"%s\"> と </reply> で囲んで書く。囲んだ文だけが、書いた時点でこの DM への返信として届く（作業の途中に書くほかの文は届かない）。答えられるようになったらすぐ、1 回だけ書く。最後の返事には繰り返さない。DM で止められていなければ、元の作業を続ける。\n\n", m.ID)
	repliedSection(&b, ownerReplied, m)
	section(&b, "届いた DM", m.request())
	return b.String()
}
