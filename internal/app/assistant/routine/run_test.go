package routine

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/gopherconjp/assie/internal/app/assistant/talk"
	"github.com/gopherconjp/assie/internal/app/config"
	"github.com/gopherconjp/assie/internal/app/store"
)

func (m *machine) takes(d map[string]time.Duration) {
	m.during = func(name string) { m.now = m.now.Add(d[name]) }
}

func (m *machine) starts() []string {
	out := make([]string, len(m.ran))
	for i, r := range m.ran {
		out[i] = r.Name + " " + r.at.Format("15:04")
	}
	return out
}

func (m *machine) watch(t *testing.T) (stop func()) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	var wg sync.WaitGroup
	wg.Go(func() { m.Watch(ctx, context.WithoutCancel(ctx)) })
	return func() { cancel(); wg.Wait() }
}

func TestRoutines_Watch(t *testing.T) {
	t.Parallel()
	t.Run("routines run one at a time until stopped", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			m := newMachine(t, config.Routine{Name: "a", Every: time.Hour, Prompt: "p"}, config.Routine{Name: "b", Every: time.Hour, Prompt: "p"}, config.Routine{Name: "c", Every: time.Hour, Prompt: "p"})
			var runs atomic.Int32
			m.Now, m.during = time.Now, func(string) { runs.Add(1); time.Sleep(10 * time.Minute) }
			stop := m.watch(t)
			for _, c := range []struct {
				after time.Duration
				want  int32
			}{{checkEvery - time.Second, 0}, {2 * time.Second, 1}, {9 * time.Minute, 1}, {2 * time.Minute, 2}} {
				time.Sleep(c.after)
				synctest.Wait()
				if n := runs.Load(); n != c.want {
					t.Errorf("runs=%d want %d", n, c.want)
				}
			}
			stop()
			if got := m.names(); !slices.Equal(got, []string{"a", "b"}) {
				t.Errorf("the running routine must finish, and the next must wait: %q", got)
			}
		})
	})

	t.Run("routines wait until the file settles", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			m := newMachine(t)
			var runs atomic.Int32
			m.Now, m.during = time.Now, func(string) { runs.Add(1) }
			m.write(t, "- {name: a, every: 1h, prompt: p}\n", time.Now().Add(checkEvery/2))
			stop := m.watch(t)
			defer stop()
			for want := range int32(2) {
				time.Sleep(checkEvery + time.Second)
				synctest.Wait()
				if n := runs.Load(); n != want {
					t.Errorf("runs=%d want %d", n, want)
				}
			}
		})
	})
}

func TestRoutines_runDue(t *testing.T) {
	t.Parallel()
	t.Run("last is when each routine started", func(t *testing.T) {
		t.Parallel()
		m := newMachine(t,
			config.Routine{Name: "a", Every: 4 * time.Hour, Prompt: "p"},
			config.Routine{Name: "b", Every: 4 * time.Hour, Prompt: "p"})
		start := m.now
		m.takes(map[string]time.Duration{"a": 20 * time.Minute, "b": 20 * time.Minute})
		m.runDue(t.Context(), t.Context())
		m.Store.View(func(s store.State) {
			a, b := s.RoutineLast["every=4h0m0s a"], s.RoutineLast["every=4h0m0s b"]
			if !a.Equal(start) || !b.Equal(start.Add(20*time.Minute)) {
				t.Errorf("a=%v b=%v", a, b)
			}
		})
	})

	for _, c := range []struct {
		name     string
		now      time.Time
		routines []config.Routine
		takes    map[string]time.Duration
		want     []string
	}{
		{"routine that comes due meanwhile runs in the same round", time.Date(2026, 12, 24, 8, 59, 0, 0, time.Local), []config.Routine{{Name: "朝", At: "09:00", Prompt: "p"}, {Name: "a", Every: 4 * time.Hour, Prompt: "p"}, {Name: "b", Every: 4 * time.Hour, Prompt: "p"}}, map[string]time.Duration{"朝": time.Minute, "a": 40 * time.Minute, "b": 40 * time.Minute}, []string{"a 08:59", "朝 09:39", "b 09:40"}},
		{"routine longer than its interval does not hold back the others", time.Date(2026, 12, 23, 23, 0, 0, 0, time.Local), []config.Routine{{Name: "a", Every: 5 * time.Minute, Prompt: "p"}, {Name: "b", Every: 5 * time.Minute, Prompt: "p"}}, map[string]time.Duration{"a": 10 * time.Minute, "b": 10 * time.Minute}, []string{"a 23:00", "b 23:10"}},
		{"routine due at the start runs however long it waits", time.Date(2026, 12, 24, 9, 50, 0, 0, time.Local), []config.Routine{{Name: "a", Every: 4 * time.Hour, Prompt: "p"}, {Name: "朝", At: "09:00", Prompt: "p"}}, map[string]time.Duration{"a": 15 * time.Minute, "朝": time.Minute}, []string{"a 09:50", "朝 10:05"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			m := newMachine(t, c.routines...)
			m.now = c.now
			m.takes(c.takes)
			m.runDue(t.Context(), t.Context())
			if got := m.starts(); !slices.Equal(got, c.want) {
				t.Errorf("started=%q want %q", got, c.want)
			}
		})
	}

	t.Run("no routine starts after the stop signal", func(t *testing.T) {
		t.Parallel()
		m := newMachine(t,
			config.Routine{Name: "a", Every: 4 * time.Hour, Prompt: "p"},
			config.Routine{Name: "b", Every: 4 * time.Hour, Prompt: "p"})
		untilStop, stop := context.WithCancel(t.Context())
		m.during = func(name string) {
			if got := m.Workload.View().Running; len(got) != 1 || got[0].Lane.Routine != name {
				t.Errorf("running=%+v", got)
			}
			stop()
		}
		m.runDue(untilStop, t.Context())
		if len(m.Workload.View().Running) != 0 {
			t.Error("a finished routine must give back its room")
		}
		m.runDue(untilStop, t.Context())
		if n := len(m.ran); n != 1 {
			t.Errorf("ran %d times", n)
		}
		m.runDue(t.Context(), t.Context())
		if got := m.names(); !slices.Equal(got, []string{"a", "b"}) {
			t.Errorf("the rest must run after a restart: %q", got)
		}
	})

	t.Run("routine runs once when state cannot be saved", func(t *testing.T) {
		t.Parallel()
		m := newMachine(t)
		m.Fixed = []config.Routine{{Name: "mail", Every: time.Hour, Prompt: "メールを見る"}}
		blockSaves(t, m)
		m.runDue(t.Context(), t.Context())
		m.runDue(t.Context(), t.Context())
		if n := len(m.ran); n != 1 {
			t.Errorf("routine ran %d times", n)
		}
	})

	t.Run("routine that ran is recorded", func(t *testing.T) {
		t.Parallel()
		m := newMachine(t)
		m.Fixed = []config.Routine{{Name: "mail", Every: time.Hour, Prompt: "メールを見る"}}
		m.runDue(context.Background(), context.Background())
		m.runDue(context.Background(), context.Background())
		if len(m.ran) != 1 {
			t.Errorf("routine ran %d times", len(m.ran))
		}
		m.Store.View(func(s store.State) {
			if s.RoutineLast["every=1h0m0s mail"].IsZero() {
				t.Error("last run not recorded")
			}
		})
	})

	t.Run("routines file is read each time", func(t *testing.T) {
		t.Parallel()
		m := newMachine(t)
		m.Fixed = []config.Routine{{Name: "mail", Every: time.Hour, Prompt: "メールを見る"}}
		m.runDue(context.Background(), context.Background())
		yaml := "- name: 朝の確認\n  every: 1h\n  prompt: 予定を見る\n- name: mail\n  every: 1h\n  prompt: 重複\n- name: 壊れた\n  every: 1m\n  prompt: x\n"
		m.write(t, yaml, m.now.Add(-time.Hour))
		m.runDue(context.Background(), context.Background())
		prompts := m.prompts()
		if len(prompts) != 2 || !strings.Contains(prompts[1], "予定を見る") {
			t.Errorf("prompts=%q", prompts)
		}
	})

	t.Run("routines continue past skipped", func(t *testing.T) {
		t.Parallel()
		m := newMachine(t)
		m.Fixed = []config.Routine{{Name: "mail", Every: time.Hour, Prompt: "p"}}
		m.runDue(t.Context(), t.Context())
		yaml := "- {name: broken, every: 1m, prompt: x}\n- {name: mail, every: 1h, prompt: dup}\n- {name: a, every: 1h, prompt: first}\n- {name: z, every: 1h, prompt: last}\n"
		m.write(t, yaml, m.now.Add(-time.Hour))
		if _, skipped := m.load(); len(skipped) != 2 {
			t.Errorf("skipped=%v", skipped)
		}
		m.runDue(t.Context(), t.Context())
		if n := len(m.ran); n != 3 {
			t.Errorf("runs=%d", n)
		}
	})

	t.Run("broken routine in config does not stop the others", func(t *testing.T) {
		t.Parallel()
		m := newMachine(t)
		m.Fixed = []config.Routine{{Name: "too often", Every: time.Minute, Prompt: "p1"}, {Name: "Sunday as 7", At: "09:00", Days: []int{7}, Prompt: "p2"}, {Name: "mail", Every: time.Hour, Prompt: "p3"}}
		m.runDue(t.Context(), t.Context())
		if got := m.prompts(); len(got) != 1 || !strings.Contains(got[0], "p3") {
			t.Errorf("ran %q", got)
		}
		got := sent(m.chat)
		if len(got) != 1 || !strings.HasPrefix(got[0], "書き方に誤りがあって動かしていないルーティンがあります。") {
			t.Fatalf("sent=%q", got)
		}
		for _, want := range []string{`config.yaml: routine "too often": every must be at least 5m`, `config.yaml: routine "Sunday as 7": days must be`} {
			if !strings.Contains(got[0], "\n- "+want) {
				t.Errorf("notice %q missing %q", got[0], want)
			}
		}
	})

	t.Run("mistyped routine value does not stop the others", func(t *testing.T) {
		t.Parallel()
		m := newMachine(t)
		yaml := "- {name: often, every: 30min, prompt: p1}\n- {name: mail, every: 1h, prompt: p2}\n"
		m.write(t, yaml, m.now.Add(-time.Hour))
		m.runDue(t.Context(), t.Context())
		m.write(t, "\n"+yaml, m.now.Add(-time.Hour))
		m.runDue(t.Context(), t.Context())
		if got := m.prompts(); len(got) != 1 || !strings.Contains(got[0], "p2") {
			t.Errorf("ran %q", got)
		}
		if got := sent(m.chat); len(got) != 1 || !strings.Contains(got[0], "\n- routines.yaml: routine \"often\": cannot unmarshal !!str `30min`") {
			t.Errorf("sent=%q", got)
		}
	})

	t.Run("removed routine does not run from the old list", func(t *testing.T) {
		t.Parallel()
		m := newMachine(t)
		write := func(body string) { m.write(t, body, m.now.Add(-time.Hour)) }
		const first = "- {name: a, every: 1h, prompt: 一}\n"
		write(first + "- {name: b, every: 1h, prompt: 二}\n- {name: c, every: 1h, prompt: 三}\n")
		m.during = func(string) {
			write(first + "- {name: c, every: 1h, prompt: 直した}\n")
		}
		m.runDue(t.Context(), t.Context())
		if got := m.prompts(); len(got) != 2 || !strings.Contains(got[0], "一") || !strings.Contains(got[1], "直した") {
			t.Errorf("prompts=%q", got)
		}
	})

	t.Run("logs a start it could not save", func(t *testing.T) {
		t.Parallel()
		m := newMachine(t)
		log := logOf(m)
		m.Fixed = []config.Routine{{Name: "mail", Every: time.Hour, Prompt: "p"}}
		m.runDue(t.Context(), t.Context())
		if strings.Contains(log.String(), "level=ERROR") {
			t.Errorf("log=%s", log)
		}
		update(t, m.Store, func(s *store.State) { clear(s.RoutineLast) })
		defer blockSaves(t, m)()
		m.runDue(t.Context(), t.Context())
		hasLog(t, log, `level=ERROR msg=routine name=mail err=`)
		if n := len(m.ran); n != 2 {
			t.Errorf("ran %d times", n)
		}
	})
}

func TestRoutines_changing(t *testing.T) {
	t.Parallel()
	t.Run("boundaries", func(t *testing.T) {
		t.Parallel()
		m := newMachine(t)
		if m.changing() {
			t.Error("no file must not hold routines back")
		}
		edited := time.Date(2026, 12, 23, 20, 0, 0, 0, time.UTC)
		m.write(t, "", edited)
		for age, want := range map[time.Duration]bool{-time.Second: false, 0: true, editSettle - time.Second: true, editSettle: false} {
			m.now = edited.Add(age)
			if got := m.changing(); got != want {
				t.Errorf("age=%v got=%v", age, got)
			}
		}
	})

	t.Run("later routines wait when the file changes meanwhile", func(t *testing.T) {
		t.Parallel()
		m := newMachine(t)
		const both = "- {name: a, every: 1h, prompt: 一}\n- {name: b, every: 1h, prompt: 二}\n"
		m.write(t, both, m.now.Add(-time.Hour))
		m.during = func(string) {
			m.write(t, both, m.now)
		}
		m.runDue(t.Context(), t.Context())
		if got := m.prompts(); len(got) != 1 {
			t.Errorf("ran while the file was being edited: %q", got)
		}
		m.runDue(t.Context(), t.Context())
		if got := m.prompts(); len(got) != 2 || !strings.Contains(got[1], "二") {
			t.Errorf("the rest must run later: %q", got)
		}
	})
}

func TestRoutines_reportSkipped(t *testing.T) {
	t.Parallel()
	t.Run("skipped routines are told once", func(t *testing.T) {
		t.Parallel()
		m := newMachine(t)
		m.Fixed = []config.Routine{{Name: "a", Every: time.Minute, Prompt: "p"}}
		var failing error
		m.chat.SendFunc = func(context.Context, talk.Place, string, string) error { return failing }
		failing = errors.New("discord is down")
		m.runDue(t.Context(), t.Context())
		failing = nil
		if len(sent(m.chat)) != 1 {
			t.Fatalf("sent=%q", sent(m.chat))
		}
		m.runDue(t.Context(), t.Context())
		m.runDue(t.Context(), t.Context())
		if got := sent(m.chat); len(got) != 2 {
			t.Fatalf("a failed notice is sent again, a delivered one is not: %q", got)
		}
		b := m.restart(t)
		b.runDue(t.Context(), t.Context())
		if got := sent(m.chat); len(got) != 2 {
			t.Errorf("told again after a restart: %q", got)
		}
		m.write(t, "- name: a: b\n", m.now.Add(-time.Hour))
		b.runDue(t.Context(), t.Context())
		b.runDue(t.Context(), t.Context())
		got := sent(m.chat)
		if len(got) != 3 || !strings.Contains(got[2], "routines.yaml") || strings.Contains(got[2], "at least 5m") {
			t.Fatalf("only the new reason is told: %q", got)
		}
		m.write(t, "[]\n", m.now.Add(-time.Hour))
		b.runDue(t.Context(), t.Context())
		m.write(t, "- name: a: b\n", m.now.Add(-time.Hour))
		b.runDue(t.Context(), t.Context())
		if got := sent(m.chat); len(got) != 4 {
			t.Errorf("a mistake that came back is told again: %q", got)
		}
	})

	t.Run("second routine with the same reason is told", func(t *testing.T) {
		t.Parallel()
		m := newMachine(t)
		broken := "- {name: 確認, at: \"12:30\", days: [7], prompt: 昼}\n"
		m.write(t, broken, m.now.Add(-time.Hour))
		m.runDue(t.Context(), t.Context())
		m.write(t, broken+"- {name: 確認, at: \"21:00\", days: [7], prompt: 夜}\n", m.now.Add(-time.Hour))
		m.runDue(t.Context(), t.Context())
		m.runDue(t.Context(), t.Context())
		got := sent(m.chat)
		if len(got) != 2 || strings.Count(got[1], "\n- ") != 1 || !strings.Contains(got[1], "got 7") {
			t.Errorf("the second routine is told once, without the first: %q", got)
		}
	})

	t.Run("tells and saves only what is new", func(t *testing.T) {
		t.Parallel()
		m := newMachine(t)
		a, b, c := errors.New("typo a"), errors.New("typo b"), errors.New("typo c")
		m.reportSkipped(t.Context(), []error{a, b})
		if m.saves(t, func() { m.reportSkipped(t.Context(), []error{a, b}) }) {
			t.Error("nothing changed")
		}
		m.reportSkipped(t.Context(), []error{a, b, c})
		m.reportSkipped(t.Context(), []error{c})
		if got := sent(m.chat); len(got) != 2 || !strings.HasSuffix(got[0], "\n- typo a\n- typo b") || !strings.HasSuffix(got[1], "\n- typo c") || strings.Contains(got[1], "typo b") {
			t.Errorf("sent=%q", got)
		}
	})

	t.Run("logs what it could not tell or save", func(t *testing.T) {
		t.Parallel()
		m := newMachine(t)
		log := logOf(m)
		m.reportSkipped(t.Context(), []error{errors.New("typo")})
		if got := m.chat.SendCalls(); len(got) != 1 || got[0].ReplyTo != "" {
			t.Errorf("sent=%+v", got)
		}
		if saved := savedState(t, m).RoutineSkip; !slices.Equal(saved, []string{"typo"}) {
			t.Errorf("saved=%q", saved)
		}
		hasLog(t, log, `level=WARN msg="skipped routine" reason=typo`)
		if strings.Contains(log.String(), "level=ERROR") {
			t.Errorf("log=%s", log)
		}
		defer blockSaves(t, m)()
		m.reportSkipped(t.Context(), nil)
		m.chat.SendFunc = func(context.Context, talk.Place, string, string) error { return errors.New("closed") }
		m.reportSkipped(t.Context(), []error{errors.New("typo")})
		hasLog(t, log, `level=ERROR msg="save skipped routines" err=`, `level=ERROR msg="send skipped routines" err=closed`)
	})
}
