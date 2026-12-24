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
	settleAfter  = 5 * time.Minute
)

func (a *Agent) FellBehind() {
	a.caughtUp.Store(false)
}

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
		s.Gaps = slices.DeleteFunc(s.Gaps, func(g store.Gap) bool { return g.From.After(now) })
		if n := len(s.Gaps); n > 0 && s.Gaps[n-1].Until.After(now) {
			s.Gaps[n-1].Until = now
		}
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

func (a *Agent) settled(s *store.State) bool {
	if n := len(s.Gaps); !a.caughtUp.Load() || n == 0 || s.AliveAt.Sub(s.Gaps[n-1].Until) < settleAfter {
		return false
	}
	until := s.Gaps[len(s.Gaps)-1].Until
	return !slices.ContainsFunc(s.Inbox, func(ev store.Event) bool { return ev.Attempts == 0 && !ev.Timestamp.After(until) })
}

func (a *Agent) shareGaps(rs []registered) {
	if err := a.st.Update(func(s *store.State) bool {
		if !a.settled(s) {
			return false
		}
		owed := map[string][]store.Gap{}
		for _, r := range rs {
			if r.AfterGap == 0 {
				continue
			}
			for _, g := range slices.Concat(s.OwedGaps[r.Key()], s.Gaps) {
				if g.Until.Sub(g.From) > r.AfterGap {
					owed[r.Key()] = append(owed[r.Key()], g)
				}
			}
		}
		s.OwedGaps, s.Gaps = owed, nil
		return true
	}); err != nil {
		a.log.Error("share gaps", "err", err)
	}
}
