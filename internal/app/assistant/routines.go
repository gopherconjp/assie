package assistant

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/gopherconjp/assie/internal/adapter/claude/prompt"
	"github.com/gopherconjp/assie/internal/app/assistant/question"
	"github.com/gopherconjp/assie/internal/app/assistant/sharedfile"
	"github.com/gopherconjp/assie/internal/app/assistant/talk"
	"github.com/gopherconjp/assie/internal/app/assistant/workload"
	"github.com/gopherconjp/assie/internal/app/config"
	"github.com/gopherconjp/assie/internal/app/store"
	"github.com/gopherconjp/assie/internal/pkg/schedule"
)

const (
	routineCheckEvery = time.Minute
	routineSettle     = time.Minute
)

type routines struct {
	fixed []config.Routine
	file  *sharedfile.File
	st    *store.Store
	chat  Chat
	log   *slog.Logger
	now   func() time.Time

	workload  *workload.Workload
	turns     *turns
	questions *question.Book
	runTurn   turnRunner
	caughtUp  atomic.Bool
}

func (rt *routines) work(untilStop, ctx context.Context) {
	tick := time.NewTicker(routineCheckEvery)
	defer tick.Stop()
	for {
		select {
		case <-untilStop.Done():
			return
		case <-tick.C:
			if !rt.changing() {
				rt.workload.RunWithin(func() { rt.runDue(untilStop, ctx) })
			}
		}
	}
}

func (rt *routines) runDue(untilStop, ctx context.Context) {
	rs, skipped := rt.load()
	rt.reportSkipped(ctx, skipped)
	if !slices.ContainsFunc(skipped, func(err error) bool { _, ok := errors.AsType[unreadable](err); return ok }) {
		rt.shareGaps(rs)
	}
	due, ran := map[string]bool{}, map[string]bool{}
	for untilStop.Err() == nil {
		now := rt.now()
		r, ok := rt.nextDue(rs, due, ran, now)
		if !ok {
			return
		}
		var gaps []store.Gap
		if err := rt.st.Update(func(s *store.State) bool {
			s.RoutineLast[r.Key()] = now
			gaps = s.OwedGaps[r.Key()]
			delete(s.OwedGaps, r.Key())
			return true
		}); err != nil {
			rt.log.Error("routine", "name", r.Name, "err", err)
		}
		ran[r.Key()] = true
		l := workload.Lane{Routine: r.Name}
		rt.workload.Begin(l)
		rt.run(ctx, r.Routine, gaps...)
		rt.workload.Finish(l)
		if rt.changing() {
			return
		}
		rs, _ = rt.load()
	}
}

func (rt *routines) nextDue(rs []registered, due, ran map[string]bool, now time.Time) (registered, bool) {
	var state store.State
	rt.st.View(func(s store.State) { state = s })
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

func (rt *routines) changing() bool {
	info, err := os.Stat(rt.file.Path)
	if err != nil {
		return false
	}
	age := rt.now().Sub(info.ModTime())
	return age >= 0 && age < routineSettle
}

func (rt *routines) reportSkipped(ctx context.Context, skipped []error) {
	reasons := make([]string, len(skipped))
	for i, err := range skipped {
		reasons[i] = err.Error()
	}
	var known []string
	rt.st.View(func(s store.State) { known = s.RoutineSkip })
	if slices.Equal(reasons, known) {
		return
	}
	var b strings.Builder
	for _, reason := range reasons {
		if i := slices.Index(known, reason); i >= 0 {
			known = slices.Delete(known, i, i+1)
			continue
		}
		rt.log.Warn("skipped routine", "reason", reason)
		fmt.Fprintf(&b, "\n- %s", reason)
	}
	if b.Len() > 0 {
		if err := rt.chat.Send(ctx, talk.OwnerDM, "", skippedNotice+b.String()); err != nil {
			rt.log.Error("send skipped routines", "err", err)
			return
		}
	}
	if err := rt.st.Update(func(s *store.State) bool { s.RoutineSkip = reasons; return true }); err != nil {
		rt.log.Error("save skipped routines", "err", err)
	}
}

const skippedNotice = "書き方に誤りがあって動かしていないルーティンがあります。ほかのルーティンは動いています（routines.yaml を読めないときは、その中のものは全部止まります）。直すと次の1分から動きます（config.yaml の分は再起動のあと）。"

type registered struct {
	config.Routine
	spec   schedule.Spec
	source string
}

func (r registered) Key() string {
	return r.spec.Key() + " " + r.Name
}

func register(rs []registered, r config.Routine) (registered, error) {
	spec, err := r.Schedule()
	if err != nil {
		return registered{}, err
	}
	added := registered{Routine: r, spec: spec}
	if slices.ContainsFunc(rs, func(c registered) bool { return c.Key() == added.Key() }) {
		return registered{}, fmt.Errorf("routine %q: duplicate name and schedule", r.Name)
	}
	return added, nil
}

type unreadable struct{ error }

func (rt *routines) load() ([]registered, []error) {
	rs := []registered{}
	var skipped []error
	add := func(list []config.Routine, source string) {
		for _, r := range list {
			added, err := register(rs, r)
			if err != nil {
				skipped = append(skipped, fmt.Errorf("%s: %w", source, err))
				continue
			}
			added.source = source
			rs = append(rs, added)
		}
	}
	add(rt.fixed, "config.yaml")
	extra, err := config.LoadRoutines(rt.file.Path)
	if err != nil {
		skipped = append(skipped, unreadable{err})
	}
	add(extra, "routines.yaml")
	return rs, skipped
}

func (rt *routines) run(ctx context.Context, r config.Routine, gaps ...store.Gap) {
	t := rt.turns.begin(notTalking, r.Name)
	t.learnDone(rt.questions.Done())
	res, err := rt.runTurn(ctx, t, nil, prompt.Routine(r.Name, r.Prompt, gaps, question.ViewBefore(rt.questions.AskedBy(r.Name))), "")
	rt.turns.end(t)
	var text, unsent string
	if err != nil {
		text = "実行に失敗しました: " + err.Error()
	} else {
		text, unsent = splitReport(res.Text)
	}
	if unsent != "" {
		rt.log.Info("routine not reported", "name", r.Name, "text", unsent)
	}
	if text == "" {
		return
	}
	if err := rt.chat.Send(ctx, talk.OwnerDM, "", fmt.Sprintf("【%s】\n%s", r.Name, text)); err != nil {
		rt.log.Error("routine send", "name", r.Name, "err", err)
	}
}

func splitReport(reply string) (report, unsent string) {
	lines := strings.Split(strings.TrimSpace(reply), "\n")
	marker := func(line string) bool { return strings.TrimSpace(line) == prompt.NoReport }
	quiet := marker(lines[len(lines)-1])
	text := strings.TrimSpace(strings.Join(slices.DeleteFunc(lines, marker), "\n"))
	if quiet {
		return "", text
	}
	return text, ""
}
