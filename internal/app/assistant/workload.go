package assistant

import (
	"context"
	"sync/atomic"
)

type workload struct {
	jobs      chan func(context.Context)
	guestJobs chan func(context.Context)
	load      load
	waiting   atomic.Int64
	running   atomic.Int64
}

func (w *workload) submit(untilStop context.Context, queue chan<- func(context.Context), job func(context.Context)) bool {
	if untilStop.Err() != nil || !w.load.enter() {
		return false
	}
	w.waiting.Add(1)
	counted := func(ctx context.Context) {
		defer w.load.exit()
		w.waiting.Add(-1)
		w.running.Add(1)
		defer w.running.Add(-1)
		job(ctx)
	}
	select {
	case queue <- counted:
		return true
	case <-untilStop.Done():
		w.waiting.Add(-1)
		w.load.exit()
		return false
	}
}

func (w *workload) run(untilStop, ctx context.Context, queue <-chan func(context.Context)) {
	for {
		select {
		case <-untilStop.Done():
			return
		case job := <-queue:
			job(ctx)
		}
	}
}

func (w *workload) start(fn func()) {
	if !w.load.enter() {
		return
	}
	go func() {
		defer w.load.exit()
		fn()
	}()
}
