package workload

import (
	"context"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

func start(untilStop context.Context, w *Workload) (stop func()) {
	untilStop, cancel := context.WithCancel(untilStop)
	done := make(chan struct{})
	go func() { w.Run(untilStop, context.WithoutCancel(untilStop)); close(done) }()
	return func() { cancel(); <-done }
}

func leaving(w *Workload) func() bool {
	var left atomic.Bool
	w.CloseWhenIdle(func() bool { left.Store(true); return true })
	return left.Load
}

func TestWorkload_Submit(t *testing.T) {
	t.Parallel()
	w := New(3)
	ctx, stop := context.WithCancel(t.Context())
	accepted := w.Submit(ctx, Lane{Item: 1}, func(context.Context) {})
	stop()
	if refused := !w.Submit(ctx, Lane{Item: 2}, nil); !accepted || !refused || w.View().Waiting != 1 {
		t.Errorf("accepted=%v refused=%v view=%+v", accepted, refused, w.View())
	}
	left := leaving(w)
	if left() {
		t.Error("left while a job was waiting")
	}
	run, _ := w.Take()
	run(t.Context())
	if !left() {
		t.Error("a refused job must not keep the program")
	}
	if w.Submit(t.Context(), Lane{Item: 3}, nil) || w.View().Waiting != 0 {
		t.Error("accepted after leaving")
	}
}

func TestWorkload_Take(t *testing.T) {
	t.Parallel()
	w := New(1)
	if run, ok := w.Take(); ok || run != nil {
		t.Error("nothing waits")
	}
	ran := false
	w.Submit(t.Context(), Lane{Item: 1}, func(ctx context.Context) {
		ran = ctx == t.Context()
		if v := w.View(); len(v.Running) != 1 {
			t.Errorf("view=%+v", v)
		}
	})
	run, ok := w.Take()
	if !ok || ran {
		t.Fatalf("ok=%v ran=%v", ok, ran)
	}
	run(t.Context())
	if v := w.View(); !ran || len(v.Running) != 0 {
		t.Errorf("ran=%v view=%+v", ran, v)
	}
}

func TestWorkload_Run(t *testing.T) {
	t.Parallel()
	t.Run("a stop waits for every running work and starts no more", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			w := New(3)
			var ended atomic.Int32
			for i := range 5 {
				w.Submit(t.Context(), Lane{Item: i + 1}, func(ctx context.Context) {
					time.Sleep(time.Minute)
					if ctx.Err() == nil {
						ended.Add(1)
					}
				})
			}
			stop := start(t.Context(), w)
			synctest.Wait()
			stop()
			if v := w.View(); ended.Load() != 3 || v.Waiting != 2 || len(v.Running) != 0 {
				t.Errorf("ended=%d view=%+v", ended.Load(), v)
			}
		})
	})

	t.Run("works on what comes later and leaves after the last work", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			w := New(3)
			defer start(t.Context(), w)()
			synctest.Wait()
			for i := range 5 {
				w.Submit(t.Context(), Lane{Item: i + 1}, func(context.Context) { time.Sleep(time.Duration(i+1) * time.Second) })
			}
			left := leaving(w)
			time.Sleep(6 * time.Second)
			synctest.Wait()
			if left() {
				t.Error("left while the last work was running")
			}
			time.Sleep(time.Second)
			synctest.Wait()
			if !left() {
				t.Error("must leave after the last work")
			}
		})
	})
}

func TestWorkload_Start(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		w := New(1)
		end := make(chan struct{})
		ran := false
		w.Start(func() { <-end; ran = true })
		left := leaving(w)
		if left() {
			t.Error("left while the work was running")
		}
		close(end)
		synctest.Wait()
		if !left() || !ran {
			t.Error("did not leave after the work")
		}
		w.Start(func() { t.Error("nothing may start after leaving") })
		synctest.Wait()
	})
}
