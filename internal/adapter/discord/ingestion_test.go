package discord

import (
	"testing"
	"testing/synctest"
	"time"
)

func Test_newIngestion(t *testing.T) {
	t.Parallel()
	if n := cap(newIngestion().queue); n != 1000 {
		t.Errorf("room for %d", n)
	}
}

func Test_ingestion_next(t *testing.T) {
	t.Parallel()
	g := newIngestion()
	g.queue <- missed{}
	g.stop()
	if _, ok := g.next(); !ok {
		t.Error("what is queued comes first")
	}
	if in, ok := g.next(); ok {
		t.Errorf("took %v after the stop", in)
	}
}

func Test_ingestion_finish(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		g := newIngestion()
		g.running.Go(func() {
			if in, ok := g.next(); ok {
				t.Errorf("took %v from an empty queue", in)
			}
		})
		synctest.Wait()
		start := time.Now()
		g.finish()
		if took := time.Since(start); took != 0 || g.ctx.Err() == nil {
			t.Errorf("took %s, stopped=%v", took, g.ctx.Err())
		}
	})
}

func Test_ingestion_scheduleRetry(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name string
		do   func(g *ingestion)
		want int
	}{
		{"scheduled twice", func(g *ingestion) { g.scheduleRetry(true) }, 1},
		{"caught up", func(g *ingestion) { g.scheduleRetry(false) }, 0},
		{"stopped", func(g *ingestion) { g.stop() }, 0},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				for range 20 {
					g := newIngestion()
					g.scheduleRetry(true)
					c.do(g)
					time.Sleep(2 * catchUpEvery)
					synctest.Wait()
					if n := len(g.queue); n != c.want {
						t.Fatalf("queued %d, want %d", n, c.want)
					}
				}
			})
		})
	}
}
