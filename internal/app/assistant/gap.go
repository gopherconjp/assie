package assistant

import (
	"context"
	"slices"
	"sync"
	"time"

	"github.com/gopherconjp/assie/internal/app/store"
)

const (
	aliveEvery   = time.Minute
	stoppedAfter = 2 * time.Minute
	settleAfter  = 5 * time.Minute
)

func (a *Assistant) MarkBehind() {
	a.routines.caughtUp.Store(false)
}

func (a *Assistant) MarkCaughtUp() {
	a.routines.caughtUp.Store(true)
}

func (rt *routines) keepAlive(ctx context.Context) (stop func()) {
	ctx, cancel := context.WithCancel(ctx)
	rt.beat()
	var wg sync.WaitGroup
	wg.Go(func() {
		tick := time.NewTicker(aliveEvery)
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
				rt.beat()
			}
		}
	})
	return func() {
		cancel()
		wg.Wait()
		rt.beat()
	}
}

func (rt *routines) beat() {
	now := rt.now()
	if err := rt.st.Update(func(s *store.State) bool {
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
		rt.log.Error("save alive time", "err", err)
	}
}

func (rt *routines) settled(s *store.State) bool {
	if !rt.caughtUp.Load() || len(s.Gaps) == 0 {
		return false
	}
	until := s.Gaps[len(s.Gaps)-1].Until
	return s.AliveAt.Sub(until) >= settleAfter &&
		!slices.ContainsFunc(s.Inbox, func(ev store.Event) bool { return ev.Attempts == 0 && !ev.Timestamp.After(until) })
}

func (rt *routines) shareGaps(rs []registered) {
	if err := rt.st.Update(func(s *store.State) bool {
		if !rt.settled(s) {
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
		rt.log.Error("share gaps", "err", err)
	}
}
