package routine

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/gopherconjp/assie/internal/app/assistant/talk"
	"github.com/gopherconjp/assie/internal/app/assistant/workload"
	"github.com/gopherconjp/assie/internal/app/store"
	"github.com/gopherconjp/assie/internal/pkg/schedule"
)

const (
	checkEvery = time.Minute
	editSettle = time.Minute
)

func (rt *Routines) Watch(untilStop, ctx context.Context) {
	tick := time.NewTicker(checkEvery)
	defer tick.Stop()
	for {
		select {
		case <-untilStop.Done():
			return
		case <-tick.C:
			if !rt.changing() {
				rt.Workload.RunWithin(func() { rt.runDue(untilStop, ctx) })
			}
		}
	}
}

func (rt *Routines) runDue(untilStop, ctx context.Context) {
	rs, skipped := rt.load()
	rt.reportSkipped(ctx, skipped)
	if !slices.ContainsFunc(skipped, func(err error) bool { _, ok := errors.AsType[unreadable](err); return ok }) {
		rt.shareGaps(rs)
	}
	due, ran := map[string]bool{}, map[string]bool{}
	for untilStop.Err() == nil {
		now := rt.Now()
		r, ok := rt.nextDue(rs, due, ran, now)
		if !ok {
			return
		}
		var gaps []store.Gap
		if err := rt.Store.Update(func(s *store.State) bool {
			s.RoutineLast[r.Key()] = now
			gaps = s.OwedGaps[r.Key()]
			delete(s.OwedGaps, r.Key())
			return true
		}); err != nil {
			rt.Log.Error("routine", "name", r.Name, "err", err)
		}
		ran[r.Key()] = true
		l := workload.Lane{Routine: r.Name}
		rt.Workload.Begin(l)
		rt.Run(ctx, r.Routine, gaps)
		rt.Workload.Finish(l)
		if rt.changing() {
			return
		}
		rs, _ = rt.load()
	}
}

func (rt *Routines) nextDue(rs []registered, due, ran map[string]bool, now time.Time) (registered, bool) {
	var state store.State
	rt.Store.View(func(s store.State) { state = s })
	for _, r := range rs {
		if len(state.OwedGaps[r.Key()]) > 0 || schedule.Due(r.spec, state.RoutineLast[r.Key()], now) {
			due[r.Key()] = true
		}
	}
	i := slices.IndexFunc(rs, func(r registered) bool { return due[r.Key()] && !ran[r.Key()] })
	if i < 0 {
		return registered{}, false
	}
	return rs[i], true
}

func (rt *Routines) changing() bool {
	info, err := os.Stat(rt.File.Path)
	if err != nil {
		return false
	}
	age := rt.Now().Sub(info.ModTime())
	return age >= 0 && age < editSettle
}

func (rt *Routines) reportSkipped(ctx context.Context, skipped []error) {
	reasons := make([]string, len(skipped))
	for i, err := range skipped {
		reasons[i] = err.Error()
	}
	var known []string
	rt.Store.View(func(s store.State) { known = s.RoutineSkip })
	if slices.Equal(reasons, known) {
		return
	}
	var b strings.Builder
	for _, reason := range reasons {
		if i := slices.Index(known, reason); i >= 0 {
			known = slices.Delete(known, i, i+1)
			continue
		}
		rt.Log.Warn("skipped routine", "reason", reason)
		fmt.Fprintf(&b, "\n- %s", reason)
	}
	if b.Len() > 0 {
		if err := rt.Chat.Send(ctx, talk.OwnerDM, "", skippedNotice+b.String()); err != nil {
			rt.Log.Error("send skipped routines", "err", err)
			return
		}
	}
	if err := rt.Store.Update(func(s *store.State) bool { s.RoutineSkip = reasons; return true }); err != nil {
		rt.Log.Error("save skipped routines", "err", err)
	}
}

const skippedNotice = "書き方に誤りがあって動かしていないルーティンがあります。ほかのルーティンは動いています（routines.yaml を読めないときは、その中のものは全部止まります）。直すと次の1分から動きます（config.yaml の分は再起動のあと）。"
