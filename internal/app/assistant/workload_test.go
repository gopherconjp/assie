package assistant

import (
	"context"
	"testing"
	"testing/synctest"
	"time"
)

func Test_workload_submit(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		a, _, _ := newAgent(t, &RunnerMock{})
		job := func(context.Context) {}
		for range cap(a.work.jobs) {
			if !a.work.submit(t.Context(), a.work.jobs, job) {
				t.Fatal("refused while there was room")
			}
		}
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		if a.work.submit(ctx, a.work.jobs, job) {
			t.Error("accepted into a full queue")
		}
		if h := a.health(); h.Waiting != cap(a.work.jobs) {
			t.Errorf("waiting=%d", h.Waiting)
		}
		runJobs(a)
		cancel()
		if !leaving(a)() {
			t.Error("a refused job must not keep the agent")
		}
		for range 20 {
			if a.work.submit(ctx, a.work.jobs, job) {
				t.Fatal("accepted after both the stop and the leave")
			}
		}
	})
}
