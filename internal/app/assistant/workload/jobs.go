package workload

import (
	"context"
	"slices"
	"sync"
	"time"

	"github.com/gopherconjp/assie/internal/app/assistant/talk"
)

type Lane struct {
	Place   talk.Place
	Item    int
	Routine string
}

type pool int

const (
	forOthers pool = iota
	forOwnerDM
	forGuests
	forRoutines
)

func (l Lane) pool() pool {
	switch {
	case l.Place == talk.OwnerDM:
		return forOwnerDM
	case l.Place.Guest():
		return forGuests
	case l.Routine != "":
		return forRoutines
	}
	return forOthers
}

type job struct {
	lane Lane
	run  func(context.Context)
}

type jobs struct {
	parallel int
	added    chan struct{}

	mu      sync.Mutex
	waiting []job
	running map[Lane]*progress

	askingOwner int
}

type progress struct {
	startedAt   time.Time
	asking      int
	askingOwner int
}

func newJobs(parallel int) jobs {
	return jobs{parallel: parallel, added: make(chan struct{}, 1), running: map[Lane]*progress{}}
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

func (j *jobs) Begin(l Lane) {
	j.change(func() { j.running[l] = &progress{startedAt: time.Now()} })
}

func (j *jobs) Finish(l Lane) {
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

func (j *jobs) GiveRoomWhileAsking(l Lane, owner bool) (answered func()) {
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

type Running struct {
	Lane        Lane
	StartedAt   time.Time
	AskingOwner bool
}

type View struct {
	Running     []Running
	Waiting     int
	AskingOwner int
}

func (j *jobs) View() View {
	j.mu.Lock()
	defer j.mu.Unlock()
	v := View{Waiting: len(j.waiting), AskingOwner: j.askingOwner}
	for l, p := range j.running {
		v.Running = append(v.Running, Running{l, p.startedAt, p.askingOwner > 0})
	}
	slices.SortFunc(v.Running, func(a, b Running) int { return a.StartedAt.Compare(b.StartedAt) })
	return v
}
