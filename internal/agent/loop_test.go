package agent

import (
	"context"
	"errors"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/gopherconjp/discord-agent/internal/claude"
	"github.com/gopherconjp/discord-agent/internal/config"
	"github.com/gopherconjp/discord-agent/internal/store"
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
			return structured(t, readerOutput{}), nil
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
		if n := len(llm.RunCalls()); n != 1 {
			t.Fatalf("read %d times after quiet", n)
		}
		down = false
		time.Sleep(a.cfg.Reflect.MaxWait - 5*time.Second)
		if n := len(llm.RunCalls()); n != 1 {
			t.Fatalf("retried too early: %d", n)
		}
		time.Sleep(10 * time.Second)
		synctest.Wait()
		if n := len(llm.RunCalls()); n != 2 || len(inbox(st)) != 0 {
			t.Errorf("runs=%d inbox=%v", n, inbox(st))
		}
	})
}

func TestRunKeepsBoardInSyncAndExpires(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		a, st, chat := newAgent(t, &RunnerMock{})
		a.cfg.Board.ExpireAfter = 90 * time.Second
		a.addItem(op{Kind: "task", Title: "x"})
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

func TestRunWorksThroughJobsAndRoutines(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		llm := &RunnerMock{RunFunc: func(context.Context, claude.Request) (claude.Result, error) {
			return claude.Result{Text: "ok"}, nil
		}}
		a, _, chat := newAgent(t, llm)
		a.cfg.Routines = []config.Routine{{Name: "mail", Every: time.Hour, Prompt: "p"}}
		stop := running(t.Context(), a)
		defer stop()
		if err := a.Converse(t.Context(), Msg{ID: "m", Text: "調べて"}); err != nil {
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
		talk(t, a, Msg{ChannelID: "c9", ID: "m", Text: "調べて"})
		time.Sleep(time.Minute)
		if got := chat.TypingCalls(); len(got) != 3 || got[0].ChannelID != "c9" {
			t.Errorf("typing=%d", len(got))
		}
	})
}

func TestSubmitGivesUpWhenQueueIsFullAtShutdown(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		a, _, _ := newAgent(t, &RunnerMock{})
		job := func(context.Context) {}
		for range cap(a.jobs) {
			if !a.submit(t.Context(), job) {
				t.Fatal("refused while there was room")
			}
		}
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		if a.submit(ctx, job) {
			t.Error("accepted into a full queue")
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
	a.retryAt = now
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

func TestReflectReadsInBatches(t *testing.T) {
	var prompts []string
	fail := true
	llm := &RunnerMock{RunFunc: func(_ context.Context, req claude.Request) (claude.Result, error) {
		prompts = append(prompts, req.Prompt)
		if fail {
			return claude.Result{}, errors.New("down")
		}
		return structured(t, readerOutput{}), nil
	}}
	a, st, _ := newAgent(t, llm)
	for i := range maxBatch + 1 {
		enqueue(t, a, event(strconv.Itoa(10+i), "x"))
	}
	if err := a.Reflect(t.Context()); err == nil || !strings.Contains(err.Error(), "reader: down") {
		t.Fatalf("err=%v", err)
	}
	if got := inbox(st); len(got) != maxBatch+1 || got[0].Attempts != 1 || got[1].Attempts != 0 {
		t.Errorf("a failure must be counted on the first event only: %+v", got[:2])
	}
	fail = false
	for _, left := range []int{maxBatch, 0} {
		if err := a.Reflect(t.Context()); err != nil {
			t.Fatal(err)
		}
		if n := len(inbox(st)); n != left {
			t.Errorf("left %d want %d", n, left)
		}
	}
	for i, want := range []int{maxBatch, 1, maxBatch} {
		if n := strings.Count(prompts[i], `"content"`); n != want {
			t.Errorf("run %d read %d events, want %d", i, n, want)
		}
	}
	if err := a.Reflect(t.Context()); err != nil || len(prompts) != 3 {
		t.Errorf("empty inbox must not call the model: %d %v", len(prompts), err)
	}
}

func TestStuckNoticeComesAtTheLimit(t *testing.T) {
	llm := &RunnerMock{RunFunc: func(context.Context, claude.Request) (claude.Result, error) {
		return claude.Result{Structured: []byte("broken")}, nil
	}}
	a, _, chat := newAgent(t, llm)
	enqueue(t, a, event("1", "x"))
	for i := range maxAttempts {
		if n := len(sent(chat)); n != 0 {
			t.Fatalf("notified after %d attempts", i)
		}
		if err := a.Reflect(t.Context()); err == nil || !strings.Contains(err.Error(), "reader: decode") {
			t.Fatalf("err=%v", err)
		}
	}
	if got := sent(chat); len(got) != 1 || !strings.Contains(got[0], event("1", "").Link) || !strings.Contains(got[0], "reader: decode") {
		t.Errorf("sent=%q", got)
	}
}

func TestReflectorFailureKeepsEvents(t *testing.T) {
	for name, res := range map[string]struct {
		out claude.Result
		err error
	}{"reflector: down": {err: errors.New("down")}, "reflector: decode": {out: claude.Result{Structured: []byte("broken")}}} {
		llm := &RunnerMock{RunFunc: func(_ context.Context, req claude.Request) (claude.Result, error) {
			if req.Model == "haiku" {
				return structured(t, readerOutput{Events: []readEvent{{ID: "1", Relevant: true}}}), nil
			}
			return res.out, res.err
		}}
		a, st, _ := newAgent(t, llm)
		enqueue(t, a, event("1", "x"))
		if err := a.Reflect(t.Context()); err == nil || !strings.Contains(err.Error(), name) {
			t.Errorf("err=%v want %s", err, name)
		}
		if got := inbox(st); len(got) != 1 || got[0].Attempts != 1 {
			t.Errorf("inbox=%+v", got)
		}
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

func TestSkipOnlyDropsStuckEvent(t *testing.T) {
	a, st, chat := newAgent(t, &RunnerMock{})
	talk(t, a, Msg{ID: "m", Text: "!skip"})
	enqueue(t, a, event("1", "x"), event("2", "y"))
	talk(t, a, Msg{ID: "m", Text: "!skip"})
	if n := len(inbox(st)); n != 2 {
		t.Fatalf("dropped an event that has not failed: %d", n)
	}
	if err := st.Update(func(s *store.State) error { s.Inbox[0].Attempts = 1; return nil }); err != nil {
		t.Fatal(err)
	}
	talk(t, a, Msg{ID: "m", Text: "!skip"})
	if got := inbox(st); len(got) != 1 || got[0].ID != "2" {
		t.Errorf("inbox=%+v", got)
	}
	none := "止まっている発言はありません。"
	if got := sent(chat); !slices.Equal(got, []string{none, none, "飛ばしました: " + event("1", "").Link}) {
		t.Errorf("sent=%q", got)
	}
	if !a.shouldReflect() {
		t.Error("the rest must be read right away")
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
	prompts := map[string]string{}
	llm := &RunnerMock{RunFunc: func(_ context.Context, req claude.Request) (claude.Result, error) {
		prompts[req.Model] = req.Prompt
		if req.Model == "haiku" {
			return structured(t, readerOutput{Events: []readEvent{{ID: "1", Relevant: true}}}), nil
		}
		return structured(t, reflectorOutput{}), nil
	}}
	a, st, _ := newAgent(t, llm)
	for i, age := range []time.Duration{0, time.Hour, keepClosed + time.Hour} {
		if err := st.Update(func(s *store.State) error {
			it := s.AddItem(store.Item{Title: []string{"開いた項目", "最近閉じた項目", "昔閉じた項目"}[i]}, time.Now().Add(-age))
			if i > 0 {
				it.Status = store.StatusDone
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	enqueue(t, a, event("1", "x"))
	if err := a.Reflect(t.Context()); err != nil {
		t.Fatal(err)
	}
	for model, want := range map[string][]bool{"haiku": {true, false, false}, "sonnet": {true, true, false}} {
		for i, title := range []string{"開いた項目", "最近閉じた項目", "昔閉じた項目"} {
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
	llm := &RunnerMock{RunFunc: func(context.Context, claude.Request) (claude.Result, error) {
		return claude.Result{Text: noReport}, nil
	}}
	a, _, _ := newAgent(t, llm)
	a.cfg.Routines = []config.Routine{{Name: "mail", Every: time.Hour, Prompt: "p"}}
	a.runRoutines(t.Context())
	yaml := "- {name: broken, every: 1m, prompt: x}\n- {name: mail, every: 1h, prompt: dup}\n- {name: a, every: 1h, prompt: first}\n- {name: z, every: 1h, prompt: last}\n"
	if err := os.WriteFile(a.cfg.RoutinesPath(), []byte(yaml), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, skipped := a.routines(); len(skipped) != 2 {
		t.Errorf("skipped=%v", skipped)
	}
	a.runRoutines(t.Context())
	if n := len(llm.RunCalls()); n != 3 {
		t.Errorf("runs=%d", n)
	}
}
