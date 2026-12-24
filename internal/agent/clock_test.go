package agent

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/gopherconjp/assie/internal/claude"
	"github.com/gopherconjp/assie/internal/config"
	"github.com/gopherconjp/assie/internal/prompt"
	"github.com/gopherconjp/assie/internal/store"
)

func TestSavedTimesHaveNoMonotonicClock(t *testing.T) {
	a, st, _ := newAgent(t, replies(claude.Result{Text: prompt.NoReport}, nil))
	a.cfg.Routines = []config.Routine{{Name: "mail", Every: 4 * time.Hour, Prompt: "p"}}
	a.beat()
	a.runRoutines(t.Context(), t.Context())
	a.addItem(prompt.Op{Kind: store.KindTask, Title: "t"})
	a.changeItem(t.Context(), 1, func(*store.Item) bool { return true })
	enqueue(t, a, store.Event{ID: "1", ChannelID: "c", Content: "x"})
	st.View(func(s store.State) {
		for name, at := range map[string]time.Time{
			"alive":    s.AliveAt,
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
		for name, took := range d {
			if strings.Contains(req.Prompt, "「"+name+"」") {
				log = append(log, name+" "+m.now.Format("15:04"))
				m.now = m.now.Add(took)
			}
		}
		return claude.Result{Text: prompt.NoReport}, nil
	}
	return func() []string { return log }
}

func TestLastIsWhenEachRoutineStarted(t *testing.T) {
	m := newMachine(t,
		config.Routine{Name: "a", Every: 4 * time.Hour, Prompt: "p"},
		config.Routine{Name: "b", Every: 4 * time.Hour, Prompt: "p"})
	start := m.now
	takes(m, map[string]time.Duration{"a": 20 * time.Minute, "b": 20 * time.Minute})
	m.runRoutines(t.Context(), t.Context())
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
	m.runRoutines(t.Context(), t.Context())
	if got, want := started(), []string{"a 08:59", "朝 09:39", "b 09:40"}; !slices.Equal(got, want) {
		t.Errorf("started=%q want %q", got, want)
	}
}

func TestRoutineLongerThanItsIntervalDoesNotHoldBackTheOthers(t *testing.T) {
	m := newMachine(t,
		config.Routine{Name: "a", Every: 5 * time.Minute, Prompt: "p"},
		config.Routine{Name: "b", Every: 5 * time.Minute, Prompt: "p"})
	started := takes(m, map[string]time.Duration{"a": 10 * time.Minute, "b": 10 * time.Minute})
	m.runRoutines(t.Context(), t.Context())
	if got, want := started(), []string{"a 23:00", "b 23:10"}; !slices.Equal(got, want) {
		t.Errorf("started=%q want %q", got, want)
	}
}

func TestRoutineDueAtTheStartRunsHoweverLongItWaits(t *testing.T) {
	m := newMachine(t,
		config.Routine{Name: "a", Every: 4 * time.Hour, Prompt: "p"},
		config.Routine{Name: "朝", At: "09:00", Prompt: "p"})
	m.now = time.Date(2026, 12, 24, 9, 50, 0, 0, time.Local)
	started := takes(m, map[string]time.Duration{"a": 15 * time.Minute, "朝": time.Minute})
	m.runRoutines(t.Context(), t.Context())
	if got, want := started(), []string{"a 09:50", "朝 10:05"}; !slices.Equal(got, want) {
		t.Errorf("started=%q want %q", got, want)
	}
}

func TestNoRoutineStartsAfterTheStopSignal(t *testing.T) {
	m := newMachine(t,
		config.Routine{Name: "a", Every: 4 * time.Hour, Prompt: "p"},
		config.Routine{Name: "b", Every: 4 * time.Hour, Prompt: "p"})
	untilStop, stop := context.WithCancel(t.Context())
	m.llm.RunFunc = func(context.Context, claude.Request) (claude.Result, error) {
		stop()
		return claude.Result{Text: prompt.NoReport}, nil
	}
	m.runRoutines(untilStop, t.Context())
	m.runRoutines(untilStop, t.Context())
	if n := len(m.llm.RunCalls()); n != 1 {
		t.Errorf("ran %d times", n)
	}
	m.runRoutines(t.Context(), t.Context())
	if got := prompts(m.llm); len(got) != 2 || !strings.Contains(got[1], "「b」") {
		t.Errorf("the rest must run after a restart: %q", got)
	}
}

func TestCardIsUpdatedAfterTheClockMovedBack(t *testing.T) {
	m := newMachine(t)
	id := addOpenItem(t, m.st, store.Item{Kind: store.KindTask, Title: "t"})
	edit := func(title string) {
		m.changeItem(t.Context(), id, func(it *store.Item) bool { it.Title = title; return true })
	}
	edit("一")
	m.now = m.now.Add(-2 * time.Second)
	edit("二")
	if it := itemOf(m.st, id); !it.SyncedAt.Equal(m.now) {
		t.Errorf("item=%+v", it)
	}
}
