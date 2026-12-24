package agent

import (
	"context"
	"slices"
	"sync"
	"time"

	"github.com/gopherconjp/assie/internal/store"
)

const (
	aliveEvery   = time.Minute
	stoppedAfter = 2 * time.Minute
	settleAfter  = 3 * time.Minute
)

func (a *Agent) CaughtUp() {
	a.caughtUp.Store(true)
}

func (a *Agent) keepAlive(ctx context.Context) (stop func()) {
	ctx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	a.beat()
	var wg sync.WaitGroup
	wg.Go(func() {
		tick := time.NewTicker(aliveEvery)
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
				a.beat()
			}
		}
	})
	return func() {
		cancel()
		wg.Wait()
		a.beat()
	}
}

func (a *Agent) beat() {
	now := a.now().Round(0)
	if err := a.st.Update(func(s *store.State) bool {
		last := s.AliveAt
		s.AliveAt = now
		if last.IsZero() || now.Sub(last) <= stoppedAfter {
			return true
		}
		if n := len(s.Gaps); n > 0 && last.Sub(s.Gaps[n-1].Until) < settleAfter {
			s.Gaps[n-1].Until = now
		} else {
			s.Gaps = append(s.Gaps, store.Gap{From: last, Until: now})
		}
		return true
	}); err != nil {
		a.log.Error("save alive time", "err", err)
	}
}

func (a *Agent) settledGaps(s *store.State, now time.Time) []store.Gap {
	if !a.caughtUp.Load() {
		return nil
	}
	waiting := slices.IndexFunc(s.Gaps, func(g store.Gap) bool {
		return g.Until.After(now) || s.AliveAt.Sub(g.Until) < settleAfter ||
			slices.ContainsFunc(s.Inbox, func(ev store.Event) bool { return ev.Attempts == 0 && !ev.Timestamp.After(g.Until) })
	})
	if waiting < 0 {
		return s.Gaps
	}
	return s.Gaps[:waiting]
}

func (r registered) missed(settled []store.Gap, last time.Time) []store.Gap {
	var gaps []store.Gap
	for _, g := range settled {
		if r.AfterGap > 0 && g.Until.After(last) && g.Until.Sub(g.From) > r.AfterGap {
			gaps = append(gaps, g)
		}
	}
	return gaps
}
