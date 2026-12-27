package assistant

import (
	"context"
	"slices"
	"sync"

	"github.com/gopherconjp/assie/internal/app/assistant/talk"
)

type lane struct {
	place talk.Place
	item  int
}

type pool int

const (
	forOthers pool = iota
	forOwnerDM
	forGuests
)

func (l lane) pool() pool {
	switch {
	case l.place == talk.OwnerDM:
		return forOwnerDM
	case l.place.Guest():
		return forGuests
	}
	return forOthers
}

type job struct {
	lane lane
	run  func(context.Context)
}

type jobs struct {
	parallel int
	added    chan struct{}

	mu      sync.Mutex
	waiting []job
	running map[lane]*progress
}

type progress struct {
	asking int
}

func newJobs(parallel int) *jobs {
	return &jobs{parallel: parallel, added: make(chan struct{}, 1), running: map[lane]*progress{}}
}

func (j *jobs) change(fn func()) {
	j.mu.Lock()
	fn()
	j.mu.Unlock()
	select {
	case j.added <- struct{}{}:
	default:
	}
}

func (j *jobs) add(n job) {
	j.change(func() { j.waiting = append(j.waiting, n) })
}

func (j *jobs) finish(l lane) {
	j.change(func() { delete(j.running, l) })
}

func (j *jobs) take() (job, bool) {
	j.mu.Lock()
	defer j.mu.Unlock()
	i := slices.IndexFunc(j.waiting, func(w job) bool { return j.running[w.lane] == nil && j.hasRoom(w.lane.pool()) })
	if i < 0 {
		return job{}, false
	}
	next := j.waiting[i]
	j.waiting = slices.Delete(j.waiting, i, i+1)
	j.running[next.lane] = &progress{}
	return next, true
}

func (j *jobs) hasRoom(p pool) bool {
	room := 1
	if p == forOthers {
		room = j.parallel
	}
	for l, r := range j.running {
		if l.pool() == p && r.asking == 0 {
			room--
		}
	}
	return room > 0
}

func (j *jobs) wait(untilStop context.Context) (job, bool) {
	for untilStop.Err() == nil {
		if next, ok := j.take(); ok {
			return next, true
		}
		select {
		case <-untilStop.Done():
		case <-j.added:
		}
	}
	return job{}, false
}

func (j *jobs) giveRoomWhileAsking(l lane) (answered func()) {
	var r *progress
	j.change(func() {
		if r = j.running[l]; r != nil {
			r.asking++
		}
	})
	return func() {
		if r != nil {
			j.change(func() { r.asking-- })
		}
	}
}

func (j *jobs) count() (running, waiting int) {
	j.mu.Lock()
	defer j.mu.Unlock()
	return len(j.running), len(j.waiting)
}

func (a *Assistant) submit(untilStop context.Context, l lane, run func(context.Context)) bool {
	if untilStop.Err() != nil || !a.load.enter() {
		return false
	}
	a.jobs.add(job{l, run})
	return true
}

func (a *Assistant) work(untilStop, ctx context.Context) {
	var wg sync.WaitGroup
	defer wg.Wait()
	for {
		next, ok := a.jobs.wait(untilStop)
		if !ok {
			return
		}
		wg.Go(func() { a.runJob(ctx, next) })
	}
}

func (a *Assistant) runJob(ctx context.Context, j job) {
	defer a.load.exit()
	defer a.jobs.finish(j.lane)
	j.run(ctx)
}
