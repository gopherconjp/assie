package assistant

import (
	"context"
	"encoding/json"
	"io"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/gopherconjp/assie/internal/adapter/claude"
	"github.com/gopherconjp/assie/internal/app/assistant/prompt"
	"github.com/gopherconjp/assie/internal/app/assistant/query"
	"github.com/gopherconjp/assie/internal/app/assistant/talk"
	"github.com/gopherconjp/assie/internal/app/assistant/workload"
	"github.com/gopherconjp/assie/internal/app/config"
	"github.com/gopherconjp/assie/internal/app/handover"
	"github.com/gopherconjp/assie/internal/app/health"
	"github.com/gopherconjp/assie/internal/app/store"
)

func healthOf(t *testing.T, a *Assistant) (health.Health, string) {
	t.Helper()
	out := ask(t, a, query.Query{Name: query.Health})
	var h health.Health
	if err := json.Unmarshal([]byte(out), &h); err != nil {
		t.Fatal(err)
	}
	return h, out
}

func TestAssistant_health(t *testing.T) {
	t.Parallel()
	t.Run("counts what waits for the owner without the text", func(t *testing.T) {
		t.Parallel()
		a, st, _ := newAgent(t, &RunnerMock{})
		update(t, st, func(s *store.State) {
			for _, it := range []store.Item{{Kind: store.KindTask, Title: "秘密の件"}, {Kind: store.KindDecide}, {Kind: store.KindInfo}} {
				s.AddItem(it, time.Now())
			}
			s.AddItem(store.Item{Kind: store.KindTask}, time.Now()).Status = store.StatusDone
			s.Questions = []store.Question{{ID: 1, Text: "秘密の質問"}, {ID: 2, Expired: true}, {ID: 4, Text: "秘密の質問"}, {ID: 3, ChannelID: "c", RequestID: "r", Member: "21"}}
		})
		a.ShowHealth(HealthSources{Failures: func() []health.Failure { return []health.Failure{{Kind: "reflect"}} }})
		defer a.work.GiveRoomWhileAsking(workload.Lane{}, true)()
		h, out := healthOf(t, a)
		if h.Unanswered != 5 || h.Permissions != 1 || h.Questions != 2 || h.Items != 2 || h.Version == "" || h.StartedAt.IsZero() || len(h.Errors) != 1 {
			t.Errorf("health=%+v", h)
		}
		if strings.Contains(out, "秘密") {
			t.Errorf("the text must stay on the machine: %s", out)
		}
	})

	t.Run("counts running and waiting work", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			a, _, _ := newAgent(t, &RunnerMock{})
			ctx, stop := context.WithCancel(t.Context())
			finish := make(chan struct{})
			for _, l := range []workload.Lane{{Item: 1}, {Item: 1}, {Item: 2}, {Place: talk.OwnerDM}} {
				a.work.Submit(ctx, l, func(context.Context) { <-finish })
			}
			done := make(chan struct{})
			go func() { a.work.Run(ctx, ctx); close(done) }()
			synctest.Wait()
			if h := a.health(); h.Running != 3 || h.Waiting != 1 {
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
	})

	t.Run("shows what runs in the order of the start", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			a, st, _ := newAgent(t, &RunnerMock{})
			a.ShowHealth(HealthSources{ChannelName: func(id string) string { return "name of " + id }})
			update(t, st, func(s *store.State) { s.AddItem(store.Item{Kind: store.KindTask, Title: "秘密の件"}, time.Now()) })
			start := time.Now()
			lanes := []workload.Lane{{Routine: "a"}, {Item: 1}, {Place: talk.Member("c9", "4242")}, {Place: talk.OwnerDM}}
			for _, l := range lanes {
				a.work.Begin(l)
				time.Sleep(time.Minute)
			}
			first, second := a.work.GiveRoomWhileAsking(lanes[1], true), a.work.GiveRoomWhileAsking(lanes[1], true)
			h, out := healthOf(t, a)
			want := []health.Work{{Kind: health.RoutineWork, Name: "a"}, {Kind: health.ItemWork, Item: 1, Asking: true}, {Kind: health.ChannelWork, Name: "name of c9"}, {Kind: health.DMWork}}
			if len(h.Works) != len(want) || h.Running != len(want) || h.Permissions != 2 {
				t.Fatalf("health=%+v", h)
			}
			for i, w := range h.Works {
				if at := start.Add(time.Duration(i) * time.Minute); !w.StartedAt.Equal(at) {
					t.Errorf("%d: started at %s, want %s", i, w.StartedAt, at)
				}
				if w.StartedAt = (time.Time{}); w != want[i] {
					t.Errorf("%d: work=%+v, want %+v", i, w, want[i])
				}
			}
			for _, secret := range []string{"秘密", "4242"} {
				if strings.Contains(out, secret) {
					t.Errorf("%s must stay on the machine: %s", secret, out)
				}
			}
			first()
			if h = a.health(); !h.Works[1].Asking || h.Permissions != 1 {
				t.Errorf("health=%+v", h)
			}
			member := a.work.GiveRoomWhileAsking(lanes[2], false)
			second()
			if h = a.health(); h.Works[1].Asking || h.Works[2].Asking || h.Permissions != 0 {
				t.Errorf("only what the owner answers counts: %+v", h)
			}
			member()
		})
	})

	t.Run("does not show the works to members", func(t *testing.T) {
		t.Parallel()
		a, _, _ := newAgent(t, &RunnerMock{})
		a.work.Begin(workload.Lane{Place: talk.OwnerDM})
		member, owner := a.talks.turns.talk(talk.Member("c9", "21")), a.talks.turns.talk(talk.OwnerDM)
		shows := func(turn string, works int) {
			t.Helper()
			var h health.Health
			if err := json.Unmarshal([]byte(ask(t, a, query.Query{Name: query.Health, Turn: turn})), &h); err != nil {
				t.Fatal(err)
			}
			if len(h.Works) != works || h.Running != 1 {
				t.Errorf("turn %q: health=%+v", turn, h)
			}
		}
		shows(member.key, 0)
		shows("", 1)
		shows(owner.key, 1)
		a.talks.turns.end(member)
		shows(member.key, 0)
	})

	t.Run("agrees with the counts while works come and go", func(t *testing.T) {
		t.Parallel()
		a, _, _ := newAgent(t, &RunnerMock{})
		stop := running(t.Context(), a)
		var wg sync.WaitGroup
		for i := range 20 {
			wg.Add(1)
			a.work.Submit(t.Context(), workload.Lane{Item: i + 1}, func(context.Context) {
				defer wg.Done()
				a.work.GiveRoomWhileAsking(workload.Lane{Item: i + 1}, true)()
			})
		}
		for range 200 {
			h := a.health()
			asking := 0
			for _, w := range h.Works {
				if w.Asking {
					asking++
				}
			}
			if len(h.Works) != h.Running || asking != h.Permissions {
				t.Errorf("health=%+v", h)
			}
		}
		wg.Wait()
		stop()
	})

	t.Run("counts the running routine", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			llm := &RunnerMock{}
			a, _, _ := newAgent(t, llm)
			a.routines.Fixed = []config.Routine{{Name: "a", Every: 4 * time.Hour, Prompt: "p"}}
			count := -1
			llm.RunFunc = func(context.Context, claude.Request) (claude.Result, error) {
				h := a.health()
				count = h.Running
				if len(h.Works) != 1 || h.Works[0].Kind != health.RoutineWork || h.Works[0].Name != "a" {
					t.Errorf("works=%+v", h.Works)
				}
				return claude.Result{Text: prompt.NoReport}, nil
			}
			stop := running(t.Context(), a)
			time.Sleep(time.Minute + time.Second)
			stop()
			if after := a.health().Running; count != 1 || after != 0 {
				t.Errorf("running=%d after=%d", count, after)
			}
		})
	})

	t.Run("shows the deploy without the reason", func(t *testing.T) {
		t.Parallel()
		a, _, _ := newAgent(t, &RunnerMock{})
		told := strings.NewReader(`{"type":"deploy","deploy":{"state":"failed","version":"v0.9.0","at":"2026-12-24T20:00:00Z","error":"秘密の理由"}}` + "\n")
		link, _ := handover.Connect(t.Context(), told, io.Discard)
		<-link.Orphaned()
		a.RunUnder(link, "/copy/assie")
		h, out := healthOf(t, a)
		at := time.Date(2026, 12, 24, 20, 0, 0, 0, time.UTC)
		if d := h.Deploy; d == nil || d.State != "failed" || d.Version != "v0.9.0" || !d.At.Equal(at) {
			t.Errorf("deploy=%+v", h.Deploy)
		}
		if strings.Contains(out, "秘密") {
			t.Errorf("the reason must stay on the machine: %s", out)
		}
	})
}
