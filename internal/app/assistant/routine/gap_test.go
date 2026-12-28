package routine

import (
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/gopherconjp/assie/internal/app/config"
	"github.com/gopherconjp/assie/internal/app/store"
)

func afterGap(name string, d time.Duration) config.Routine {
	return config.Routine{Name: name, AfterGap: d, Prompt: "続きを確かめる"}
}

func sameGaps(got []store.Gap, want ...store.Gap) bool {
	return slices.EqualFunc(got, want, func(a, b store.Gap) bool { return a.From.Equal(b.From) && a.Until.Equal(b.Until) })
}

func (m *machine) awake(t *testing.T, d time.Duration) {
	t.Helper()
	for end := m.now.Add(d); m.now.Before(end); {
		m.now = m.now.Add(aliveEvery)
		m.beat()
		m.runDue(t.Context(), t.Context())
	}
}

func (m *machine) asleep(d time.Duration) {
	m.now = m.now.Add(d)
	m.beat()
}

func (m *machine) gaps() []store.Gap {
	var gaps []store.Gap
	m.Store.View(func(s store.State) { gaps = s.Gaps })
	return gaps
}

func TestRoutines_beat(t *testing.T) {
	t.Parallel()
	t.Run("first start is not a gap", func(t *testing.T) {
		t.Parallel()
		m := newMachine(t, afterGap("復帰", 5*time.Minute))
		m.awake(t, 10*time.Minute)
		if n := len(m.ran); n != 0 {
			t.Errorf("ran %d times", n)
		}
	})

	t.Run("after gap runs once per gap", func(t *testing.T) {
		t.Parallel()
		m := newMachine(t, afterGap("復帰", 30*time.Minute))
		m.awake(t, 10*time.Minute)
		if n := len(m.ran); n != 0 {
			t.Fatalf("ran %d times without a gap", n)
		}
		from := m.now
		m.asleep(8 * time.Hour)
		until := m.now
		m.runDue(t.Context(), t.Context())
		m.awake(t, settleAfter-aliveEvery)
		if n := len(m.ran); n != 0 {
			t.Fatalf("ran %d times before the machine settled", n)
		}
		m.awake(t, time.Hour)
		if len(m.ran) != 1 || m.ran[0].Prompt != "続きを確かめる" || !sameGaps(m.ran[0].gaps, store.Gap{From: from, Until: until}) {
			t.Fatalf("ran=%+v", m.ran)
		}
		m.asleep(8 * time.Hour)
		m.awake(t, time.Hour)
		if n := len(m.ran); n != 2 {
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
			m.beat()
			m.asleep(c.gap)
			m.awake(t, 10*time.Minute)
			if n := len(m.ran); n != c.runs {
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
		m.beat()
		m.asleep(2 * time.Minute)
		if got := m.gaps(); len(got) != 0 {
			t.Errorf("gaps=%v", got)
		}
		m.asleep(2*time.Minute + 1)
		if got := m.gaps(); len(got) != 1 {
			t.Errorf("gaps=%v", got)
		}
	})

	t.Run("clock moved back is not a gap", func(t *testing.T) {
		t.Parallel()
		m := newMachine(t, afterGap("復帰", 5*time.Minute))
		m.beat()
		m.asleep(-time.Hour)
		m.awake(t, 10*time.Minute)
		if n := len(m.ran); n != 0 || len(m.gaps()) != 0 {
			t.Errorf("runs=%d gaps=%v", n, m.gaps())
		}
	})

	t.Run("brief wakes are one gap", func(t *testing.T) {
		t.Parallel()
		m := newMachine(t, afterGap("復帰", time.Hour))
		m.beat()
		from := m.now
		for range 6 {
			m.asleep(15 * time.Minute)
			m.awake(t, settleAfter-aliveEvery)
		}
		m.asleep(15 * time.Minute)
		until := m.now
		if n := len(m.ran); n != 0 {
			t.Fatalf("ran %d times between brief wakes", n)
		}
		m.awake(t, time.Hour)
		if len(m.ran) != 1 || !sameGaps(m.ran[0].gaps, store.Gap{From: from, Until: until}) {
			t.Errorf("ran=%+v", m.ran)
		}
	})

	t.Run("gaps with time awake between are told", func(t *testing.T) {
		t.Parallel()
		m := newMachine(t, afterGap("短い", 5*time.Minute), afterGap("長い", time.Hour))
		update(t, m.Store, func(s *store.State) { s.Inbox = []store.Event{{ID: "1", Timestamp: m.now}} })
		m.beat()
		var want []store.Gap
		for _, d := range []time.Duration{50 * time.Minute, 2 * time.Hour} {
			from := m.now
			m.asleep(d)
			want = append(want, store.Gap{From: from, Until: m.now})
			m.awake(t, 20*time.Minute)
		}
		if n := len(m.ran); n != 0 {
			t.Fatalf("ran %d times before the unread was digested", n)
		}
		update(t, m.Store, func(s *store.State) { s.Inbox = nil })
		m.awake(t, 10*time.Minute)
		if len(m.ran) != 2 || !sameGaps(m.ran[0].gaps, want...) || !sameGaps(m.ran[1].gaps, want[1]) {
			t.Errorf("both gaps are longer than 5m, and only the second is longer than 1h: %+v", m.ran)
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
			{"posted later and waiting for a retry", func(until time.Time) store.Event {
				return store.Event{Timestamp: until.Add(1), Attempts: 1, RetryAt: until.Add(time.Hour)}
			}, 1},
		} {
			m := newMachine(t, afterGap("復帰", 30*time.Minute))
			m.beat()
			m.asleep(time.Hour)
			ev := c.ev(m.now)
			update(t, m.Store, func(s *store.State) { s.Inbox = []store.Event{ev} })
			m.awake(t, 10*time.Minute)
			if n := len(m.ran); n != c.runs {
				t.Errorf("%s: ran %d times, want %d", c.name, n, c.runs)
			}
		}
	})

	t.Run("routine added later does not run for an old gap", func(t *testing.T) {
		t.Parallel()
		m := newMachine(t)
		m.beat()
		m.asleep(8 * time.Hour)
		m.awake(t, 10*time.Minute)
		m.Fixed = []config.Routine{afterGap("復帰", 30*time.Minute)}
		m.awake(t, 10*time.Minute)
		if n := len(m.ran); n != 0 {
			t.Errorf("ran %d times", n)
		}
	})

	t.Run("gap survives a restart before it runs", func(t *testing.T) {
		t.Parallel()
		m := newMachine(t, afterGap("a", 30*time.Minute), afterGap("b", 30*time.Minute))
		m.beat()
		m.asleep(8 * time.Hour)
		m.awake(t, time.Minute)
		settled := false
		m.during = func(string) {
			m.write(t, "", m.now)
			settled = true
		}
		for !settled {
			m.awake(t, time.Minute)
		}
		m.write(t, "", m.now.Add(-time.Hour))
		m.during = nil
		m.Store = m.restart(t).Store
		m.awake(t, 10*time.Minute)
		if got := m.names(); !slices.Equal(got, []string{"a", "b"}) {
			t.Errorf("ran %q", got)
		}
	})

	t.Run("after gap keeps running others", func(t *testing.T) {
		t.Parallel()
		m := newMachine(t, config.Routine{Name: "mail", Every: time.Hour, Prompt: "p"}, afterGap("復帰", 30*time.Minute))
		m.beat()
		m.asleep(8 * time.Hour)
		m.awake(t, 10*time.Minute)
		if got := m.names(); !slices.Equal(got, []string{"mail", "復帰"}) || len(m.ran[0].gaps) != 0 || len(m.ran[1].gaps) != 1 {
			t.Errorf("ran=%+v", m.ran)
		}
	})

	t.Run("changing the routine while it runs does not run it again", func(t *testing.T) {
		t.Parallel()
		m := newMachine(t, afterGap("復帰", 30*time.Minute))
		m.during = func(string) {
			m.Fixed = []config.Routine{afterGap("復帰", time.Hour)}
		}
		m.beat()
		m.asleep(8 * time.Hour)
		m.awake(t, 20*time.Minute)
		if n := len(m.ran); n != 1 {
			t.Errorf("ran %d times", n)
		}
	})

	t.Run("gap is kept while the routines file cannot be read", func(t *testing.T) {
		t.Parallel()
		m := newMachine(t)
		old := m.now.Add(-time.Hour)
		m.write(t, "- {name: 復帰, after_gap: 30m, prompt: p}\n- [\n", old)
		m.beat()
		m.asleep(8 * time.Hour)
		m.awake(t, 20*time.Minute)
		m.write(t, "- {name: 復帰, after_gap: 30m, prompt: p}\n", old)
		m.awake(t, 20*time.Minute)
		if n := len(m.ran); n != 1 {
			t.Errorf("ran %d times after the file was fixed", n)
		}
	})

	t.Run("clock that jumped and came back is not a gap", func(t *testing.T) {
		t.Parallel()
		m := newMachine(t, afterGap("復帰", 30*time.Minute))
		m.beat()
		m.asleep(240 * time.Hour)
		m.asleep(-240 * time.Hour)
		m.awake(t, time.Hour)
		m.asleep(3 * time.Minute)
		m.awake(t, 20*time.Minute)
		if len(m.ran) != 0 {
			t.Errorf("ran=%+v", m.ran)
		}
	})

	t.Run("small clock correction keeps the gap", func(t *testing.T) {
		t.Parallel()
		m := newMachine(t, afterGap("復帰", 30*time.Minute))
		m.beat()
		m.asleep(8 * time.Hour)
		m.asleep(-time.Second)
		m.awake(t, 20*time.Minute)
		if n := len(m.ran); n != 1 {
			t.Errorf("ran %d times", n)
		}
	})

	t.Run("joins gaps less than five minutes apart", func(t *testing.T) {
		t.Parallel()
		at := time.Date(2026, 12, 23, 20, 0, 0, 0, time.UTC)
		old := store.Gap{From: at.Add(-time.Hour), Until: at}
		for _, c := range []struct {
			alive, now time.Duration
			want       []store.Gap
		}{
			{5*time.Minute - 1, time.Hour, []store.Gap{{From: old.From, Until: at.Add(time.Hour)}}},
			{5 * time.Minute, time.Hour, []store.Gap{old, {From: at.Add(5 * time.Minute), Until: at.Add(time.Hour)}}},
			{time.Minute, -30 * time.Minute, []store.Gap{{From: old.From, Until: at.Add(-30 * time.Minute)}}},
			{time.Minute, -2 * time.Hour, nil},
		} {
			m := newMachine(t)
			update(t, m.Store, func(s *store.State) { s.AliveAt, s.Gaps = at.Add(c.alive), []store.Gap{old} })
			m.now = at.Add(c.now)
			m.beat()
			if s := savedState(t, m); !s.AliveAt.Equal(m.now) || !sameGaps(s.Gaps, c.want...) {
				t.Errorf("alive=%v now=%v gaps=%v", c.alive, c.now, s.Gaps)
			}
		}
	})

	t.Run("logs a time it could not save", func(t *testing.T) {
		t.Parallel()
		m := newMachine(t)
		log := logOf(m)
		m.beat()
		if log.Len() != 0 {
			t.Errorf("log=%s", log)
		}
		defer blockSaves(t, m)()
		m.beat()
		hasLog(t, log, `level=ERROR msg="save alive time" err=`)
	})
}

func TestRoutines_settled(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	for awake, want := range map[time.Duration]bool{5*time.Minute - 1: false, 5 * time.Minute: true} {
		if got := m.settled(&store.State{AliveAt: m.now.Add(awake), Gaps: []store.Gap{{From: m.now.Add(-time.Hour), Until: m.now}}}); got != want {
			t.Errorf("awake=%v got=%v", awake, got)
		}
	}
}

func TestRoutines_KeepAlive(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		m := newMachine(t)
		m.Now = time.Now
		alive := func() (at time.Time) { m.Store.View(func(s store.State) { at = s.AliveAt }); return at }
		began := time.Now()
		stop := m.KeepAlive(t.Context())
		if !alive().Equal(began) {
			t.Errorf("alive=%v", alive())
		}
		time.Sleep(time.Hour + time.Second)
		synctest.Wait()
		if got := alive().Sub(began); got != time.Hour {
			t.Errorf("last beat after %v", got)
		}
		time.Sleep(time.Second)
		stop()
		if !alive().Equal(time.Now()) || len(m.gaps()) != 0 {
			t.Errorf("alive=%v gaps=%v", alive(), m.gaps())
		}
		time.Sleep(time.Hour)
		if got := time.Since(alive()); got != time.Hour {
			t.Errorf("beat after it stopped: %v", got)
		}
	})
}

func TestRoutines_MarkBehind(t *testing.T) {
	t.Parallel()
	m := newMachine(t, afterGap("復帰", 30*time.Minute))
	m.beat()
	m.asleep(8 * time.Hour)
	m.MarkBehind()
	m.awake(t, 20*time.Minute)
	if n := len(m.ran); n != 0 {
		t.Errorf("ran %d times while disconnected", n)
	}
	m.MarkCaughtUp()
	m.awake(t, 20*time.Minute)
	if n := len(m.ran); n != 1 {
		t.Errorf("ran %d times", n)
	}
}

func TestRoutines_shareGaps(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	log := logOf(m)
	if m.saves(t, func() { m.shareGaps(nil) }) {
		t.Error("there was no gap to share")
	}
	stopped := func(s *store.State) {
		until := time.Now().Add(-settleAfter)
		s.AliveAt, s.Gaps = time.Now(), []store.Gap{{From: until.Add(-time.Hour), Until: until}}
	}
	update(t, m.Store, stopped)
	m.shareGaps(nil)
	if gaps := savedState(t, m).Gaps; len(gaps) != 0 || log.Len() != 0 {
		t.Errorf("gaps=%v log=%s", gaps, log)
	}
	update(t, m.Store, stopped)
	defer blockSaves(t, m)()
	m.shareGaps(nil)
	hasLog(t, log, `level=ERROR msg="share gaps" err=`)
}
