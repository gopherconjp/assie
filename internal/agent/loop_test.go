package agent

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/gopherconjp/assie/internal/claude"
	"github.com/gopherconjp/assie/internal/config"
	"github.com/gopherconjp/assie/internal/prompt"
	"github.com/gopherconjp/assie/internal/store"
)

func enqueue(t *testing.T, a *Agent, evs ...store.Event) {
	t.Helper()
	if err := a.Enqueue(evs...); err != nil {
		t.Fatal(err)
	}
}

func inbox(st *store.Store) []store.Event {
	var out []store.Event
	st.View(func(s store.State) { out = slices.Clone(s.Inbox) })
	return out
}

func running(ctx context.Context, a *Agent) (stop func()) {
	ctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() { a.Run(ctx); close(done) }()
	return func() { cancel(); <-done }
}

func TestRunReflectsAfterQuietAndWaitsAfterFailure(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		down := true
		llm := &RunnerMock{RunFunc: func(context.Context, claude.Request) (claude.Result, error) {
			if down {
				return claude.Result{}, errors.New("down")
			}
			return structured(t, prompt.ReaderOutput{}), nil
		}}
		a, st, _ := newAgent(t, llm)
		enqueue(t, a, event("1", "x"))
		stop := running(t.Context(), a)
		defer stop()
		time.Sleep(14 * time.Second)
		if n := len(llm.RunCalls()); n != 0 {
			t.Fatalf("read %d times before quiet", n)
		}
		time.Sleep(3 * time.Second)
		synctest.Wait()
		if n := len(llm.RunCalls()); n != 2 {
			t.Fatalf("read %d times after quiet", n)
		}
		down = false
		time.Sleep(a.cfg.Reflect.MaxWait - 5*time.Second)
		if n := len(llm.RunCalls()); n != 2 {
			t.Fatalf("retried too early: %d", n)
		}
		time.Sleep(10 * time.Second)
		synctest.Wait()
		if n := len(llm.RunCalls()); n != 3 || len(inbox(st)) != 0 {
			t.Errorf("runs=%d inbox=%v", n, inbox(st))
		}
	})
}

func TestRunKeepsBoardInSyncAndExpires(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		a, st, chat := newAgent(t, &RunnerMock{})
		a.cfg.Board.ExpireAfter = 90 * time.Second
		a.addItem(prompt.Op{Kind: "task", Title: "x"})
		stop := running(t.Context(), a)
		defer stop()
		time.Sleep(3 * time.Second)
		synctest.Wait()
		if got := posted(chat); len(got) != 1 {
			t.Fatalf("posted=%v", got)
		}
		time.Sleep(85 * time.Second)
		if it := itemOf(st, 1); it.Status != store.StatusOpen {
			t.Errorf("expired early: %+v", it)
		}
		time.Sleep(60 * time.Second)
		synctest.Wait()
		if got := updated(chat); len(got) != 1 || got[0].Status != store.StatusRejected {
			t.Errorf("updated=%v", got)
		}
	})
}

func TestSlowSweepsAreSpacedApart(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const slow = sweepEvery + 20*time.Second
		a, _, chat := newAgent(t, &RunnerMock{})
		start := time.Now()
		var began []time.Duration
		chat.PostItemFunc = func(context.Context, store.Item) (string, error) {
			began = append(began, time.Since(start))
			time.Sleep(slow)
			return "", errors.New("timeout")
		}
		a.addItem(prompt.Op{Kind: "task", Title: "x"})
		stop := running(t.Context(), a)
		time.Sleep(2*(slow+sweepEvery) + time.Second)
		stop()
		if want := []time.Duration{0, slow + sweepEvery, 2 * (slow + sweepEvery)}; !slices.Equal(began, want) {
			t.Errorf("began=%v want %v", began, want)
		}
	})
}

func TestRunWorksThroughJobsAndRoutines(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		llm := replies(claude.Result{Text: "ok"}, nil)
		a, _, chat := newAgent(t, llm)
		a.cfg.Routines = []config.Routine{{Name: "mail", Every: time.Hour, Prompt: "p"}}
		stop := running(t.Context(), a)
		defer stop()
		if err := a.Converse(t.Context(), Msg{Dest: OwnerDM, ID: "m", Text: "調べて"}); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		if got := sent(chat); !slices.Equal(got, []string{"ok"}) {
			t.Fatalf("sent=%q", got)
		}
		time.Sleep(61 * time.Second)
		synctest.Wait()
		if got := sent(chat); !slices.Equal(got, []string{"ok", "【mail】\nok"}) {
			t.Errorf("sent=%q", got)
		}
	})
}

func TestTypingRepeatsUntilAnswered(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		llm := &RunnerMock{RunFunc: func(context.Context, claude.Request) (claude.Result, error) {
			time.Sleep(2*typingEvery + time.Second)
			return claude.Result{Text: "ok"}, nil
		}}
		a, _, chat := newAgent(t, llm)
		talk(t, a, Msg{Dest: ChannelDest("c9"), ID: "m", Text: "調べて"})
		time.Sleep(time.Minute)
		synctest.Wait()
		if got := chat.TypingCalls(); len(got) != 3 || got[0].To != ChannelDest("c9") {
			t.Errorf("typing=%d", len(got))
		}
	})
}

func TestSubmitGivesUpWhenQueueIsFullAtShutdown(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		a, _, _ := newAgent(t, &RunnerMock{})
		job := func(context.Context) {}
		for range cap(a.jobs) {
			if !a.submit(t.Context(), a.jobs, job) {
				t.Fatal("refused while there was room")
			}
		}
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		if a.submit(ctx, a.jobs, job) {
			t.Error("accepted into a full queue")
		}
		if h := a.health(); h.Waiting != cap(a.jobs) {
			t.Errorf("waiting=%d", h.Waiting)
		}
	})
}

func TestShouldReflectBoundaries(t *testing.T) {
	start := time.Date(2026, 12, 22, 10, 0, 0, 0, time.UTC)
	a, _, _ := newAgent(t, &RunnerMock{})
	now := start
	a.now = func() time.Time { return now }
	enqueue(t, a, event("1", "x"))
	now = start.Add(a.cfg.Reflect.Quiet)
	if !a.shouldReflect() {
		t.Error("must reflect exactly at quiet")
	}
	a.trigger.waitUntil(now)
	if !a.shouldReflect() {
		t.Error("must retry exactly at retryAt")
	}
	now = start.Add(a.cfg.Reflect.MaxWait)
	enqueue(t, a, event("2", "x"))
	if !a.shouldReflect() {
		t.Error("a busy channel must not postpone beyond max wait")
	}
	now = now.Add(-time.Second)
	if a.shouldReflect() {
		t.Error("reflected before max wait")
	}
}

func TestReflectRequestIsUsedOnce(t *testing.T) {
	a, _, _ := newAgent(t, &RunnerMock{})
	a.RequestReflect()
	if a.shouldReflect() {
		t.Error("nothing to reflect")
	}
	enqueue(t, a, event("1", "x"))
	if a.shouldReflect() {
		t.Error("the request must not carry over")
	}
}

func TestCursorsOnlyMoveForward(t *testing.T) {
	a, _, _ := newAgent(t, &RunnerMock{})
	if a.LastSeen() != "" || a.Cursor("c") != "" {
		t.Error("want empty cursors")
	}
	for _, m := range []struct{ ch, id string }{{"a", "100"}, {"a", "99"}, {"b", "200"}, {"c", "150"}} {
		if err := a.SetCursor(m.ch, m.id); err != nil {
			t.Fatal(err)
		}
	}
	if a.Cursor("a") != "100" || a.Cursor("b") != "200" || a.LastSeen() != "200" {
		t.Errorf("a=%s b=%s last=%s", a.Cursor("a"), a.Cursor("b"), a.LastSeen())
	}
}

func poisoned(t *testing.T, model string, bad ...string) *RunnerMock {
	return &RunnerMock{RunFunc: func(_ context.Context, req claude.Request) (claude.Result, error) {
		if req.Model == model && slices.ContainsFunc(bad, func(b string) bool { return strings.Contains(req.Prompt, b) }) {
			return claude.Result{}, errors.New("refused")
		}
		if req.Model == "sonnet" {
			return structured(t, prompt.ReflectorOutput{}), nil
		}
		var out prompt.ReaderOutput
		for i := range 100 {
			id := strconv.Itoa(i)
			out.Events = append(out.Events, prompt.ReadEvent{ID: id, Relevant: true, Summary: "要旨" + id})
		}
		return structured(t, out), nil
	}}
}

func ids(evs []store.Event) []string {
	return pluck(evs, func(e store.Event) string { return e.ID })
}

func isProbe(req claude.Request) bool {
	return strings.Contains(req.Prompt, probe.Content)
}

func TestReflectReadsInBatches(t *testing.T) {
	llm := replies(structured(t, prompt.ReaderOutput{}), nil)
	a, st, _ := newAgent(t, llm)
	for i := range maxBatch + 1 {
		enqueue(t, a, event(strconv.Itoa(10+i), "x"))
	}
	for _, left := range []int{1, 0, 0} {
		if err := a.Reflect(t.Context()); err != nil {
			t.Fatal(err)
		}
		if n := len(inbox(st)); n != left {
			t.Errorf("left %d want %d", n, left)
		}
	}
	if n := len(llm.RunCalls()); n != 2 {
		t.Errorf("empty inbox must not call the model: %d", n)
	}
}

func TestOutageKeepsEventsUncounted(t *testing.T) {
	cases := []struct {
		want  string
		model string
		out   claude.Result
		err   error
	}{
		{want: "reader: down", model: "haiku", err: errors.New("down")},
		{want: "reader: decode", model: "haiku", out: claude.Result{Structured: []byte("broken")}},
		{want: "reflector: down", model: "sonnet", err: errors.New("down")},
		{want: "reflector: decode", model: "sonnet", out: claude.Result{Structured: []byte("broken")}},
	}
	for _, c := range cases {
		llm := &RunnerMock{RunFunc: func(_ context.Context, req claude.Request) (claude.Result, error) {
			if req.Model == c.model {
				return c.out, c.err
			}
			return structured(t, prompt.ReaderOutput{Events: []prompt.ReadEvent{{ID: "2", Relevant: true}}}), nil
		}}
		a, st, chat := newAgent(t, llm)
		enqueue(t, a, event("2", "x"), event("3", "y"))
		for range maxBlamed * 2 {
			if err := a.Reflect(t.Context()); err == nil || errors.Is(err, errEvents) || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("err=%v want %s", err, c.want)
			}
		}
		if got := inbox(st); len(got) != 2 || got[0].Attempts != 0 || got[1].Attempts != 0 {
			t.Errorf("%s: inbox=%+v", c.want, got)
		}
		if got := sent(chat); len(got) != 0 {
			t.Errorf("%s: sent=%q", c.want, got)
		}
	}
}

func TestPoisonEventIsSkippedWithoutHoldingOthers(t *testing.T) {
	t.Parallel()
	for model, bad := range map[string]string{"haiku": "壊れた", "sonnet": "要旨17"} {
		synctest.Test(t, func(t *testing.T) {
			a, st, chat := newAgent(t, poisoned(t, model, bad))
			for i := 10; i < 30; i++ {
				text := "x"
				if i == 17 {
					text = "壊れた"
				}
				enqueue(t, a, event(strconv.Itoa(i), text))
			}
			stop := running(t.Context(), a)
			defer stop()
			time.Sleep(time.Minute)
			synctest.Wait()
			if got := ids(inbox(st)); !slices.Equal(got, []string{"17"}) {
				t.Fatalf("%s: others must go first: %v", model, got)
			}
			time.Sleep(a.cfg.Reflect.MaxWait * 14)
			enqueue(t, a, event("40", "y"))
			time.Sleep(20 * time.Second)
			synctest.Wait()
			if got := ids(inbox(st)); !slices.Equal(got, []string{"17"}) || len(sent(chat)) != 0 {
				t.Fatalf("%s: inbox=%v sent=%q", model, got, sent(chat))
			}
			for i := range 12 {
				enqueue(t, a, event(strconv.Itoa(50+i), "z"))
				time.Sleep(time.Hour)
				synctest.Wait()
			}
			if got := inbox(st); len(got) != 0 {
				t.Errorf("%s: inbox=%+v", model, got)
			}
			if got := sent(chat); len(got) != 1 || !strings.Contains(got[0], event("17", "").Link) {
				t.Errorf("%s: sent=%q", model, got)
			}
			if got := sentTo(chat); !slices.Equal(got, []string{"/"}) {
				t.Errorf("%s: sentTo=%q", model, got)
			}
		})
	}
}

func TestLoneEventSurvivesLongOutage(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		llm := &RunnerMock{RunFunc: func(context.Context, claude.Request) (claude.Result, error) {
			if time.Since(start) < 24*time.Hour {
				return claude.Result{}, errors.New("limit reached")
			}
			return structured(t, prompt.ReaderOutput{}), nil
		}}
		a, st, chat := newAgent(t, llm)
		enqueue(t, a, event("1", "x"))
		stop := running(t.Context(), a)
		defer stop()
		time.Sleep(24 * time.Hour)
		synctest.Wait()
		if got := inbox(st); len(got) != 1 || got[0].Attempts != 0 {
			t.Fatalf("inbox=%+v", got)
		}
		time.Sleep(a.cfg.Reflect.MaxWait + 2*time.Second)
		synctest.Wait()
		if got := sent(chat); len(inbox(st)) != 0 || len(got) != 2 || strings.Contains(got[0]+got[1], "飛ばしました") {
			t.Errorf("inbox=%v sent=%q", inbox(st), got)
		}
	})
}

func TestHungReadIsProbedWithFreshDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		llm := &RunnerMock{RunFunc: func(ctx context.Context, req claude.Request) (claude.Result, error) {
			if isProbe(req) {
				return structured(t, prompt.ReaderOutput{}), ctx.Err()
			}
			<-ctx.Done()
			return claude.Result{}, ctx.Err()
		}}
		a, st, _ := newAgent(t, llm)
		enqueue(t, a, event("1", "x"))
		start := time.Now()
		if err := a.Reflect(t.Context()); !errors.Is(err, errEvents) || !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("err=%v", err)
		}
		if d := time.Since(start); d != stageTimeout {
			t.Errorf("took %s", d)
		}
		if got := inbox(st); got[0].Attempts != 1 {
			t.Errorf("inbox=%+v", got)
		}
	})
}

func TestShutdownIsNotCounted(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	llm := &RunnerMock{RunFunc: func(ctx context.Context, _ claude.Request) (claude.Result, error) {
		cancel()
		return claude.Result{}, ctx.Err()
	}}
	a, st, _ := newAgent(t, llm)
	enqueue(t, a, event("1", "x"))
	if err := a.Reflect(ctx); err == nil || errors.Is(err, errEvents) {
		t.Errorf("err=%v", err)
	}
	if got := inbox(st); len(got) != 1 || got[0].Attempts != 0 {
		t.Errorf("inbox=%+v", got)
	}
	if o := outageOf(st); o != nil {
		t.Errorf("outage=%+v", o)
	}
}

func contextOf(content ...string) func(context.Context, string, string, int) ([]store.Event, error) {
	return func(context.Context, string, string, int) ([]store.Event, error) {
		var out []store.Event
		for i, c := range content {
			out = append(out, event(strconv.Itoa(10+i), c))
		}
		return out, nil
	}
}

func TestEventIsNotBlamedForItsContext(t *testing.T) {
	a, st, chat := newAgent(t, poisoned(t, "haiku", "壊れた"))
	chat.BeforeFunc = contextOf("壊れた")
	enqueue(t, a, event("20", "x"))
	update(t, st, func(s *store.State) {
		s.Inbox[0].Attempts, s.Inbox[0].Blamed, s.Inbox[0].OthersPassed = 9, maxBlamed-1, true
	})
	if err := a.Reflect(t.Context()); err != nil || len(inbox(st)) != 0 || len(sent(chat)) != 0 {
		t.Errorf("err=%v inbox=%v sent=%q", err, inbox(st), sent(chat))
	}
}

func TestKnownBadEventsLeaveContextOnlyAfterFailure(t *testing.T) {
	for _, c := range []struct {
		name  string
		bad   []string
		calls int
	}{
		{"skipped", []string{"飛ばした"}, 3},
		{"set aside", []string{"壊れた"}, 3},
		{"healthy", nil, 2},
	} {
		llm := poisoned(t, "haiku", c.bad...)
		a, st, chat := newAgent(t, llm)
		chat.BeforeFunc = contextOf("飛ばした", "壊れた", "ふつう")
		enqueue(t, a, event("11", "壊れた"), event("13", "x"))
		update(t, st, func(s *store.State) {
			s.Skipped = []string{"10"}
			s.Inbox[0].Attempts, s.Inbox[0].RetryAt = 1, time.Now().Add(time.Hour)
		})
		if err := a.Reflect(t.Context()); err != nil {
			t.Fatal(err)
		}
		got := reqs(llm)
		if len(got) != c.calls || !strings.Contains(got[0].Prompt, "壊れた") || !strings.Contains(got[c.calls-2].Prompt, "ふつう") {
			t.Errorf("%s: %d calls", c.name, len(got))
		}
	}
}

func TestOthersMustPassBetweenFailures(t *testing.T) {
	llm := poisoned(t, "haiku", "壊れた")
	a, st, chat := newAgent(t, llm)
	enqueue(t, a, event("1", "壊れた"))
	update(t, st, func(s *store.State) { s.Inbox[0].Attempts, s.Inbox[0].OthersPassed = 1, true })
	for range maxBlamed {
		if err := a.Reflect(t.Context()); !errors.Is(err, errEvents) {
			t.Fatalf("err=%v", err)
		}
		a.makeAllDue()
	}
	if len(inbox(st)) != 1 || len(sent(chat)) != 0 {
		t.Errorf("inbox=%v sent=%q", inbox(st), sent(chat))
	}
}

func TestChatterDoesNotVouchForTheReflector(t *testing.T) {
	a, st, _ := newAgent(t, replies(structured(t, prompt.ReaderOutput{}), nil))
	enqueue(t, a, event("1", "x"), event("2", "雑談"))
	update(t, st, func(s *store.State) {
		s.Inbox[0].Attempts, s.Inbox[0].RetryAt = 1, time.Now().Add(time.Hour)
	})
	if err := a.Reflect(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got := inbox(st); len(got) != 1 || got[0].OthersPassed {
		t.Errorf("inbox=%+v", got)
	}
}

func TestBrokenModelDoesNotBurnCalls(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		llm := &RunnerMock{RunFunc: func(_ context.Context, req claude.Request) (claude.Result, error) {
			if isProbe(req) {
				return structured(t, prompt.ReaderOutput{}), nil
			}
			return claude.Result{}, errors.New("connection reset")
		}}
		a, _, _ := newAgent(t, llm)
		for i := range maxBatch {
			enqueue(t, a, event(strconv.Itoa(10+i), "x"))
		}
		stop := running(t.Context(), a)
		defer stop()
		time.Sleep(time.Hour)
		synctest.Wait()
		if n := len(llm.RunCalls()); n > 50 {
			t.Errorf("%d calls in an hour", n)
		}
	})
}

func TestRequestDuringReflectIsKept(t *testing.T) {
	llm := &RunnerMock{}
	a, _, _ := newAgent(t, llm)
	llm.RunFunc = func(_ context.Context, req claude.Request) (claude.Result, error) {
		if isProbe(req) {
			return structured(t, prompt.ReaderOutput{}), nil
		}
		a.RequestReflect()
		return claude.Result{}, errors.New("refused")
	}
	enqueue(t, a, event("1", "x"))
	for range 4 {
		if err := a.Reflect(t.Context()); !errors.Is(err, errEvents) {
			t.Fatalf("err=%v", err)
		}
		if !a.shouldReflect() {
			t.Fatal("the request was lost")
		}
	}
}

func TestNothingIsSkippedUntilAnotherEventPasses(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		llm := &RunnerMock{RunFunc: func(_ context.Context, req claude.Request) (claude.Result, error) {
			if !isProbe(req) && time.Since(start) < 24*time.Hour {
				return claude.Result{}, errors.New("connection reset")
			}
			return structured(t, prompt.ReaderOutput{}), nil
		}}
		a, st, chat := newAgent(t, llm)
		for i := 10; i < 30; i++ {
			enqueue(t, a, event(strconv.Itoa(i), "x"))
		}
		stop := running(t.Context(), a)
		defer stop()
		time.Sleep(23 * time.Hour)
		synctest.Wait()
		if got := inbox(st); len(got) != 20 || got[0].Attempts < maxBlamed {
			t.Fatalf("left %d: %+v", len(got), got)
		}
		time.Sleep(5 * time.Hour)
		synctest.Wait()
		if len(inbox(st)) != 0 || len(sent(chat)) != 0 {
			t.Errorf("inbox=%v sent=%q", inbox(st), sent(chat))
		}
	})
}

func TestSlowStagesAreNotTheEventsFault(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		llm := &RunnerMock{RunFunc: func(ctx context.Context, req claude.Request) (claude.Result, error) {
			select {
			case <-ctx.Done():
				return claude.Result{}, ctx.Err()
			case <-time.After(6 * time.Minute):
			}
			return structured(t, prompt.ReaderOutput{Events: []prompt.ReadEvent{{ID: "2", Relevant: req.Model == "haiku"}}}), nil
		}}
		a, st, _ := newAgent(t, llm)
		enqueue(t, a, event("2", "x"))
		if err := a.Reflect(t.Context()); err != nil || len(inbox(st)) != 0 {
			t.Errorf("err=%v inbox=%v", err, inbox(st))
		}
	})
}

func TestReadyFreshEventsGoBeforeRetries(t *testing.T) {
	now := time.Now()
	a, st, _ := newAgent(t, poisoned(t, "haiku", "壊れた"))
	a.now = func() time.Time { return now }
	enqueue(t, a, event("1", "壊れた"), event("2", "x"))
	update(t, st, func(s *store.State) { s.Inbox[0].Attempts = 1 })
	pick := func() []string {
		batch, _ := a.nextBatch(inbox(st), now)
		return ids(batch)
	}
	if got := pick(); !slices.Equal(got, []string{"1"}) || !a.shouldReflect() {
		t.Errorf("a due retry must not wait for quiet: %v", got)
	}
	now = now.Add(a.cfg.Reflect.Quiet)
	if got := pick(); !slices.Equal(got, []string{"2"}) {
		t.Errorf("picked %v", got)
	}
}

func TestRetryDoesNotRestartNarrowing(t *testing.T) {
	a, st, _ := newAgent(t, poisoned(t, "haiku", "壊れた"))
	enqueue(t, a, event("1", "壊れた"))
	update(t, st, func(s *store.State) { s.Inbox[0].Attempts = 1 })
	a.limit = 4
	if err := a.Reflect(t.Context()); !errors.Is(err, errEvents) || a.limit != 4 {
		t.Errorf("err=%v limit=%d", err, a.limit)
	}
}

func TestBlameContinuesAfterRestart(t *testing.T) {
	now := time.Now()
	a, _, _ := newAgent(t, poisoned(t, "haiku", "壊れた"))
	a.now = func() time.Time { return now }
	enqueue(t, a, event("1", "壊れた"))
	fail := func() {
		t.Helper()
		if err := a.Reflect(t.Context()); !errors.Is(err, errEvents) {
			t.Fatalf("err=%v", err)
		}
	}
	fail()
	if !a.shouldReflect() {
		t.Error("the first retry must be immediate")
	}
	fail()
	if a.shouldReflect() {
		t.Error("later retries must wait")
	}
	for i := range maxBlamed - 1 {
		enqueue(t, a, event(strconv.Itoa(10+i), "x"))
		now = now.Add(a.cfg.Reflect.Quiet)
		if err := a.Reflect(t.Context()); err != nil {
			t.Fatal(err)
		}
		a.makeAllDue()
		fail()
	}
	enqueue(t, a, event("20", "x"))
	now = now.Add(a.cfg.Reflect.Quiet)
	if err := a.Reflect(t.Context()); err != nil {
		t.Fatal(err)
	}
	reopened, err := store.Open(a.cfg.StateDir)
	if err != nil {
		t.Fatal(err)
	}
	if got := inbox(reopened); len(got) != 1 || got[0].Blamed != maxBlamed-1 || !got[0].OthersPassed || !now.Before(got[0].RetryAt) {
		t.Fatalf("inbox=%+v", got)
	}
	chat := newChat()
	a = New(a.cfg, reopened, a.llm, chat, "/bin/assie", a.log)
	a.makeAllDue()
	fail()
	if len(inbox(reopened)) != 0 || len(sent(chat)) != 1 {
		t.Errorf("inbox=%v sent=%q", inbox(reopened), sent(chat))
	}
}

func TestOnePassDuringOutageDropsNothing(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		llm := &RunnerMock{RunFunc: func(_ context.Context, req claude.Request) (claude.Result, error) {
			if isProbe(req) || req.Model == "sonnet" {
				return structured(t, prompt.ReflectorOutput{}), nil
			}
			if strings.Contains(req.Prompt, "たまたま") {
				return structured(t, prompt.ReaderOutput{Events: []prompt.ReadEvent{{ID: "40", Relevant: true}}}), nil
			}
			return claude.Result{}, errors.New("connection reset")
		}}
		a, st, chat := newAgent(t, llm)
		for i := 10; i < 30; i++ {
			enqueue(t, a, event(strconv.Itoa(i), "x"))
		}
		stop := running(t.Context(), a)
		defer stop()
		time.Sleep(5 * time.Hour)
		enqueue(t, a, event("40", "たまたま"))
		time.Sleep(24 * time.Hour)
		synctest.Wait()
		if got := inbox(st); len(got) != 20 || len(sent(chat)) != 0 {
			t.Errorf("left %d sent=%d", len(got), len(sent(chat)))
		}
	})
}

func TestUnknownContextDoesNotHoldEvent(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		a, st, chat := newAgent(t, poisoned(t, "haiku", "壊れた"))
		chat.BeforeFunc = contextOf("壊れた")
		enqueue(t, a, event("20", "x"))
		stop := running(t.Context(), a)
		defer stop()
		time.Sleep(6 * time.Minute)
		synctest.Wait()
		if got := inbox(st); len(got) != 0 {
			t.Errorf("inbox=%+v", got)
		}
	})
}

func TestRequestReflectReadsFreshEventsFirst(t *testing.T) {
	llm := poisoned(t, "haiku", "壊れた")
	a, st, _ := newAgent(t, llm)
	enqueue(t, a, event("1", "壊れた"), event("2", "x"))
	update(t, st, func(s *store.State) {
		s.Inbox[0].Attempts, s.Inbox[0].RetryAt = 1, time.Now().Add(time.Hour)
	})
	a.makeAllDue()
	if err := a.Reflect(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got := ids(inbox(st)); !slices.Equal(got, []string{"1"}) || !a.shouldReflect() {
		t.Errorf("inbox=%v", got)
	}
}

func TestEventStaysUntilNoticeIsSent(t *testing.T) {
	now := time.Now()
	a, st, chat := newAgent(t, poisoned(t, "haiku", "壊れた"))
	a.now = func() time.Time { return now }
	enqueue(t, a, event("1", "壊れた"))
	update(t, st, func(s *store.State) {
		s.Inbox[0].Attempts, s.Inbox[0].Blamed, s.Inbox[0].OthersPassed = 9, maxBlamed-1, true
	})
	closed := errors.New("DM closed")
	chat.SendFunc = func(context.Context, Dest, string, string) error { return closed }
	if err := a.Reflect(t.Context()); !errors.Is(err, closed) {
		t.Errorf("err=%v", err)
	}
	if n := len(inbox(st)); n != 1 {
		t.Fatalf("dropped silently: %d", n)
	}
	chat.SendFunc = newChat().SendFunc
	update(t, st, func(s *store.State) { s.Inbox[0].OthersPassed = true })
	now = now.Add(a.cfg.Reflect.MaxWait << maxBackoff)
	if err := a.Reflect(t.Context()); !errors.Is(err, errEvents) {
		t.Errorf("err=%v", err)
	}
	if n := len(inbox(st)); n != 0 {
		t.Errorf("left %d", n)
	}
}

func TestReaderContextIsFetchedOncePerChannel(t *testing.T) {
	a, _, chat := newAgent(t, &RunnerMock{})
	chat.BeforeFunc = func(_ context.Context, ch, _ string, _ int) ([]store.Event, error) {
		if ch == "c1" {
			return nil, errors.New("no access")
		}
		return []store.Event{{ID: "0", ChannelID: ch}}, nil
	}
	other := store.Event{ID: "3", ChannelID: "c2"}
	got := a.contextFor(t.Context(), []store.Event{event("1", "x"), event("2", "x"), other})
	if len(got) != 1 || got[0].ChannelID != "c2" {
		t.Errorf("context=%+v", got)
	}
	calls := chat.BeforeCalls()
	if len(calls) != 2 || calls[0].MessageID != "1" || calls[1].MessageID != "3" || calls[0].Limit != contextLimit {
		t.Errorf("calls=%+v", calls)
	}
}

func TestEnqueueContinuesPastSeenEvents(t *testing.T) {
	a, st, _ := newAgent(t, &RunnerMock{})
	enqueue(t, a, event("1", "x"))
	enqueue(t, a, event("1", "x"), event("2", " "), event("3", "y"))
	if got := pluck(inbox(st), func(e store.Event) string { return e.ID }); !slices.Equal(got, []string{"1", "3"}) {
		t.Errorf("inbox=%v", got)
	}
}

func TestReflectShowsBoardAndDropsOldItems(t *testing.T) {
	titles := []string{"会場を予約", "名札を発注", "懇親会の案内"}
	prompts := map[string]string{}
	llm := &RunnerMock{RunFunc: func(_ context.Context, req claude.Request) (claude.Result, error) {
		prompts[req.Model] = req.Prompt
		if req.Model == "haiku" {
			return structured(t, prompt.ReaderOutput{Events: []prompt.ReadEvent{{ID: "1", Relevant: true}}}), nil
		}
		return structured(t, prompt.ReflectorOutput{}), nil
	}}
	a, st, _ := newAgent(t, llm)
	now := time.Now()
	update(t, st, func(s *store.State) {
		s.AddItem(store.Item{Title: titles[0]}, now)
		s.AddItem(store.Item{Title: titles[1]}, now.Add(-time.Hour)).Status = store.StatusDone
		s.AddItem(store.Item{Title: titles[2]}, now.Add(-keepClosed-time.Hour)).Status = store.StatusDone
	})
	enqueue(t, a, event("1", "x"))
	if err := a.Reflect(t.Context()); err != nil {
		t.Fatal(err)
	}
	for model, want := range map[string][]bool{"haiku": {true, false, false}, "sonnet": {true, true, false}} {
		for i, title := range titles {
			if got := strings.Contains(prompts[model], title); got != want[i] {
				t.Errorf("%s sees %s: %v", model, title, got)
			}
		}
	}
	st.View(func(s store.State) {
		if len(s.Items) != 2 {
			t.Errorf("items=%+v", s.Items)
		}
	})
}

func TestRoutinesContinuePastSkipped(t *testing.T) {
	llm := replies(claude.Result{Text: prompt.NoReport}, nil)
	a, _, _ := newAgent(t, llm)
	a.cfg.Routines = []config.Routine{{Name: "mail", Every: time.Hour, Prompt: "p"}}
	a.runRoutines(t.Context(), t.Context())
	yaml := "- {name: broken, every: 1m, prompt: x}\n- {name: mail, every: 1h, prompt: dup}\n- {name: a, every: 1h, prompt: first}\n- {name: z, every: 1h, prompt: last}\n"
	writeRoutines(t, a, yaml, time.Now().Add(-time.Hour))
	if _, skipped := a.routines(); len(skipped) != 2 {
		t.Errorf("skipped=%v", skipped)
	}
	a.runRoutines(t.Context(), t.Context())
	if n := len(llm.RunCalls()); n != 3 {
		t.Errorf("runs=%d", n)
	}
}

func TestBrokenRoutineInConfigDoesNotStopTheOthers(t *testing.T) {
	llm := replies(claude.Result{Text: prompt.NoReport}, nil)
	a, _, chat := newAgent(t, llm)
	a.cfg.Routines = []config.Routine{
		{Name: "too often", Every: time.Minute, Prompt: "p1"},
		{Name: "Sunday as 7", At: "09:00", Days: []int{7}, Prompt: "p2"},
		{Name: "mail", Every: time.Hour, Prompt: "p3"},
	}
	a.runRoutines(t.Context(), t.Context())
	if got := prompts(llm); len(got) != 1 || !strings.Contains(got[0], "p3") {
		t.Errorf("ran %q", got)
	}
	got := sent(chat)
	if len(got) != 1 || !strings.HasPrefix(got[0], skippedNotice) {
		t.Fatalf("sent=%q", got)
	}
	for _, want := range []string{`config.yaml: routine "too often": every must be at least 5m`, `config.yaml: routine "Sunday as 7": days must be`} {
		if !strings.Contains(got[0], "\n- "+want) {
			t.Errorf("notice %q missing %q", got[0], want)
		}
	}
}

func TestRoutinesAreToldApartByNameAndSchedule(t *testing.T) {
	llm := replies(claude.Result{Text: prompt.NoReport}, nil)
	a, st, _ := newAgent(t, llm)
	a.now = func() time.Time { return time.Date(2026, 12, 23, 21, 30, 0, 0, time.Local) }
	a.cfg.Routines = []config.Routine{
		{Name: "確認", At: "12:30", Prompt: "昼"},
		{Name: "確認", At: "21:00", Prompt: "夜"},
		{Name: "確認", At: "21:00", Prompt: "夜の重なり"},
	}
	writeFile(t, a.cfg.RoutinesPath(), "- {name: 確認, at: \"21:00\", days: [6, 5, 4, 3, 2, 1, 0], prompt: ファイルの重なり}\n- {name: 確認, every: 1h, prompt: 毎時}\n")
	rs, skipped := a.routines()
	if len(rs) != 3 || len(skipped) != 2 || !strings.Contains(skipped[0].Error(), "config.yaml") || !strings.Contains(skipped[1].Error(), "routines.yaml") {
		t.Fatalf("routines=%+v skipped=%v", rs, skipped)
	}
	a.runRoutines(t.Context(), t.Context())
	a.runRoutines(t.Context(), t.Context())
	if got := prompts(llm); len(got) != 2 || !strings.Contains(got[0], "夜") || strings.Contains(got[0], "重なり") || !strings.Contains(got[1], "毎時") {
		t.Errorf("ran %q", got)
	}
	st.View(func(s store.State) {
		if len(s.RoutineLast) != 2 || s.RoutineLast["at=21:00 確認"].IsZero() || s.RoutineLast["every=1h0m0s 確認"].IsZero() {
			t.Errorf("last=%v", s.RoutineLast)
		}
	})
}

func TestRoutineKeysMatchSavedState(t *testing.T) {
	a, _, _ := newAgent(t, replies(claude.Result{Text: prompt.NoReport}, nil))
	cases := []struct {
		r    config.Routine
		want string
	}{
		{config.Routine{Name: "at=09:00 a", Every: 4 * time.Hour}, "every=4h0m0s at=09:00 a"},
		{config.Routine{Name: "復帰", AfterGap: 30 * time.Minute}, "after_gap=30m0s 復帰"},
		{config.Routine{Name: "確認", At: "9:05"}, "at=09:05 確認"},
		{config.Routine{Name: "確認", At: "23:59", Days: []int{5, 1, 0, 1}}, "at=23:59,days=0.1.5 確認"},
	}
	for _, c := range cases {
		c.r.Prompt = "p"
		a.cfg.Routines = []config.Routine{c.r}
		rs, skipped := a.routines()
		if len(rs) != 1 || len(skipped) != 0 {
			t.Errorf("%+v: routines=%+v skipped=%v", c.r, rs, skipped)
			continue
		}
		if got := rs[0].Key(); got != c.want {
			t.Errorf("%+v: key=%q want %q", c.r, got, c.want)
		}
	}
}

func TestSkippedReasonListsEveryMistake(t *testing.T) {
	a, _, _ := newAgent(t, replies(claude.Result{Text: prompt.NoReport}, nil))
	a.cfg.Routines = []config.Routine{{Name: "a", Every: time.Minute, At: "later", Days: []int{7, -1}}}
	want := `config.yaml: routine "a": name and prompt are required
routine "a": set exactly one of every, at or after_gap
routine "a": every must be at least 5m
routine "a": at must be HH:MM
routine "a": days must be 0 (Sunday) to 6 (Saturday), got 7
routine "a": days must be 0 (Sunday) to 6 (Saturday), got -1`
	rs, skipped := a.routines()
	if len(rs) != 0 || len(skipped) != 1 || skipped[0].Error() != want {
		t.Errorf("routines=%+v skipped=%v\nwant %s", rs, skipped, want)
	}
}

func TestSkippedRoutinesAreToldOnce(t *testing.T) {
	llm := replies(claude.Result{Text: prompt.NoReport}, nil)
	a, st, chat := newAgent(t, llm)
	a.cfg.Routines = []config.Routine{{Name: "a", Every: time.Minute, Prompt: "p"}}
	var failing error
	chat.SendFunc = func(context.Context, Dest, string, string) error { return failing }
	failing = errors.New("discord is down")
	a.runRoutines(t.Context(), t.Context())
	failing = nil
	if len(sent(chat)) != 1 {
		t.Fatalf("sent=%q", sent(chat))
	}
	a.runRoutines(t.Context(), t.Context())
	a.runRoutines(t.Context(), t.Context())
	if got := sent(chat); len(got) != 2 {
		t.Fatalf("a failed notice is sent again, a delivered one is not: %q", got)
	}
	b := New(a.cfg, st, llm, chat, "/bin/assie", a.log)
	b.runRoutines(t.Context(), t.Context())
	if got := sent(chat); len(got) != 2 {
		t.Errorf("told again after a restart: %q", got)
	}
	writeFile(t, a.cfg.RoutinesPath(), "- name: a: b\n")
	b.runRoutines(t.Context(), t.Context())
	b.runRoutines(t.Context(), t.Context())
	got := sent(chat)
	if len(got) != 3 || !strings.Contains(got[2], "routines.yaml") || strings.Contains(got[2], "at least 5m") {
		t.Fatalf("only the new reason is told: %q", got)
	}
	writeFile(t, a.cfg.RoutinesPath(), "[]\n")
	b.runRoutines(t.Context(), t.Context())
	writeFile(t, a.cfg.RoutinesPath(), "- name: a: b\n")
	b.runRoutines(t.Context(), t.Context())
	if got := sent(chat); len(got) != 4 {
		t.Errorf("a mistake that came back is told again: %q", got)
	}
}

func TestSecondRoutineWithTheSameReasonIsTold(t *testing.T) {
	llm := replies(claude.Result{Text: prompt.NoReport}, nil)
	a, _, chat := newAgent(t, llm)
	broken := "- {name: 確認, at: \"12:30\", days: [7], prompt: 昼}\n"
	writeFile(t, a.cfg.RoutinesPath(), broken)
	a.runRoutines(t.Context(), t.Context())
	writeFile(t, a.cfg.RoutinesPath(), broken+"- {name: 確認, at: \"21:00\", days: [7], prompt: 夜}\n")
	a.runRoutines(t.Context(), t.Context())
	a.runRoutines(t.Context(), t.Context())
	got := sent(chat)
	if len(got) != 2 || strings.Count(got[1], "\n- ") != 1 || !strings.Contains(got[1], "got 7") {
		t.Errorf("the second routine is told once, without the first: %q", got)
	}
}

func TestMistypedRoutineValueDoesNotStopTheOthers(t *testing.T) {
	llm := replies(claude.Result{Text: prompt.NoReport}, nil)
	a, _, chat := newAgent(t, llm)
	yaml := "- {name: often, every: 30min, prompt: p1}\n- {name: mail, every: 1h, prompt: p2}\n"
	writeFile(t, a.cfg.RoutinesPath(), yaml)
	a.runRoutines(t.Context(), t.Context())
	writeFile(t, a.cfg.RoutinesPath(), "\n"+yaml)
	a.runRoutines(t.Context(), t.Context())
	if got := prompts(llm); len(got) != 1 || !strings.Contains(got[0], "p2") {
		t.Errorf("ran %q", got)
	}
	if got := sent(chat); len(got) != 1 || !strings.Contains(got[0], "\n- routines.yaml: routine \"often\": cannot unmarshal !!str `30min`") {
		t.Errorf("sent=%q", got)
	}
}

func TestPassRestoresPace(t *testing.T) {
	a, _, _ := newAgent(t, poisoned(t, "haiku"))
	a.limit, a.freshFails = 12, 2
	for _, want := range []int{24, 48, maxBatch} {
		enqueue(t, a, event(strconv.Itoa(want), "x"))
		if err := a.Reflect(t.Context()); err != nil {
			t.Fatal(err)
		}
		if a.limit != want || a.freshFails != 0 {
			t.Errorf("limit=%d want %d freshFails=%d", a.limit, want, a.freshFails)
		}
	}
}

func TestRetryIntervalDoublesUpToTheCap(t *testing.T) {
	now := time.Now().Round(0)
	a, st, _ := newAgent(t, poisoned(t, "haiku", "壊れた"))
	a.now = func() time.Time { return now }
	enqueue(t, a, event("1", "壊れた"))
	for i, times := range []time.Duration{0, 1, 2, 4, 8, 16, 32, 32} {
		if err := a.Reflect(t.Context()); !errors.Is(err, errEvents) {
			t.Fatalf("err=%v", err)
		}
		next := inbox(st)[0].RetryAt
		if got := next.Sub(now); got != times*a.cfg.Reflect.MaxWait {
			t.Errorf("wait %d = %s", i, got)
		}
		now = next
	}
	if a.freshFails != 1 {
		t.Errorf("retries must not count as fresh failures: %d", a.freshFails)
	}
}

func TestSkipRemembersNewestIDs(t *testing.T) {
	a, st, chat := newAgent(t, poisoned(t, "haiku", "壊れた"))
	enqueue(t, a, event("1", "壊れた"))
	update(t, st, func(s *store.State) {
		s.Inbox[0].Attempts, s.Inbox[0].Blamed, s.Inbox[0].OthersPassed = 6, maxBlamed-1, true
		for i := range maxSkipped {
			s.Skipped = append(s.Skipped, strconv.Itoa(1000+i))
		}
	})
	if err := a.Reflect(t.Context()); !errors.Is(err, errEvents) {
		t.Fatalf("err=%v", err)
	}
	st.View(func(s store.State) {
		if n := len(s.Skipped); n != maxSkipped || s.Skipped[0] != "1001" || s.Skipped[n-1] != "1" {
			t.Errorf("skipped=%v", s.Skipped)
		}
	})
	if got := sent(chat); len(got) != 1 || !strings.HasPrefix(got[0], "7 回") {
		t.Errorf("sent=%q", got)
	}
}

func TestSweepFinishesWhenStopped(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, a, st, _ := stoppedByPosts(t, &RunnerMock{})
		update(t, st, func(s *store.State) {
			s.AddItem(store.Item{Kind: store.KindInfo, Title: "a"}, a.now())
			s.AddItem(store.Item{Kind: store.KindInfo, Title: "b"}, a.now())
		})
		a.Run(ctx)
		if got := messageIDs(st); !slices.Equal(got, []string{"msg-a", "msg-b"}) {
			t.Errorf("message ids=%q", got)
		}
	})
}

func TestReflectPostsWhatItDecidedWhenStopped(t *testing.T) {
	llm := &RunnerMock{RunFunc: func(_ context.Context, req claude.Request) (claude.Result, error) {
		if req.Model != "sonnet" {
			return structured(t, prompt.ReaderOutput{Events: []prompt.ReadEvent{{ID: "1", Relevant: true, Summary: "s"}}}), nil
		}
		return structured(t, prompt.ReflectorOutput{Ops: []prompt.Op{
			{Op: prompt.OpUpdate, ItemID: 1, Detail: "続き"},
			{Op: prompt.OpAdd, Kind: store.KindInfo, Title: "b"},
		}}), nil
	}}
	ctx, a, st, _ := stoppedByPosts(t, llm)
	update(t, st, func(s *store.State) {
		s.AddItem(store.Item{Kind: store.KindInfo, Title: "a"}, a.now())
		s.Outage = &store.Outage{Since: a.now(), Notified: true}
	})
	enqueue(t, a, event("1", "x"))
	if err := a.Reflect(ctx); err != nil {
		t.Fatal(err)
	}
	if got := messageIDs(st); !slices.Equal(got, []string{"msg-a", "msg-b"}) {
		t.Errorf("message ids=%q", got)
	}
	if o := outageOf(st); o != nil {
		t.Errorf("the recovery must be told: %+v", o)
	}
}

func TestSkipNoticeIsSentWhenStopped(t *testing.T) {
	ctx, a, st, _ := stoppedByPosts(t, poisoned(t, "haiku", "壊れた"))
	bad := event("1", "壊れた")
	bad.Attempts, bad.Blamed, bad.OthersPassed = maxBlamed, maxBlamed-1, true
	update(t, st, func(s *store.State) { s.Inbox = []store.Event{bad} })
	if err := a.Reflect(ctx); !errors.Is(err, errEvents) {
		t.Errorf("err=%v", err)
	}
	if got := inbox(st); len(got) != 0 {
		t.Errorf("inbox=%+v", got)
	}
}

func TestStopCutsModelCalls(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		llm := &RunnerMock{RunFunc: func(ctx context.Context, _ claude.Request) (claude.Result, error) {
			<-ctx.Done()
			return claude.Result{}, ctx.Err()
		}}
		a, _, _ := newAgent(t, llm)
		enqueue(t, a, event("1", "x"))
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		start := time.Now()
		if err := a.Reflect(ctx); !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("err=%v", err)
		}
		if d := time.Since(start); d != time.Second {
			t.Errorf("took %s", d)
		}
	})
}

func TestRunningWorkIsReportedAndNothingNewIsTakenAfterStop(t *testing.T) {
	cases := []struct {
		name  string
		start func(context.Context, *Agent) error
		want  string
	}{
		{"conversation", func(ctx context.Context, a *Agent) error { return a.Converse(ctx, dm("1", "直して")) }, "1: 済みました"},
		{"approved item", func(ctx context.Context, a *Agent) error { return a.Decide(ctx, 1, ActionApprove, "") }, "m1: 反映しました: 済みました"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				llm := &RunnerMock{}
				a, st, chat := newAgent(t, llm)
				for _, title := range []string{"a", "b"} {
					addOpenItem(t, st, store.Item{Kind: store.KindTask, Title: title})
				}
				chat.SendFunc = func(ctx context.Context, _ Dest, _, _ string) error { return ctx.Err() }
				ctx, stop := context.WithCancel(t.Context())
				llm.RunFunc = func(runCtx context.Context, _ claude.Request) (claude.Result, error) {
					stop()
					if err := a.Converse(ctx, Msg{Dest: ChannelDest("c9"), ID: "2", Text: "止めたあとの依頼"}); err != nil {
						t.Error(err)
					}
					if err := a.Decide(ctx, 2, ActionApprove, ""); err == nil {
						t.Error("approved after the stop signal")
					}
					return claude.Result{Text: "済みました"}, runCtx.Err()
				}
				if err := c.start(ctx, a); err != nil {
					t.Fatal(err)
				}
				a.Run(ctx)
				if got := replied(chat); !slices.Equal(got, []string{c.want}) {
					t.Errorf("replied=%q", got)
				}
				if n := len(llm.RunCalls()); n != 1 || len(a.jobs) != 0 {
					t.Errorf("runs=%d jobs=%d", n, len(a.jobs))
				}
				if it := itemOf(st, 2); it.Status != store.StatusOpen {
					t.Errorf("item=%+v", it)
				}
			})
		})
	}
}

func TestStopCutsWhicheverCallReflectWaitsFor(t *testing.T) {
	relevant := prompt.ReaderOutput{Events: []prompt.ReadEvent{{ID: "1", Relevant: true, Summary: "s"}}}
	cases := []struct {
		name  string
		waits func(claude.Request) bool
		fails string
		read  prompt.ReaderOutput
	}{
		{name: "context"},
		{name: "reader", waits: func(r claude.Request) bool { return r.Model == "haiku" }},
		{name: "reader probe", waits: isProbe, fails: "haiku"},
		{name: "reflector", waits: func(r claude.Request) bool { return r.Model == "sonnet" }, read: relevant},
		{name: "reflector probe", waits: isProbe, fails: "sonnet", read: relevant},
		{name: "recovery check", waits: isProbe},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				a, st, chat := newAgent(t, &RunnerMock{RunFunc: func(ctx context.Context, req claude.Request) (claude.Result, error) {
					switch {
					case c.waits != nil && c.waits(req):
						<-ctx.Done()
						return claude.Result{}, ctx.Err()
					case req.Model == c.fails:
						return claude.Result{}, errors.New("down")
					case req.Model == "sonnet":
						return structured(t, prompt.ReflectorOutput{}), nil
					}
					return structured(t, c.read), nil
				}})
				if c.waits == nil {
					chat.BeforeFunc = func(ctx context.Context, _, _ string, _ int) ([]store.Event, error) {
						<-ctx.Done()
						return nil, ctx.Err()
					}
				}
				before := store.Outage{Since: a.now().Add(-2 * outageNotifyAfter), Last: a.now().Add(-a.cfg.Reflect.MaxWait), Failures: outageMinFailures, Reflector: true}
				update(t, st, func(s *store.State) { s.Outage = &before })
				enqueue(t, a, event("1", "x"))
				ctx, stop := context.WithCancel(t.Context())
				time.AfterFunc(time.Second, stop)
				start := time.Now()
				err := a.Reflect(ctx)
				if errors.Is(err, errEvents) {
					t.Errorf("the stop was blamed on the events: %v", err)
				}
				if d := time.Since(start); d != time.Second {
					t.Errorf("took %s", d)
				}
				if c.waits != nil {
					if o := outageOf(st); o == nil || o.Failures != before.Failures || len(sent(chat)) != 0 {
						t.Errorf("the stop was counted as a failure: outage=%+v sent=%q", o, sent(chat))
					}
				}
			})
		})
	}
}

func TestSweepSavesWhatCouldNotBeSaved(t *testing.T) {
	a, _, _ := newAgent(t, &RunnerMock{})
	unblock := blockSaves(t, a)
	if err := a.Enqueue(event("1", "x")); err == nil {
		t.Error("want the save error")
	}
	unblock()
	a.sweep(t.Context())
	if s := savedState(t, a); len(s.Inbox) != 1 || s.Cursors["c1"] != "1" {
		t.Errorf("state=%+v", s)
	}
}
