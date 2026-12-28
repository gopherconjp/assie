package digest

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/gopherconjp/assie/internal/app/assistant/ai"
	"github.com/gopherconjp/assie/internal/app/assistant/prompt"
	"github.com/gopherconjp/assie/internal/app/assistant/talk"
	"github.com/gopherconjp/assie/internal/app/store"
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
	t.Helper()
	return &RunnerMock{RunFunc: func(context.Context, ai.Request) (ai.Result, error) {
		if time.Now().Before(up) {
			return ai.Result{}, err
		}
		return structured(t, prompt.ReaderOutput{}), nil
	}}
}

func stages(t *testing.T, out prompt.ReaderOutput, reflectorErr func() error) *RunnerMock {
	t.Helper()
	return &RunnerMock{RunFunc: func(_ context.Context, req ai.Request) (ai.Result, error) {
		if req.Model != "sonnet" {
			return structured(t, out), nil
		}
		if err := reflectorErr(); err != nil {
			return ai.Result{}, err
		}
		return structured(t, prompt.ReflectorOutput{}), nil
	}}
}

func TestDigest_recordOutage(t *testing.T) {
	t.Parallel()
	t.Run("noticed outage keeps its start", func(t *testing.T) {
		t.Parallel()
		since := time.Now().Add(-48 * time.Hour)
		a, st, _ := newDigest(t, &RunnerMock{})
		update(t, st, func(s *store.State) {
			s.Outage = &store.Outage{Since: since, Last: since.Add(time.Hour), Notified: true}
		})
		a.recordOutage(t.Context(), errors.New("down"), false)
		if o := outageOf(st); !o.Since.Equal(since) || !o.Notified {
			t.Errorf("outage=%+v", o)
		}
	})

	t.Run("remembers that the reflector was down", func(t *testing.T) {
		t.Parallel()
		a, st, _ := newDigest(t, &RunnerMock{})
		for i, reflector := range []bool{false, true, false} {
			a.recordOutage(t.Context(), errors.New("down"), reflector)
			if o := outageOf(st); o.Reflector != (i > 0) || o.Failures != i+1 {
				t.Errorf("%d: outage=%+v", i, o)
			}
		}
	})

	t.Run("failures are logged", func(t *testing.T) {
		t.Parallel()
		a, st, chat := newDigest(t, &RunnerMock{})
		log := logOf(a)
		long := func() {
			t.Helper()
			update(t, st, func(s *store.State) {
				s.Outage = &store.Outage{Since: time.Now().Add(-time.Hour), Last: time.Now(), Failures: 9}
			})
		}
		long()
		a.recordOutage(t.Context(), errors.New("down"), false)
		if log.Len() != 0 {
			t.Errorf("log=%s", log)
		}
		long()
		unblock := blockSaves(t, a)
		a.recordOutage(t.Context(), errors.New("down"), false)
		unblock()
		hasLog(t, log, `level=ERROR msg="record outage" err=`, `level=ERROR msg="record outage notice" err=`)
		long()
		chat.SendFunc = func(context.Context, talk.Place, string, string) error { return errors.New("closed") }
		a.recordOutage(t.Context(), errors.New("down"), false)
		hasLog(t, log, `level=ERROR msg="send outage notice" err=closed`)
	})

	t.Run("long outage is noticed once and recovery once", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			start := time.Now()
			llm := downUntil(t, start.Add(3*time.Hour), errors.New("claude: exit status 1: Invalid API key · Please run /login"))
			a, st, chat := newDigest(t, llm)
			enqueue(t, a, event("1", "x"))
			stop := running(t.Context(), a)
			defer stop()
			time.Sleep(outageNotifyAfter + a.Config.Quiet - 10*time.Second)
			synctest.Wait()
			if got := sent(chat); len(got) != 0 {
				t.Fatalf("noticed early: %q", got)
			}
			time.Sleep(a.Config.MaxWait)
			synctest.Wait()
			got := sent(chat)
			if len(got) != 1 {
				t.Fatalf("sent=%q", got)
			}
			since := prompt.LocalTime(start.Add(a.Config.Quiet + time.Second))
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
			if again := sent(chat); len(again) != 1 {
				t.Fatalf("noticed again: %q", again[1:])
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
	})

	t.Run("short outage is silent", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			llm := downUntil(t, time.Now().Add(outageNotifyAfter-6*time.Minute), errors.New("overloaded"))
			a, st, chat := newDigest(t, llm)
			enqueue(t, a, event("1", "x"))
			stop := running(t.Context(), a)
			defer stop()
			time.Sleep(20 * time.Minute)
			synctest.Wait()
			if o := outageOf(st); o == nil || o.Notified {
				t.Fatalf("outage=%+v", o)
			}
			time.Sleep(2 * time.Hour)
			synctest.Wait()
			if got := sent(chat); len(got) != 0 || outageOf(st) != nil || len(inbox(st)) != 0 {
				t.Errorf("sent=%q outage=%+v inbox=%v", got, outageOf(st), inbox(st))
			}
		})
	})

	t.Run("outage notice needs unbroken failures", func(t *testing.T) {
		t.Parallel()
		cases := []struct {
			name      string
			since     time.Duration
			last      time.Duration
			failures  int
			want      int
			wantSince time.Duration
		}{
			{name: "long", since: 30 * time.Minute, last: 5 * time.Minute, failures: 2, want: 1, wantSince: 30 * time.Minute},
			{name: "short", since: 30*time.Minute - time.Second, last: 5 * time.Minute, failures: 9, want: 0, wantSince: 30*time.Minute - time.Second},
			{name: "slow retries", since: 45 * time.Minute, last: 50 * time.Minute, failures: 2, want: 1, wantSince: 45 * time.Minute},
			{name: "asleep since the last failure", since: 8 * time.Hour, last: 50*time.Minute + time.Second, failures: 9, want: 0},
			{name: "one failure on each side of a nap", since: 45 * time.Minute, last: 45 * time.Minute, failures: 1, want: 0, wantSince: 45 * time.Minute},
		}
		for _, c := range cases {
			now := time.Now().Round(0)
			a, st, chat := newDigest(t, replies(ai.Result{}, errors.New("down")))
			a.Now = func() time.Time { return now }
			update(t, st, func(s *store.State) {
				s.Outage = &store.Outage{Since: now.Add(-c.since), Last: now.Add(-c.last), Failures: c.failures}
			})
			enqueue(t, a, event("1", "x"))
			if err := a.Run(t.Context()); err == nil {
				t.Fatal("reflect passed")
			}
			if got := sent(chat); len(got) != c.want {
				t.Errorf("%s: sent=%q", c.name, got)
			}
			if o := outageOf(st); !o.Since.Equal(now.Add(-c.wantSince)) || !o.Last.Equal(now) || o.Notified != (c.want == 1) {
				t.Errorf("%s: outage=%+v", c.name, o)
			}
		}
	})

	t.Run("reflector outage is noticed among chatter", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			llm := stages(t, prompt.ReaderOutput{}, func() error { return errors.New("reflector down") })
			a, st, chat := newDigest(t, llm)
			update(t, st, func(s *store.State) {
				s.Outage = &store.Outage{Since: time.Now(), Last: time.Now(), Failures: 1, Reflector: true}
			})
			stop := running(t.Context(), a)
			defer stop()
			for i := range 60 {
				enqueue(t, a, event(strconv.Itoa(10+i), "雑談"))
				time.Sleep(time.Minute)
			}
			synctest.Wait()
			if got := sent(chat); len(got) != 1 || !strings.Contains(got[0], "reflector down") {
				t.Errorf("sent=%q", got)
			}
			probes := 0
			for _, r := range reqs(llm) {
				if r.Model == "sonnet" {
					probes++
				}
			}
			if probes < 8 || probes > 12 {
				t.Errorf("probed %d times in an hour", probes)
			}
		})
	})

	t.Run("outage is noticed once when state cannot be saved", func(t *testing.T) {
		t.Parallel()
		a, st, chat := newDigest(t, replies(ai.Result{}, errors.New("down")))
		update(t, st, func(s *store.State) {
			s.Outage = &store.Outage{Since: time.Now().Add(-time.Hour), Last: time.Now(), Failures: 9}
		})
		enqueue(t, a, event("1", "x"))
		blockSaves(t, a)
		for range 3 {
			if err := a.Run(t.Context()); err == nil {
				t.Fatal("reflect passed")
			}
		}
		if got := sent(chat); len(got) != 1 {
			t.Errorf("sent=%q", got)
		}
	})

	t.Run("outage notice is not repeated after restart", func(t *testing.T) {
		t.Parallel()
		since := time.Now().Add(-time.Hour)
		a, st, chat := newDigest(t, replies(ai.Result{}, errors.New("down")))
		update(t, st, func(s *store.State) { s.Outage = &store.Outage{Since: since, Last: time.Now(), Failures: 9} })
		enqueue(t, a, event("1", "x"))
		if err := a.Run(t.Context()); err == nil {
			t.Fatal("reflect passed")
		}
		if got := sent(chat); len(got) != 1 || !strings.Contains(got[0], prompt.LocalTime(since)) {
			t.Fatalf("sent=%q", got)
		}
		reopened, err := store.Open(a.Config.StateDir)
		if err != nil {
			t.Fatal(err)
		}
		b := reopen(a, reopened, chat)
		if err := b.Run(t.Context()); err == nil {
			t.Fatal("reflect passed")
		}
		if got := sent(chat); len(got) != 1 {
			t.Errorf("noticed again after restart: %q", got[1:])
		}
		b.LLM = replies(structured(t, prompt.ReaderOutput{}), nil)
		if err := b.Run(t.Context()); err != nil {
			t.Fatal(err)
		}
		if got := sent(chat); len(got) != 2 || !strings.Contains(got[1], "再開しました") || outageOf(reopened) != nil {
			t.Errorf("sent=%q outage=%+v", got, outageOf(reopened))
		}
	})

	t.Run("unsent notices are sent later", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			start := time.Now()
			a, st, chat := newDigest(t, downUntil(t, start.Add(time.Hour), errors.New("down")))
			var discordDown atomic.Bool
			discordDown.Store(true)
			chat.SendFunc = func(context.Context, talk.Place, string, string) error {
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
			time.Sleep(a.Config.MaxWait)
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
	})

	t.Run("outage notice is sent when stopped", func(t *testing.T) {
		t.Parallel()
		ctx, a, st, _ := stoppedByPosts(t, replies(ai.Result{}, errors.New("down")))
		long := a.Now().Add(-2 * outageNotifyAfter)
		update(t, st, func(s *store.State) {
			s.Outage = &store.Outage{Since: long, Last: a.Now(), Failures: outageMinFailures}
		})
		enqueue(t, a, event("1", "x"))
		if err := a.Run(ctx); err == nil {
			t.Fatal("want error")
		}
		if o := outageOf(st); o == nil || !o.Notified {
			t.Errorf("outage=%+v", o)
		}
	})

	t.Run("reflector outage notice is sent when stopped", func(t *testing.T) {
		t.Parallel()
		ctx, a, st, _ := stoppedByPosts(t, stages(t, prompt.ReaderOutput{}, func() error { return errors.New("down") }))
		last := a.Now().Add(-a.Config.MaxWait)
		update(t, st, func(s *store.State) {
			s.Outage = &store.Outage{Since: a.Now().Add(-2 * outageNotifyAfter), Last: last, Failures: outageMinFailures, Reflector: true}
		})
		enqueue(t, a, event("1", "x"))
		if err := a.Run(ctx); err != nil {
			t.Fatal(err)
		}
		if o := outageOf(st); o == nil || !o.Notified {
			t.Errorf("outage=%+v", o)
		}
	})
}

func TestDigest_reflectorPasses(t *testing.T) {
	t.Parallel()
	t.Run("asks only while the reflector is down", func(t *testing.T) {
		t.Parallel()
		for _, o := range []store.Outage{{}, {Until: time.Now()}, {Reflector: true, Until: time.Now()}} {
			a, st, _ := newDigest(t, &RunnerMock{})
			update(t, st, func(s *store.State) { s.Outage = &o })
			if !a.reflectorPasses(t.Context(), t.Context(), func() error { t.Error("asked"); return nil }) {
				t.Errorf("%+v: did not pass", o)
			}
		}
	})

	t.Run("a passed probe is no failure", func(t *testing.T) {
		t.Parallel()
		a, st, _ := newDigest(t, &RunnerMock{})
		log := logOf(a)
		update(t, st, func(s *store.State) { s.Outage = &store.Outage{Reflector: true, Failures: 1} })
		if !a.reflectorPasses(t.Context(), t.Context(), func() error { return nil }) || outageOf(st).Failures != 1 || log.Len() != 0 {
			t.Errorf("outage=%+v log=%s", outageOf(st), log)
		}
	})

	t.Run("failed probe is logged", func(t *testing.T) {
		t.Parallel()
		a, st, _ := newDigest(t, &RunnerMock{})
		log := logOf(a)
		update(t, st, func(s *store.State) { s.Outage = &store.Outage{Since: time.Now(), Reflector: true} })
		if a.reflectorPasses(t.Context(), t.Context(), func() error { return errors.New("down") }) {
			t.Error("passed")
		}
		hasLog(t, log, `level=ERROR msg="reflector still down" err=down`)
	})

	t.Run("reflector outage ends only when reflector passes", func(t *testing.T) {
		t.Parallel()
		now := time.Now().Round(0)
		reflectorDown := true
		llm := stages(t, prompt.ReaderOutput{Events: []prompt.ReadEvent{{ID: "1"}, {ID: "2", Relevant: true}}}, func() error {
			if reflectorDown {
				return errors.New("prompt is too long")
			}
			return nil
		})
		a, st, chat := newDigest(t, llm)
		a.Now = func() time.Time { return now }
		update(t, st, func(s *store.State) {
			s.Outage = &store.Outage{Since: now.Add(-time.Hour), Last: now.Add(-5 * time.Minute), Reflector: true, Notified: true}
		})
		enqueue(t, a, event("1", "雑談"))
		if err := a.Run(t.Context()); err != nil {
			t.Fatal(err)
		}
		if o := outageOf(st); len(sent(chat)) != 0 || o == nil || !o.Until.IsZero() || len(inbox(st)) != 0 {
			t.Fatalf("chatter ended the outage: sent=%q outage=%+v", sent(chat), o)
		}
		enqueue(t, a, event("2", "依頼"))
		if err := a.Run(t.Context()); err == nil || !outageOf(st).Reflector {
			t.Fatalf("err=%v outage=%+v", err, outageOf(st))
		}
		reflectorDown = false
		if err := a.Run(t.Context()); err != nil {
			t.Fatal(err)
		}
		if got := sent(chat); len(got) != 1 || !strings.Contains(got[0], "再開しました") || outageOf(st) != nil {
			t.Errorf("sent=%q outage=%+v", got, outageOf(st))
		}
	})

	t.Run("reflector outage ends when probe passes after chatter", func(t *testing.T) {
		t.Parallel()
		llm := stages(t, prompt.ReaderOutput{}, func() error { return nil })
		a, st, chat := newDigest(t, llm)
		update(t, st, func(s *store.State) {
			s.Outage = &store.Outage{Since: time.Now().Add(-time.Hour), Last: time.Now().Add(-5 * time.Minute), Reflector: true, Notified: true}
		})
		for _, id := range []string{"1", "2"} {
			enqueue(t, a, event(id, "雑談"))
			if err := a.Run(t.Context()); err != nil {
				t.Fatal(err)
			}
		}
		if got := sent(chat); len(got) != 1 || outageOf(st) != nil {
			t.Errorf("sent=%q outage=%+v", got, outageOf(st))
		}
		if n := len(llm.RunCalls()); n != 3 {
			t.Errorf("probed again after the outage ended: %d calls", n)
		}
	})
}

func TestDigest_endOutage(t *testing.T) {
	t.Parallel()
	a, st, chat := newDigest(t, &RunnerMock{})
	log := logOf(a)
	noticed := func(s *store.State) { s.Outage = &store.Outage{Since: time.Now(), Notified: true} }
	update(t, st, noticed)
	a.endOutage(t.Context())
	if o := savedState(t, a).Outage; o != nil || log.Len() != 0 {
		t.Errorf("outage=%+v log=%s", o, log)
	}
	if wrote(t, a, func() { a.endOutage(t.Context()) }) {
		t.Error("there was no outage to end")
	}
	ended := time.Now().Add(-time.Hour)
	update(t, st, func(s *store.State) { s.Outage = &store.Outage{Notified: true, Until: ended} })
	chat.SendFunc = func(context.Context, talk.Place, string, string) error { return errors.New("closed") }
	a.endOutage(t.Context())
	if o := outageOf(st); !o.Until.Equal(ended) {
		t.Errorf("the end moved: %+v", o)
	}
	chat.SendFunc = newChat().SendFunc
	update(t, st, noticed)
	defer blockSaves(t, a)()
	a.endOutage(t.Context())
	hasLog(t, log, `level=ERROR msg="record recovery" err=`, `level=ERROR msg="clear outage" err=`)
}

func TestDigest_NotifyRecovery(t *testing.T) {
	t.Parallel()
	t.Run("notice is a new message and is sent again until it arrives", func(t *testing.T) {
		t.Parallel()
		a, st, chat := newDigest(t, &RunnerMock{})
		log := logOf(a)
		update(t, st, func(s *store.State) {
			s.Outage = &store.Outage{Since: time.Now(), Notified: true, Until: time.Now()}
		})
		deliver := chat.SendFunc
		chat.SendFunc = func(context.Context, talk.Place, string, string) error { return errors.New("closed") }
		a.NotifyRecovery(t.Context())
		hasLog(t, log, `level=ERROR msg="send recovery notice" err=closed`)
		chat.SendFunc = deliver
		a.NotifyRecovery(t.Context())
		if got := chat.SendCalls(); len(got) != 2 || got[1].ReplyTo != "" || outageOf(st) != nil {
			t.Errorf("sent=%+v outage=%+v", got, outageOf(st))
		}
	})

	t.Run("recovery is not noticed until state is saved", func(t *testing.T) {
		t.Parallel()
		a, st, chat := newDigest(t, replies(structured(t, prompt.ReaderOutput{}), nil))
		update(t, st, func(s *store.State) {
			s.Outage = &store.Outage{Since: time.Now().Add(-time.Hour), Last: time.Now(), Notified: true}
		})
		enqueue(t, a, event("1", "x"))
		unblock := blockSaves(t, a)
		if err := a.Run(t.Context()); err == nil || len(sent(chat)) != 0 {
			t.Fatalf("err=%v sent=%q", err, sent(chat))
		}
		unblock()
		enqueue(t, a, event("2", "y"))
		if err := a.Run(t.Context()); err != nil || len(sent(chat)) != 1 {
			t.Errorf("err=%v sent=%q", err, sent(chat))
		}
	})

	t.Run("relapse before recovery notice stays one outage", func(t *testing.T) {
		t.Parallel()
		now := time.Now()
		a, st, chat := newDigest(t, replies(ai.Result{}, errors.New("down")))
		update(t, st, func(s *store.State) {
			s.Outage = &store.Outage{Since: now.Add(-time.Hour), Last: now.Add(-2 * time.Minute), Notified: true, Until: now.Add(-time.Minute)}
		})
		enqueue(t, a, event("1", "x"))
		if err := a.Run(t.Context()); err == nil {
			t.Fatal("reflect passed")
		}
		a.NotifyRecovery(t.Context())
		if o := outageOf(st); len(sent(chat)) != 0 || o == nil || !o.Until.IsZero() || !o.Notified {
			t.Errorf("sent=%q outage=%+v", sent(chat), o)
		}
	})
}

func Test_outageHint(t *testing.T) {
	t.Parallel()
	t.Run("real start failures", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		plain := filepath.Join(dir, "plain")
		writeFile(t, plain, "x")
		broken := filepath.Join(dir, "broken")
		writeFile(t, broken, "\x00")
		if err := os.Chmod(broken, 0o700); err != nil {
			t.Fatal(err)
		}
		cases := []struct {
			bin, dir string
			want     bool
		}{
			{bin: "no-such-claude", dir: dir, want: true},
			{bin: filepath.Join(dir, "gone"), dir: dir, want: true},
			{bin: plain, dir: dir, want: true},
			{bin: "/bin/sh", dir: filepath.Join(dir, "gone"), want: false},
			{bin: broken, dir: dir, want: false},
		}
		for _, c := range cases {
			cmd := exec.CommandContext(t.Context(), c.bin)
			cmd.Dir = c.dir
			err := cmd.Run()
			if got := outageHint(ai.RunError{Err: fmt.Errorf("claude: %w: ", err)}); err == nil || strings.Contains(got, "claude.bin") != c.want {
				t.Errorf("%s: err=%v hint=%q", c.bin, err, got)
			}
		}
	})

	t.Run("only for known causes", func(t *testing.T) {
		t.Parallel()
		cases := []struct {
			err  error
			want string
		}{
			{err: errors.New("reader: claude: success: Invalid API key · Please run /login"), want: "/login"},
			{err: errors.New("reader: claude: exit status 1: Not logged in. Run claude auth login to authenticate"), want: "/login"},
			{err: errors.New("reader: claude: success: Failed to authenticate. API Error: 401 OAuth token has expired. Please obtain a new token or refresh your existing token"), want: "/login"},
			{err: errors.New("reader: claude: success: Failed to authenticate: OAuth session expired and could not be refreshed"), want: "/login"},
			{err: errors.New("reader: claude: success: Failed to authenticate: OAuth token revoked. Please log in again or contact your administrator"), want: "/login"},
			{err: errors.New("reader: claude: success: Failed to authenticate: this login reached its time limit"), want: "/login"},
			{err: errors.New("reader: claude: success: Failed to authenticate: OAuth token revoked. Set CLAUDE_CODE_OAUTH_TOKEN to a new token from `claude setup-token`, or unset it and run `claude auth login`")},
			{err: errors.New("reader: claude: success: Failed to authenticate. API Error: 403 forbidden")},
			{err: errors.New("reader: claude: exit status 1: see docs.example/login for details")},
			{err: fmt.Errorf("reader: %w", context.DeadlineExceeded)},
			{err: &fs.PathError{Op: "open", Path: "x", Err: fs.ErrNotExist}},
			{err: errors.New("reader: decode: unexpected end of JSON input")},
		}
		for _, c := range cases {
			if got := outageHint(c.err); (c.want == "") != (got == "") || !strings.Contains(got, c.want) {
				t.Errorf("%v: hint=%q", c.err, got)
			}
		}
	})
}

func Test_outageNotice(t *testing.T) {
	t.Parallel()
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
	cut := outageNotice(time.Now(), errors.New("reader: claude: exit status 1: Bearer "+token[:20]+"…"))
	if strings.Contains(cut, token[:20]) {
		t.Errorf("cut secret shown: %s", cut)
	}
}
