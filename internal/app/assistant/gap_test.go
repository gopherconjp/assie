package assistant

import (
	"context"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/gopherconjp/assie/internal/adapter/claude"
	"github.com/gopherconjp/assie/internal/adapter/claude/prompt"
	"github.com/gopherconjp/assie/internal/app/config"
	"github.com/gopherconjp/assie/internal/app/store"
)

type machine struct {
	*Assistant
	st  *store.Store
	llm *RunnerMock
	now time.Time
}

func newMachine(t *testing.T, rs ...config.Routine) *machine {
	t.Helper()
	llm := replies(claude.Result{Text: prompt.NoReport}, nil)
	a, st, _ := newAgent(t, llm)
	a.routines.fixed = rs
	m := &machine{Assistant: a, st: st, llm: llm, now: time.Date(2026, 12, 23, 23, 0, 0, 0, time.Local)}
	a.now = func() time.Time { return m.now }
	a.MarkCaughtUp()
	return m
}

func (m *machine) awake(t *testing.T, d time.Duration) {
	t.Helper()
	for end := m.now.Add(d); m.now.Before(end); {
		m.now = m.now.Add(aliveEvery)
		m.routines.beat()
		m.routines.runDue(t.Context(), t.Context())
	}
}

func (m *machine) asleep(d time.Duration) {
	m.now = m.now.Add(d)
	m.routines.beat()
}

func (m *machine) gaps() []store.Gap {
	var gaps []store.Gap
	m.st.View(func(s store.State) { gaps = s.Gaps })
	return gaps
}

func stretch(from, until time.Time) string {
	return prompt.LocalTime(from) + " から " + prompt.LocalTime(until) + " まで"
}

func afterGap(name string, d time.Duration) config.Routine {
	return config.Routine{Name: name, AfterGap: d, Prompt: "続きを確かめる"}
}

func Test_routines_beat(t *testing.T) {
	t.Parallel()
	t.Run("after gap runs once per gap", func(t *testing.T) {
		t.Parallel()
		m := newMachine(t, afterGap("復帰", 30*time.Minute))
		m.awake(t, 10*time.Minute)
		if n := len(m.llm.RunCalls()); n != 0 {
			t.Fatalf("ran %d times without a gap", n)
		}
		from := m.now
		m.asleep(8 * time.Hour)
		until := m.now
		m.routines.runDue(t.Context(), t.Context())
		m.awake(t, settleAfter-aliveEvery)
		if n := len(m.llm.RunCalls()); n != 0 {
			t.Fatalf("ran %d times before the machine settled", n)
		}
		m.awake(t, time.Hour)
		got := prompts(m.llm)
		if len(got) != 1 || !strings.Contains(got[0], "続きを確かめる") || !strings.Contains(got[0], stretch(from, until)) {
			t.Fatalf("prompts=%q", got)
		}
		m.asleep(8 * time.Hour)
		m.awake(t, time.Hour)
		if n := len(m.llm.RunCalls()); n != 2 {
			t.Errorf("ran %d times after two gaps", n)
		}
	})

	t.Run("after gap needs a longer gap", func(t *testing.T) {
		t.Parallel()
		for _, c := range []struct {
			gap  time.Duration
			runs int
		}{{30 * time.Minute, 0}, {30*time.Minute + time.Second, 1}} {
			m := newMachine(t, afterGap("復帰", 30*time.Minute))
			m.routines.beat()
			m.asleep(c.gap)
			m.awake(t, 10*time.Minute)
			if n := len(m.llm.RunCalls()); n != c.runs {
				t.Errorf("%s: ran %d times, want %d", c.gap, n, c.runs)
			}
			if got := m.gaps(); len(got) != 0 {
				t.Errorf("%s: gaps=%v", c.gap, got)
			}
		}
	})

	t.Run("short delay is not a gap", func(t *testing.T) {
		t.Parallel()
		m := newMachine(t)
		m.routines.beat()
		m.asleep(stoppedAfter)
		if got := m.gaps(); len(got) != 0 {
			t.Errorf("gaps=%v", got)
		}
		m.asleep(stoppedAfter + 1)
		if got := m.gaps(); len(got) != 1 {
			t.Errorf("gaps=%v", got)
		}
	})

	t.Run("clock moved back is not a gap", func(t *testing.T) {
		t.Parallel()
		m := newMachine(t, afterGap("復帰", 5*time.Minute))
		m.routines.beat()
		m.asleep(-time.Hour)
		m.awake(t, 10*time.Minute)
		if n := len(m.llm.RunCalls()); n != 0 || len(m.gaps()) != 0 {
			t.Errorf("runs=%d gaps=%v", n, m.gaps())
		}
	})

	t.Run("brief wakes are one gap", func(t *testing.T) {
		t.Parallel()
		m := newMachine(t, afterGap("復帰", time.Hour))
		m.routines.beat()
		from := m.now
		for range 6 {
			m.asleep(15 * time.Minute)
			m.awake(t, settleAfter-aliveEvery)
		}
		m.asleep(15 * time.Minute)
		until := m.now
		if n := len(m.llm.RunCalls()); n != 0 {
			t.Fatalf("ran %d times between brief wakes", n)
		}
		m.awake(t, time.Hour)
		if got := prompts(m.llm); len(got) != 1 || !strings.Contains(got[0], stretch(from, until)) {
			t.Errorf("prompts=%q", got)
		}
	})

	t.Run("gaps with time awake between are told", func(t *testing.T) {
		t.Parallel()
		m := newMachine(t, afterGap("短い", 5*time.Minute), afterGap("長い", time.Hour))
		enqueue(t, m.Assistant, store.Event{ID: "1", ChannelID: "c", Content: "x", Timestamp: m.now})
		m.routines.beat()
		var want []string
		for _, d := range []time.Duration{50 * time.Minute, 2 * time.Hour} {
			from := m.now
			m.asleep(d)
			want = append(want, stretch(from, m.now))
			m.awake(t, 20*time.Minute)
		}
		if n := len(m.llm.RunCalls()); n != 0 {
			t.Fatalf("ran %d times before the unread was digested", n)
		}
		update(t, m.st, func(s *store.State) { s.Inbox = nil })
		m.awake(t, 10*time.Minute)
		got := prompts(m.llm)
		if len(got) != 2 {
			t.Fatalf("prompts=%q", got)
		}
		if !strings.Contains(got[0], want[0]) || !strings.Contains(got[0], want[1]) {
			t.Errorf("both gaps are longer than 5m: %q", got[0])
		}
		if strings.Contains(got[1], want[0]) || !strings.Contains(got[1], want[1]) {
			t.Errorf("only the second gap is longer than 1h: %q", got[1])
		}
	})

	t.Run("after gap waits for unread of the gap", func(t *testing.T) {
		t.Parallel()
		for _, c := range []struct {
			name string
			ev   func(until time.Time) store.Event
			runs int
		}{
			{"posted during the gap", func(until time.Time) store.Event { return store.Event{Timestamp: until} }, 0},
			{"posted after the gap", func(until time.Time) store.Event { return store.Event{Timestamp: until.Add(1)} }, 1},
			{"waiting for a retry", func(until time.Time) store.Event {
				return store.Event{Timestamp: until, Attempts: 1, RetryAt: until.Add(time.Hour)}
			}, 1},
		} {
			m := newMachine(t, afterGap("復帰", 30*time.Minute))
			m.routines.beat()
			m.asleep(time.Hour)
			ev := c.ev(m.now)
			update(t, m.st, func(s *store.State) { s.Inbox = []store.Event{ev} })
			m.awake(t, 10*time.Minute)
			if n := len(m.llm.RunCalls()); n != c.runs {
				t.Errorf("%s: ran %d times, want %d", c.name, n, c.runs)
			}
		}
	})

	t.Run("routine added later does not run for an old gap", func(t *testing.T) {
		t.Parallel()
		m := newMachine(t)
		m.routines.beat()
		m.asleep(8 * time.Hour)
		m.awake(t, 10*time.Minute)
		m.routines.fixed = []config.Routine{afterGap("復帰", 30*time.Minute)}
		m.awake(t, 10*time.Minute)
		if n := len(m.llm.RunCalls()); n != 0 {
			t.Errorf("ran %d times", n)
		}
	})

	t.Run("gap survives a restart before it runs", func(t *testing.T) {
		t.Parallel()
		m := newMachine(t, afterGap("a", 30*time.Minute), afterGap("b", 30*time.Minute))
		m.routines.beat()
		m.asleep(8 * time.Hour)
		m.awake(t, time.Minute)
		settled := false
		m.llm.RunFunc = func(context.Context, claude.Request) (claude.Result, error) {
			writeRoutines(t, m.Assistant, "", m.now)
			settled = true
			return claude.Result{Text: prompt.NoReport}, nil
		}
		for !settled {
			m.awake(t, time.Minute)
		}
		writeRoutines(t, m.Assistant, "", m.now.Add(-time.Hour))
		m.llm.RunFunc = replies(claude.Result{Text: prompt.NoReport}, nil).RunFunc
		st, err := store.Open(m.cfg.StateDir)
		if err != nil {
			t.Fatal(err)
		}
		m.Assistant.st, m.st = st, st
		m.awake(t, 10*time.Minute)
		if got := prompts(m.llm); len(got) != 2 || !strings.Contains(got[0], "「a」") || !strings.Contains(got[1], "「b」") {
			t.Errorf("prompts=%q", got)
		}
	})

	t.Run("after gap keeps running others", func(t *testing.T) {
		t.Parallel()
		m := newMachine(t, afterGap("復帰", 30*time.Minute), config.Routine{Name: "mail", Every: time.Hour, Prompt: "p"})
		m.routines.beat()
		m.asleep(8 * time.Hour)
		m.awake(t, 10*time.Minute)
		names := make([]string, 0, 2)
		for _, p := range prompts(m.llm) {
			first, _, _ := strings.Cut(p, "\n")
			names = append(names, first)
			if strings.Contains(first, "mail") && strings.Contains(p, "止まっていた") {
				t.Errorf("told the gap to another routine: %q", p)
			}
		}
		if want := []string{"定期のルーティン「mail」です。", "定期のルーティン「復帰」です。"}; !slices.Equal(names, want) {
			t.Errorf("ran %q", names)
		}
	})

	t.Run("changing the routine while it runs does not run it again", func(t *testing.T) {
		t.Parallel()
		m := newMachine(t, afterGap("復帰", 30*time.Minute))
		m.llm.RunFunc = func(context.Context, claude.Request) (claude.Result, error) {
			m.routines.fixed = []config.Routine{afterGap("復帰", time.Hour)}
			return claude.Result{Text: prompt.NoReport}, nil
		}
		m.routines.beat()
		m.asleep(8 * time.Hour)
		m.awake(t, 20*time.Minute)
		if n := len(m.llm.RunCalls()); n != 1 {
			t.Errorf("ran %d times", n)
		}
	})

	t.Run("gap is kept while the routines file cannot be read", func(t *testing.T) {
		t.Parallel()
		m := newMachine(t)
		old := m.now.Add(-time.Hour)
		writeRoutines(t, m.Assistant, "- {name: 復帰, after_gap: 30m, prompt: p}\n- [\n", old)
		m.routines.beat()
		m.asleep(8 * time.Hour)
		m.awake(t, 20*time.Minute)
		writeRoutines(t, m.Assistant, "- {name: 復帰, after_gap: 30m, prompt: p}\n", old)
		m.awake(t, 20*time.Minute)
		if n := len(m.llm.RunCalls()); n != 1 {
			t.Errorf("ran %d times after the file was fixed", n)
		}
	})

	t.Run("clock that jumped and came back is not a gap", func(t *testing.T) {
		t.Parallel()
		m := newMachine(t, afterGap("復帰", 30*time.Minute))
		m.routines.beat()
		m.asleep(240 * time.Hour)
		m.asleep(-240 * time.Hour)
		m.awake(t, time.Hour)
		m.asleep(3 * time.Minute)
		m.awake(t, 20*time.Minute)
		if got := prompts(m.llm); len(got) != 0 {
			t.Errorf("prompts=%q", got)
		}
	})

	t.Run("small clock correction keeps the gap", func(t *testing.T) {
		t.Parallel()
		m := newMachine(t, afterGap("復帰", 30*time.Minute))
		m.routines.beat()
		m.asleep(8 * time.Hour)
		m.asleep(-time.Second)
		m.awake(t, 20*time.Minute)
		if n := len(m.llm.RunCalls()); n != 1 {
			t.Errorf("ran %d times", n)
		}
	})

	t.Run("saves the wall clock", func(t *testing.T) {
		t.Parallel()
		a, st, _ := newAgent(t, &RunnerMock{})
		a.routines.beat()
		st.View(func(s store.State) { wallClock(t, s.AliveAt) })
	})

	t.Run("logs a time it could not save", func(t *testing.T) {
		t.Parallel()
		a, _, _ := newAgent(t, &RunnerMock{})
		log := logOf(a)
		a.routines.beat()
		if log.Len() != 0 {
			t.Errorf("log=%s", log)
		}
		defer blockSaves(t, a)()
		a.routines.beat()
		hasLog(t, log, `level=ERROR msg="save alive time" err=`)
	})
}

func TestAssistant_MarkCaughtUp(t *testing.T) {
	t.Parallel()
	t.Run("first start is not a gap", func(t *testing.T) {
		t.Parallel()
		m := newMachine(t, afterGap("復帰", 5*time.Minute))
		m.awake(t, 10*time.Minute)
		if n := len(m.llm.RunCalls()); n != 0 {
			t.Errorf("ran %d times", n)
		}
	})

	t.Run("long routine is not a gap", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			llm := slowRoutine(time.Hour)
			a, st, _ := newAgent(t, llm)
			a.MarkCaughtUp()
			a.agent.cfg.Timeout = 2 * time.Hour
			a.routines.fixed = []config.Routine{{Name: "monitor", Every: 24 * time.Hour, Prompt: "p"}, afterGap("復帰", 5*time.Minute)}
			stop := running(t.Context(), a)
			time.Sleep(90 * time.Minute)
			stop()
			if n := len(llm.RunCalls()); n != 1 {
				t.Errorf("runs=%d", n)
			}
			st.View(func(s store.State) {
				if len(s.Gaps) != 0 {
					t.Errorf("gaps=%v", s.Gaps)
				}
			})
		})
	})

	t.Run("after gap runs after a restart", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			llm := replies(claude.Result{Text: prompt.NoReport}, nil)
			a, _, chat := newAgent(t, llm)
			a.routines.fixed = []config.Routine{afterGap("復帰", 30*time.Minute)}
			running(t.Context(), a)()
			from := time.Now()
			time.Sleep(8 * time.Hour)
			b, _ := restart(t, a, chat)
			b.process.keepCheckouts = func(context.Context, string) ([]string, error) { return nil, nil }
			b.MarkCaughtUp()
			stop := running(t.Context(), b)
			until := time.Now()
			time.Sleep(time.Hour)
			stop()
			if got := prompts(llm); len(got) != 1 || !strings.Contains(got[0], stretch(from, until)) {
				t.Errorf("prompts=%q", got)
			}
		})
	})

	t.Run("swap is not a gap and keeps an earlier one", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			llm := replies(claude.Result{Text: prompt.NoReport}, nil)
			a, _, chat := newAgent(t, llm)
			a.routines.fixed = []config.Routine{afterGap("復帰", 30*time.Minute)}
			running(t.Context(), a)()
			from := time.Now()
			time.Sleep(8 * time.Hour)
			next := func() (*Assistant, *store.Store) {
				b, st := restart(t, a, chat)
				b.process.keepCheckouts = func(context.Context, string) ([]string, error) { return nil, nil }
				b.MarkCaughtUp()
				return b, st
			}
			old, _ := next()
			until := time.Now()
			left := make(chan struct{})
			ctx, stop := context.WithCancel(t.Context())
			wait := running(ctx, old)
			time.Sleep(settleAfter - aliveEvery)
			old.LeaveWhenIdle(func() { close(left); stop() })
			<-left
			wait()
			time.Sleep(10 * time.Second)
			b, st := next()
			end := running(t.Context(), b)
			time.Sleep(time.Hour)
			end()
			if got := prompts(llm); len(got) != 1 || strings.Count(got[0], stretch(from, until)) != 1 || strings.Count(got[0], " から ") != 1 {
				t.Errorf("prompts=%q", got)
			}
			st.View(func(s store.State) {
				if len(s.Gaps) != 0 || len(s.OwedGaps) != 0 {
					t.Errorf("gaps=%v owed=%v", s.Gaps, s.OwedGaps)
				}
			})
		})
	})
}

func Test_routines_keepAlive(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		a, st, _ := newAgent(t, slowRoutine(time.Hour+30*time.Second))
		a.agent.cfg.Timeout = 2 * time.Hour
		a.routines.fixed = []config.Routine{{Name: "monitor", Every: 24 * time.Hour, Prompt: "p"}}
		stop := running(t.Context(), a)
		time.Sleep(routineCheckEvery + time.Second)
		stop()
		st.View(func(s store.State) {
			if !s.AliveAt.Equal(time.Now()) || len(s.Gaps) != 0 {
				t.Errorf("alive=%v now=%v gaps=%v", s.AliveAt, time.Now(), s.Gaps)
			}
		})
	})
}

func TestAssistant_MarkBehind(t *testing.T) {
	t.Parallel()
	m := newMachine(t, afterGap("復帰", 30*time.Minute))
	m.routines.beat()
	m.asleep(8 * time.Hour)
	m.MarkBehind()
	m.awake(t, 20*time.Minute)
	if n := len(m.llm.RunCalls()); n != 0 {
		t.Errorf("ran %d times while disconnected", n)
	}
	m.MarkCaughtUp()
	m.awake(t, 20*time.Minute)
	if n := len(m.llm.RunCalls()); n != 1 {
		t.Errorf("ran %d times", n)
	}
}

func Test_routines_shareGaps(t *testing.T) {
	t.Parallel()
	a, st, _ := newAgent(t, &RunnerMock{})
	log := logOf(a)
	a.MarkCaughtUp()
	stopped := func(s *store.State) {
		until := time.Now().Add(-settleAfter)
		s.AliveAt, s.Gaps = time.Now(), []store.Gap{{From: until.Add(-time.Hour), Until: until}}
	}
	update(t, st, stopped)
	a.routines.shareGaps(nil)
	if gaps := savedState(t, a).Gaps; len(gaps) != 0 || log.Len() != 0 {
		t.Errorf("gaps=%v log=%s", gaps, log)
	}
	update(t, st, stopped)
	defer blockSaves(t, a)()
	a.routines.shareGaps(nil)
	hasLog(t, log, `level=ERROR msg="share gaps" err=`)
}
