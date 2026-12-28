package assistant

import (
	"context"
	"sync"
	"sync/atomic"
)

type workload struct {
	jobs      *jobs
	load      load
	inRoutine atomic.Bool
}

func (w *workload) submit(untilStop context.Context, l lane, run func(context.Context)) bool {
	if untilStop.Err() != nil || !w.load.enter() {
		return false
	}
	w.jobs.add(job{l, run})
	return true
}

func (w *workload) run(untilStop, ctx context.Context) {
	var wg sync.WaitGroup
	defer wg.Wait()
	for {
		next, ok := w.jobs.wait(untilStop)
		if !ok {
			return
		}
		wg.Go(func() { w.runJob(ctx, next) })
	}
}

func (w *workload) runJob(ctx context.Context, j job) {
	defer w.load.exit()
	defer w.jobs.finish(j.lane)
	j.run(ctx)
}

func (w *workload) count() (running, waiting int) {
	running, waiting = w.jobs.count()
	if w.inRoutine.Load() {
		running++
	}
	return running, waiting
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
