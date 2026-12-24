package agent

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/gopherconjp/assie/internal/store"
	"github.com/gopherconjp/assie/internal/watch"
)

func healthOf(t *testing.T, a *Agent) (watch.Health, string) {
	t.Helper()
	out := ask(t, a, Query{Name: QueryHealth})
	var h watch.Health
	if err := json.Unmarshal([]byte(out), &h); err != nil {
		t.Fatal(err)
	}
	return h, out
}

func TestHealthCountsWhatWaitsForTheOwnerWithoutTheText(t *testing.T) {
	a, st, _ := newAgent(t, &RunnerMock{})
	update(t, st, func(s *store.State) {
		for _, it := range []store.Item{{Kind: store.KindTask, Title: "秘密の件"}, {Kind: store.KindDecide}, {Kind: store.KindInfo}} {
			s.AddItem(it, time.Now())
		}
		s.AddItem(store.Item{Kind: store.KindTask}, time.Now()).Status = store.StatusDone
		s.Questions = []store.Question{{ID: 1, Text: "秘密の質問"}, {ID: 2, Expired: true}, {ID: 3, ChannelID: "c", RequestID: "r", Member: "21"}}
	})
	a.ShowHealth(HealthSources{
		Failures:    func() []watch.Failure { return []watch.Failure{{Kind: "reflect"}} },
		Permissions: func() int { return 1 },
	})
	h, out := healthOf(t, a)
	if h.Unanswered != 4 || h.Version == "" || h.StartedAt.IsZero() || len(h.Errors) != 1 {
		t.Errorf("health=%+v", h)
	}
	if strings.Contains(out, "秘密") {
		t.Errorf("the text must stay on the machine: %s", out)
	}
}

func TestHealthCountsRunningAndWaitingWork(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		a, _, _ := newAgent(t, &RunnerMock{})
		ctx, stop := context.WithCancel(t.Context())
		finish := make(chan struct{})
		for range 3 {
			a.submit(ctx, a.jobs, func(context.Context) { <-finish })
		}
		done := make(chan struct{})
		go func() { a.work(ctx, ctx, a.jobs); close(done) }()
		synctest.Wait()
		if h := a.health(); h.Running != 1 || h.Waiting != 2 {
			t.Errorf("running=%d waiting=%d", h.Running, h.Waiting)
		}
		close(finish)
		synctest.Wait()
		if h := a.health(); h.Running != 0 || h.Waiting != 0 {
			t.Errorf("running=%d waiting=%d", h.Running, h.Waiting)
		}
		stop()
		<-done
	})
}
