package agent

import (
	"context"
	"slices"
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

func takes(m *machine, d map[string]time.Duration) (started func() []string) {
	var log []string
	m.llm.RunFunc = func(_ context.Context, req claude.Request) (claude.Result, error) {
		for name, d := range d {
			if req.Prompt == routinePrompt(name, "p", nil, m.askedBy(name)) {
				log = append(log, name+" "+m.now.Format("15:04"))
				m.now = m.now.Add(d)
			}
		}
		return claude.Result{Text: noReport}, nil
	}
	return func() []string { return log }
}

func TestLastIsWhenEachRoutineStarted(t *testing.T) {
	m := newMachine(t,
		config.Routine{Name: "a", Every: 4 * time.Hour, Prompt: "p"},
		config.Routine{Name: "b", Every: 4 * time.Hour, Prompt: "p"})
	start := m.now
	takes(m, map[string]time.Duration{"a": 20 * time.Minute, "b": 20 * time.Minute})
	m.runRoutines(t.Context())
	m.st.View(func(s store.State) {
		a, b := s.RoutineLast["every=4h0m0s a"], s.RoutineLast["every=4h0m0s b"]
		if !a.Equal(start) || !b.Equal(start.Add(20*time.Minute)) {
			t.Errorf("a=%v b=%v", a, b)
		}
	})
}

func TestRoutineThatComesDueMeanwhileRunsInTheSameRound(t *testing.T) {
	m := newMachine(t,
		config.Routine{Name: "朝", At: "09:00", Prompt: "p"},
		config.Routine{Name: "a", Every: 4 * time.Hour, Prompt: "p"},
		config.Routine{Name: "b", Every: 4 * time.Hour, Prompt: "p"})
	m.now = time.Date(2026, 12, 24, 8, 59, 0, 0, time.Local)
	started := takes(m, map[string]time.Duration{"朝": time.Minute, "a": 40 * time.Minute, "b": 40 * time.Minute})
	m.runRoutines(t.Context())
	if got, want := started(), []string{"a 08:59", "朝 09:39", "b 09:40"}; !slices.Equal(got, want) {
		t.Errorf("started=%q want %q", got, want)
	}
}

func TestRoutineLongerThanItsIntervalDoesNotHoldBackTheOthers(t *testing.T) {
	m := newMachine(t,
		config.Routine{Name: "a", Every: 5 * time.Minute, Prompt: "p"},
		config.Routine{Name: "b", Every: 5 * time.Minute, Prompt: "p"})
	started := takes(m, map[string]time.Duration{"a": 10 * time.Minute, "b": 10 * time.Minute})
	m.runRoutines(t.Context())
	if got, want := started(), []string{"a 23:00", "b 23:10"}; !slices.Equal(got, want) {
		t.Errorf("started=%q want %q", got, want)
	}
}
