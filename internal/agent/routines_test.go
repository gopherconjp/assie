package agent

import (
	"context"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/gopherconjp/assie/internal/claude"
	"github.com/gopherconjp/assie/internal/config"
	"github.com/gopherconjp/assie/internal/prompt"
	"github.com/gopherconjp/assie/internal/store"
)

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

func TestRoutineAsksAndReportsWhenStopped(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		llm := &RunnerMock{}
		ctx, a, st, chat := stoppedByPosts(t, llm)
		a.cfg.Routines = []config.Routine{{Name: "monitor", Every: time.Hour, Prompt: "p"}}
		llm.RunFunc = func(runCtx context.Context, req claude.Request) (claude.Result, error) {
			if _, err := a.answer(ctx, from(req, mergeQuery("x"))); err != nil {
				t.Error(err)
			}
			return claude.Result{Text: "見ました"}, runCtx.Err()
		}
		a.Run(ctx)
		if qs := questions(st); len(qs) != 1 || qs[0].MessageID != "question" {
			t.Errorf("questions=%+v", qs)
		}
		if got := sent(chat); !slices.Equal(got, []string{"【monitor】\n見ました"}) {
			t.Errorf("sent=%q", got)
		}
	})
}

func TestRoutineRunsOnceWhenStateCannotBeSaved(t *testing.T) {
	llm := replies(claude.Result{Text: prompt.NoReport}, nil)
	a, _, _ := newAgent(t, llm)
	a.cfg.Routines = []config.Routine{{Name: "mail", Every: time.Hour, Prompt: "メールを見る"}}
	blockSaves(t, a)
	a.runRoutines(t.Context(), t.Context())
	a.runRoutines(t.Context(), t.Context())
	if n := len(llm.RunCalls()); n != 1 {
		t.Errorf("routine ran %d times", n)
	}
}
