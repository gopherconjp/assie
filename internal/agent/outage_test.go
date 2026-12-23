package agent

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/gopherconjp/discord-agent/internal/claude"
	"github.com/gopherconjp/discord-agent/internal/store"
)

func outageOf(st *store.Store) *store.Outage {
	var o *store.Outage
	st.View(func(s store.State) {
		if s.Outage != nil {
			o = new(*s.Outage)
		}
	})
	return o
}

func downUntil(t *testing.T, up time.Time, err error) *RunnerMock {
	return &RunnerMock{RunFunc: func(context.Context, claude.Request) (claude.Result, error) {
		if time.Now().Before(up) {
			return claude.Result{}, err
		}
		return structured(t, readerOutput{}), nil
	}}
}

func TestLongOutageIsNoticedOnceAndRecoveryOnce(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		llm := downUntil(t, start.Add(3*time.Hour), errors.New("claude: exit status 1: Invalid API key · Please run /login"))
		a, st, chat := newAgent(t, llm)
		enqueue(t, a, event("1", "x"))
		stop := running(t.Context(), a)
		defer stop()
		time.Sleep(outageNotifyAfter + a.cfg.Reflect.Quiet - 10*time.Second)
		synctest.Wait()
		if got := sent(chat); len(got) != 0 {
			t.Fatalf("noticed early: %q", got)
		}
		time.Sleep(a.cfg.Reflect.MaxWait)
		synctest.Wait()
		got := sent(chat)
		if len(got) != 1 {
			t.Fatalf("sent=%q", got)
		}
		since := localTime(start.Add(a.cfg.Reflect.Quiet + time.Second))
		for _, want := range []string{since + " から止まっています", "発言は捨てておらず", "自動で再開", "エラー: reader: claude: exit status 1: Invalid API key", "直し方: ", "`/login`"} {
			if !strings.Contains(got[0], want) {
				t.Errorf("notice lacks %q: %s", want, got[0])
			}
		}
		if to := sentTo(chat); to[0] != "/" {
			t.Errorf("sent to %q", to)
		}
		time.Sleep(2 * time.Hour)
		synctest.Wait()
		if got := sent(chat); len(got) != 1 {
			t.Fatalf("noticed again: %q", got[1:])
		}
		if got := inbox(st); len(got) != 1 || got[0].Attempts != 0 {
			t.Errorf("inbox=%+v", got)
		}
		time.Sleep(time.Hour)
		synctest.Wait()
		got = sent(chat)
		if len(got) != 2 || !strings.Contains(got[1], "再開しました") || !strings.Contains(got[1], since+" から止まっていました") {
			t.Fatalf("sent=%q", got)
		}
		if o := outageOf(st); o != nil || len(inbox(st)) != 0 {
			t.Errorf("outage=%+v inbox=%v", o, inbox(st))
		}
		enqueue(t, a, event("2", "y"))
		time.Sleep(time.Hour)
		synctest.Wait()
		if got := sent(chat); len(got) != 2 {
			t.Errorf("recovery noticed again: %q", got[2:])
		}
	})
}

func TestShortOutageIsSilent(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		llm := downUntil(t, time.Now().Add(outageNotifyAfter-6*time.Minute), errors.New("overloaded"))
		a, st, chat := newAgent(t, llm)
		enqueue(t, a, event("1", "x"))
		stop := running(t.Context(), a)
		defer stop()
		time.Sleep(20 * time.Minute)
		synctest.Wait()
		if o := outageOf(st); o == nil || o.Failures != 4 || o.Notified {
			t.Fatalf("outage=%+v", o)
		}
		time.Sleep(2 * time.Hour)
		synctest.Wait()
		if got := sent(chat); len(got) != 0 || outageOf(st) != nil || len(inbox(st)) != 0 {
			t.Errorf("sent=%q outage=%+v inbox=%v", got, outageOf(st), inbox(st))
		}
	})
}

func TestOutageNoticeNeedsBothTimeAndFailures(t *testing.T) {
	cases := []struct {
		name     string
		ago      time.Duration
		failures int
		want     int
	}{
		{name: "long and repeated", ago: outageNotifyAfter, failures: outageMinFailures - 1, want: 1},
		{name: "repeated but short", ago: outageNotifyAfter - time.Second, failures: 10, want: 0},
		{name: "long but one failure after a sleep", ago: 8 * time.Hour, failures: outageMinFailures - 2, want: 0},
	}
	for _, c := range cases {
		now := time.Now()
		a, st, chat := newAgent(t, replies(claude.Result{}, errors.New("down")))
		a.now = func() time.Time { return now }
		update(t, st, func(s *store.State) { s.Outage = &store.Outage{Since: now.Add(-c.ago), Failures: c.failures} })
		enqueue(t, a, event("1", "x"))
		if err := a.Reflect(t.Context()); err == nil {
			t.Fatal("reflect passed")
		}
		if got := sent(chat); len(got) != c.want {
			t.Errorf("%s: sent=%q", c.name, got)
		}
		if o := outageOf(st); o.Failures != c.failures+1 || o.Notified != (c.want == 1) {
			t.Errorf("%s: outage=%+v", c.name, o)
		}
	}
}

func TestOutageNoticeIsNotRepeatedAfterRestart(t *testing.T) {
	since := time.Now().Add(-time.Hour)
	a, st, chat := newAgent(t, replies(claude.Result{}, errors.New("down")))
	update(t, st, func(s *store.State) { s.Outage = &store.Outage{Since: since, Failures: 9} })
	enqueue(t, a, event("1", "x"))
	if err := a.Reflect(t.Context()); err == nil {
		t.Fatal("reflect passed")
	}
	if got := sent(chat); len(got) != 1 || !strings.Contains(got[0], localTime(since)) {
		t.Fatalf("sent=%q", got)
	}
	reopened, err := store.Open(a.cfg.StateDir)
	if err != nil {
		t.Fatal(err)
	}
	b := New(a.cfg, reopened, a.llm, chat, a.log)
	if err := b.Reflect(t.Context()); err == nil {
		t.Fatal("reflect passed")
	}
	if got := sent(chat); len(got) != 1 {
		t.Errorf("noticed again after restart: %q", got[1:])
	}
	b.llm = replies(structured(t, readerOutput{}), nil)
	if err := b.Reflect(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got := sent(chat); len(got) != 2 || !strings.Contains(got[1], "再開しました") || outageOf(reopened) != nil {
		t.Errorf("sent=%q outage=%+v", got, outageOf(reopened))
	}
}

func TestUnsentNoticesAreSentLater(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		a, st, chat := newAgent(t, downUntil(t, start.Add(time.Hour), errors.New("down")))
		var discordDown atomic.Bool
		discordDown.Store(true)
		chat.SendFunc = func(context.Context, string, string, string) error {
			if discordDown.Load() {
				return errors.New("discord down")
			}
			return nil
		}
		last := func() string {
			all := sent(chat)
			return all[len(all)-1]
		}
		enqueue(t, a, event("1", "x"))
		stop := running(t.Context(), a)
		defer stop()
		time.Sleep(40 * time.Minute)
		synctest.Wait()
		tried := len(sent(chat))
		if o := outageOf(st); tried < 2 || o.Notified {
			t.Fatalf("tried=%d outage=%+v", tried, o)
		}
		discordDown.Store(false)
		time.Sleep(a.cfg.Reflect.MaxWait)
		synctest.Wait()
		if len(sent(chat)) != tried+1 || !strings.Contains(last(), "止まっています") || !outageOf(st).Notified {
			t.Fatalf("sent=%q outage=%+v", sent(chat)[tried:], outageOf(st))
		}
		discordDown.Store(true)
		time.Sleep(20 * time.Minute)
		synctest.Wait()
		tried = len(sent(chat))
		if o := outageOf(st); o == nil || o.Until.IsZero() || len(inbox(st)) != 0 {
			t.Fatalf("outage=%+v inbox=%v", o, inbox(st))
		}
		discordDown.Store(false)
		time.Sleep(time.Minute)
		synctest.Wait()
		if len(sent(chat)) != tried+1 || !strings.Contains(last(), "再開しました") || outageOf(st) != nil {
			t.Fatalf("sent=%q outage=%+v", sent(chat)[tried:], outageOf(st))
		}
		time.Sleep(10 * time.Minute)
		synctest.Wait()
		if n := len(sent(chat)); n != tried+1 {
			t.Errorf("recovery sent %d times", n-tried)
		}
	})
}

func TestRelapseBeforeRecoveryNoticeStaysOneOutage(t *testing.T) {
	now := time.Now()
	a, st, chat := newAgent(t, replies(claude.Result{}, errors.New("down")))
	update(t, st, func(s *store.State) {
		s.Outage = &store.Outage{Since: now.Add(-time.Hour), Failures: 9, Notified: true, Until: now.Add(-time.Minute)}
	})
	enqueue(t, a, event("1", "x"))
	if err := a.Reflect(t.Context()); err == nil {
		t.Fatal("reflect passed")
	}
	a.notifyRecovery(t.Context())
	if o := outageOf(st); len(sent(chat)) != 0 || o == nil || !o.Until.IsZero() || !o.Notified {
		t.Errorf("sent=%q outage=%+v", sent(chat), o)
	}
}

func TestOutageNoticeHidesSecretsAndLongOutput(t *testing.T) {
	token := "sk-ant-oat01-" + strings.Repeat("aB3_", 20)
	long := errors.New("reader: claude: exit status 1: Authorization: Bearer " + token + "\n" + strings.Repeat("stack trace line\n", 200))
	got := outageNotice(time.Now(), long)
	if strings.Contains(got, token[:20]) || !strings.Contains(got, "Bearer （伏せました）") {
		t.Errorf("secret shown: %s", got)
	}
	if n := len([]rune(got)); n > 400 || strings.Count(got, "\n") != 1 {
		t.Errorf("notice is %d runes: %s", n, got)
	}
	if strings.Contains(got, "直し方") {
		t.Errorf("guessed a fix: %s", got)
	}
}

func TestOutageHintOnlyForKnownCauses(t *testing.T) {
	cases := []struct {
		err  error
		want string
	}{
		{err: errors.New("reader: claude: success: Invalid API key · Please run /login"), want: "/login"},
		{err: errors.New("reader: claude: exit status 1: Not logged in. Run claude auth login to authenticate"), want: "/login"},
		{err: fmt.Errorf("reader: claude: %w: ", &exec.Error{Name: "claude", Err: exec.ErrNotFound}), want: "claude.bin"},
		{err: errors.New("reader: claude: exit status 1: see docs.example/login for details")},
		{err: fmt.Errorf("reader: %w", context.DeadlineExceeded)},
		{err: errors.New("reader: decode: unexpected end of JSON input")},
	}
	for _, c := range cases {
		if got := outageHint(c.err); (c.want == "") != (got == "") || !strings.Contains(got, c.want) {
			t.Errorf("%v: hint=%q", c.err, got)
		}
	}
}
