package agent

import (
	"testing"
	"time"

	"github.com/gopherconjp/assie/internal/claude"
	"github.com/gopherconjp/assie/internal/config"
	"github.com/gopherconjp/assie/internal/store"
)

func TestSavedTimesHaveNoMonotonicClock(t *testing.T) {
	a, st, _ := newAgent(t, replies(claude.Result{Text: noReport}, nil))
	a.cfg.Routines = []config.Routine{{Name: "mail", Every: 4 * time.Hour, Prompt: "p"}}
	a.runRoutines(t.Context())
	a.addItem(op{Kind: store.KindTask, Title: "t"})
	a.changeItem(t.Context(), 1, func(*store.Item) bool { return true })
	enqueue(t, a, store.Event{ID: "1", ChannelID: "c", Content: "x"})
	st.View(func(s store.State) {
		for name, at := range map[string]time.Time{
			"last":     s.RoutineLast["every=4h0m0s mail"],
			"created":  s.Item(1).CreatedAt,
			"updated":  s.Item(1).UpdatedAt,
			"enqueued": s.Inbox[0].EnqueuedAt,
		} {
			if at.IsZero() || at != at.Round(0) {
				t.Errorf("%s=%v", name, at)
			}
		}
	})
}
