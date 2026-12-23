package agent

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"regexp"
	"strings"
	"time"

	"github.com/gopherconjp/discord-agent/internal/store"
)

const outageNotifyAfter = 30 * time.Minute

var secretLike = regexp.MustCompile(`[A-Za-z0-9_\-.=+/~:%@]{32,}|[A-Za-z0-9_\-.=+/~:%@]+…`)

func (a *Agent) outageGap() time.Duration {
	return 2 * (a.cfg.Reflect.MaxWait + 2*stageTimeout)
}

func outageHint(err error) string {
	text := err.Error()
	var notRunnable *exec.Error
	switch {
	case strings.Contains(text, "Please run /login"), strings.Contains(text, "claude auth login"):
		return "Bot を動かしているマシンで `claude` を開き、`/login` でログインし直す。"
	case errors.As(err, &notRunnable):
		return "設定の `claude.bin` と、Bot から見える PATH を確かめる。"
	}
	return ""
}

func outageNotice(since time.Time, err error) string {
	text := fmt.Sprintf("通知の消化が %s から止まっています。発言は捨てておらず、直れば自動で再開します。この知らせへの返事は要りません。\nエラー: %s",
		localTime(since), oneLine(secretLike.ReplaceAllString(err.Error(), "（伏せました）")))
	if hint := outageHint(err); hint != "" {
		text += "\n直し方: " + hint
	}
	return text
}

func (a *Agent) outageFailed(ctx context.Context, cause error, reflector bool) {
	now := a.now().Round(0)
	var o store.Outage
	err := a.st.Update(func(s *store.State) error {
		if s.Outage == nil || (!s.Outage.Notified && now.Sub(s.Outage.Last) > a.outageGap()) {
			s.Outage = &store.Outage{Since: now}
		}
		s.Outage.Last = now
		s.Outage.Reflector = s.Outage.Reflector || reflector
		s.Outage.Until = time.Time{}
		o = *s.Outage
		return nil
	})
	if err != nil {
		a.log.Error("record outage", "err", err)
		return
	}
	if o.Notified || now.Sub(o.Since) < outageNotifyAfter {
		return
	}
	if err := a.chat.Send(ctx, "", "", outageNotice(o.Since, cause)); err != nil {
		a.log.Error("send outage notice", "err", err)
		return
	}
	if err := a.st.Update(func(s *store.State) error { s.Outage.Notified = true; return nil }); err != nil {
		a.log.Error("record outage notice", "err", err)
	}
}

func (a *Agent) outageOver(ctx context.Context, reflected bool) {
	now := a.now().Round(0)
	err := a.st.Update(func(s *store.State) error {
		switch {
		case s.Outage == nil || !s.Outage.Until.IsZero() || (s.Outage.Reflector && !reflected):
			return store.ErrNoChange
		case s.Outage.Notified:
			s.Outage.Until = now
		default:
			s.Outage = nil
		}
		return nil
	})
	if err != nil {
		a.log.Error("record recovery", "err", err)
	}
	a.notifyRecovery(ctx)
}

func (a *Agent) notifyRecovery(ctx context.Context) {
	var o store.Outage
	a.st.View(func(s store.State) {
		if s.Outage != nil {
			o = *s.Outage
		}
	})
	if o.Until.IsZero() {
		return
	}
	text := fmt.Sprintf("通知の消化が直り、%s に再開しました（%s から止まっていました）。", localTime(o.Until), localTime(o.Since))
	if err := a.chat.Send(ctx, "", "", text); err != nil {
		a.log.Error("send recovery notice", "err", err)
		return
	}
	if err := a.st.Update(func(s *store.State) error { s.Outage = nil; return nil }); err != nil {
		a.log.Error("clear outage", "err", err)
	}
}
