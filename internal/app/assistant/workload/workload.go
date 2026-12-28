package workload

import (
	"context"
	"sync"
)

type Workload struct {
	jobs
	load
}

func New(parallel int) *Workload { return &Workload{jobs: newJobs(parallel)} }

func (w *Workload) Submit(untilStop context.Context, l Lane, run func(context.Context)) bool {
	if untilStop.Err() != nil || !w.Enter() {
		return false
	}
	w.add(job{l, run})
	return true
}

func (w *Workload) Run(untilStop, ctx context.Context) {
	var wg sync.WaitGroup
	defer wg.Wait()
	for {
		run, ok := w.wait(untilStop)
		if !ok {
			return
		}
		wg.Go(func() { run(ctx) })
	}
}

func (w *Workload) wait(untilStop context.Context) (run func(context.Context), ok bool) {
	for untilStop.Err() == nil {
		if next, taken := w.Take(); taken {
			return next, true
		}
		select {
		case <-untilStop.Done():
		case <-w.added:
		}
	}
	return nil, false
}

func (w *Workload) Take() (run func(context.Context), ok bool) {
	next, ok := w.take()
	if !ok {
		return nil, false
	}
	return func(ctx context.Context) {
		defer w.Exit()
		defer w.Finish(next.lane)
		next.run(ctx)
	}, true
}

func (w *Workload) Start(fn func()) {
	if !w.Enter() {
		return
	}
	go func() {
		defer w.Exit()
		fn()
	}()
}
