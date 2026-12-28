package assistant

import (
	"context"
	"encoding/json"
	"io"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/gopherconjp/assie/internal/adapter/claude"
	"github.com/gopherconjp/assie/internal/adapter/claude/prompt"
	"github.com/gopherconjp/assie/internal/app/assistant/query"
	"github.com/gopherconjp/assie/internal/app/assistant/talk"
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
		a.ShowHealth(HealthSources{
			Failures:    func() []health.Failure { return []health.Failure{{Kind: "reflect"}} },
			Permissions: func() int { return 1 },
		})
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
			for _, l := range []lane{{item: 1}, {item: 1}, {item: 2}, {place: talk.OwnerDM}} {
				a.work.submit(ctx, l, func(context.Context) { <-finish })
			}
			done := make(chan struct{})
			go func() { a.work.run(ctx, ctx); close(done) }()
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

	t.Run("counts the running routine", func(t *testing.T) {
		t.Parallel()
		m := newMachine(t, config.Routine{Name: "a", Every: 4 * time.Hour, Prompt: "p"})
		running := -1
		m.llm.RunFunc = func(context.Context, claude.Request) (claude.Result, error) {
			running = m.health().Running
			return claude.Result{Text: prompt.NoReport}, nil
		}
		m.routines.runDue(t.Context(), t.Context())
		if after := m.health().Running; running != 1 || after != 0 {
			t.Errorf("running=%d after=%d", running, after)
		}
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
