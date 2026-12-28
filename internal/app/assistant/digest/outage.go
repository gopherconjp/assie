package digest

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os/exec"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/gopherconjp/assie/internal/adapter/claude/prompt"
	"github.com/gopherconjp/assie/internal/app/assistant/talk"
	"github.com/gopherconjp/assie/internal/app/store"
	"github.com/gopherconjp/assie/internal/pkg/chars"
)

const (
	outageNotifyAfter = 30 * time.Minute
	outageMinFailures = 3
)

var loginErrors = []string{
	"Please run /login",
	"claude auth login",
	"Failed to authenticate. API Error: 401",
	"Failed to authenticate: ",
}

var secretLike = regexp.MustCompile(`[A-Za-z0-9_\-.=+/~:%@]{32,}|[A-Za-z0-9_\-.=+/~:%@]+…`)

func (d *Digest) outageGap() time.Duration {
	return 2 * (d.Config.MaxWait + 2*stageTimeout)
}

func notRunnable(err error) bool {
	if errors.Is(err, exec.ErrNotFound) {
		return true
	}
	start, ok := errors.AsType[*fs.PathError](err)
	return ok && start.Op == "fork/exec" && (errors.Is(start, fs.ErrNotExist) || errors.Is(start, fs.ErrPermission))
}

func outageHint(err error) string {
	text := err.Error()
	switch {
	case strings.Contains(text, "CLAUDE_CODE_OAUTH_TOKEN"):
		return ""
	case slices.ContainsFunc(loginErrors, func(s string) bool { return strings.Contains(text, s) }):
		return "Bot を動かしているマシンで `claude` を開き、`/login` でログインし直す。"
	case notRunnable(err):
		return "設定の `claude.bin` と、Bot から見える PATH を確かめる。"
	}
	return ""
}

func outageNotice(since time.Time, err error) string {
	text := fmt.Sprintf("通知の消化が %s から止まっています。発言は捨てておらず、直れば自動で再開します。この知らせへの返事は要りません。\nエラー: %s",
		prompt.LocalTime(since), chars.OneLine(secretLike.ReplaceAllString(err.Error(), "（伏せました）")))
	if hint := outageHint(err); hint != "" {
		text += "\n直し方: " + hint
	}
	return text
}

func (d *Digest) recordOutage(ctx context.Context, cause error, reflector bool) {
	now := d.Now()
	var o store.Outage
	err := d.Store.Update(func(s *store.State) bool {
		if s.Outage == nil || (!s.Outage.Notified && now.Sub(s.Outage.Last) > d.outageGap()) {
			s.Outage = &store.Outage{Since: now}
		}
		s.Outage.Last = now
		s.Outage.Failures++
		s.Outage.Reflector = s.Outage.Reflector || reflector
		s.Outage.Until = time.Time{}
		o = *s.Outage
		return true
	})
	if err != nil {
		d.Log.Error("record outage", "err", err)
	}
	if o.Notified || o.Failures < outageMinFailures || now.Sub(o.Since) < outageNotifyAfter {
		return
	}
	if err := d.Chat.Send(ctx, talk.OwnerDM, "", outageNotice(o.Since, cause)); err != nil {
		d.Log.Error("send outage notice", "err", err)
		return
	}
	if err := d.Store.Update(func(s *store.State) bool { s.Outage.Notified = true; return true }); err != nil {
		d.Log.Error("record outage notice", "err", err)
	}
}

func (d *Digest) reflectorPasses(untilStop, ctx context.Context, try func() error) bool {
	o := d.outage()
	if !o.Reflector || !o.Until.IsZero() {
		return true
	}
	if d.Now().Sub(o.Last) < d.Config.MaxWait {
		return false
	}
	err := try()
	if err != nil && untilStop.Err() == nil {
		d.Log.Error("reflector still down", "err", err)
		d.recordOutage(ctx, err, true)
	}
	return err == nil
}

func (d *Digest) outage() store.Outage {
	var o store.Outage
	d.Store.View(func(s store.State) {
		if s.Outage != nil {
			o = *s.Outage
		}
	})
	return o
}

func (d *Digest) endOutage(ctx context.Context) {
	now := d.Now()
	err := d.Store.Update(func(s *store.State) bool {
		switch {
		case s.Outage == nil || !s.Outage.Until.IsZero():
			return false
		case s.Outage.Notified:
			s.Outage.Until = now
		default:
			s.Outage = nil
		}
		return true
	})
	if err != nil {
		d.Log.Error("record recovery", "err", err)
	}
	d.NotifyRecovery(ctx)
}

func (d *Digest) NotifyRecovery(ctx context.Context) {
	o := d.outage()
	if o.Until.IsZero() {
		return
	}
	text := fmt.Sprintf("通知の消化が直り、%s に再開しました（%s から止まっていました）。", prompt.LocalTime(o.Until), prompt.LocalTime(o.Since))
	if err := d.Chat.Send(ctx, talk.OwnerDM, "", text); err != nil {
		d.Log.Error("send recovery notice", "err", err)
		return
	}
	if err := d.Store.Update(func(s *store.State) bool { s.Outage = nil; return true }); err != nil {
		d.Log.Error("clear outage", "err", err)
	}
}
