package assistant

import (
	"context"
	"slices"
	"sync"
	"time"

	"github.com/gopherconjp/assie/internal/app/assistant/talk"
)

type lane struct {
	place   talk.Place
	item    int
	routine string
}

type pool int

const (
	forOthers pool = iota
	forOwnerDM
	forGuests
	forRoutines
)

func (l lane) pool() pool {
	switch {
	case l.place == talk.OwnerDM:
		return forOwnerDM
	case l.place.Guest():
		return forGuests
	case l.routine != "":
		return forRoutines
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

	askingOwner int
}

type progress struct {
	startedAt   time.Time
	asking      int
	askingOwner int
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

func (j *jobs) start(l lane) {
	j.change(func() { j.running[l] = &progress{startedAt: time.Now()} })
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
	j.running[next.lane] = &progress{startedAt: time.Now()}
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

func (j *jobs) giveRoomWhileAsking(l lane, owner bool) (answered func()) {
	asked := 0
	if owner {
		asked = 1
	}
	var r *progress
	j.change(func() {
		if r = j.running[l]; r == nil {
			r = &progress{}
		}
		r.asking++
		r.askingOwner += asked
		j.askingOwner += asked
	})
	return func() {
		j.change(func() {
			r.asking--
			r.askingOwner -= asked
			j.askingOwner -= asked
		})
	}
}

type runningWork struct {
	lane     lane
	progress progress
}

type jobsView struct {
	running     []runningWork
	waiting     int
	askingOwner int
}

func (j *jobs) view() jobsView {
	j.mu.Lock()
	defer j.mu.Unlock()
	v := jobsView{waiting: len(j.waiting), askingOwner: j.askingOwner}
	for l, p := range j.running {
		v.running = append(v.running, runningWork{l, *p})
	}
	slices.SortFunc(v.running, func(a, b runningWork) int { return a.progress.startedAt.Compare(b.progress.startedAt) })
	return v
}
