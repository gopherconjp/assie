package assistant

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"slices"
	"strconv"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/gopherconjp/assie/internal/adapter/claude"
	"github.com/gopherconjp/assie/internal/adapter/claude/prompt"
	"github.com/gopherconjp/assie/internal/app/assistant/talk"
	"github.com/gopherconjp/assie/internal/app/store"
)

func poisoned(t *testing.T, model string, bad ...string) *RunnerMock {
	t.Helper()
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

func contextOf(content ...string) func(context.Context, string, string, int) ([]store.Event, error) {
	return func(context.Context, string, string, int) ([]store.Event, error) {
		var out []store.Event
		for i, c := range content {
			out = append(out, event(strconv.Itoa(10+i), c))
		}
		return out, nil
	}
}

func logOf(a *Assistant) *bytes.Buffer {
	var out bytes.Buffer
	a.digest.log = slog.New(slog.NewTextHandler(&out, nil))
	return &out
}

func hasLog(t *testing.T, out *bytes.Buffer, lines ...string) {
	t.Helper()
	for _, line := range lines {
		if !strings.Contains(out.String(), line) {
			t.Errorf("missing %q in %s", line, out)
		}
	}
}

func Test_digest_request(t *testing.T) {
	t.Parallel()
	t.Run("is used once", func(t *testing.T) {
		t.Parallel()
		a, _, _ := newAgent(t, &RunnerMock{})
		a.digest.request()
		if a.digest.shouldReflect() {
			t.Error("nothing to reflect")
		}
		enqueue(t, a, event("1", "x"))
		if a.digest.shouldReflect() {
			t.Error("the request must not carry over")
		}
	})

	t.Run("failure to save is logged", func(t *testing.T) {
		t.Parallel()
		a, st, _ := newAgent(t, &RunnerMock{})
		log := logOf(a)
		enqueue(t, a, event("1", "x"))
		a.digest.request()
		if log.Len() != 0 {
			t.Errorf("log=%s", log)
		}
		update(t, st, func(s *store.State) { s.Inbox[0].RetryAt = time.Now() })
		defer blockSaves(t, a)()
		a.digest.request()
		hasLog(t, log, `level=ERROR msg="request reflect" err=`)
	})

	t.Run("request during reflect is kept", func(t *testing.T) {
		t.Parallel()
		llm := &RunnerMock{}
		a, _, _ := newAgent(t, llm)
		llm.RunFunc = func(_ context.Context, req claude.Request) (claude.Result, error) {
			if isProbe(req) {
				return structured(t, prompt.ReaderOutput{}), nil
			}
			a.digest.request()
			return claude.Result{}, errors.New("refused")
		}
		enqueue(t, a, event("1", "x"))
		for range 4 {
			if err := a.digest.run(t.Context()); !errors.Is(err, errEvents) {
				t.Fatalf("err=%v", err)
			}
			if !a.digest.shouldReflect() {
				t.Fatal("the request was lost")
			}
		}
	})

	t.Run("reads fresh events first", func(t *testing.T) {
		t.Parallel()
		llm := poisoned(t, "haiku", "壊れた")
		a, st, _ := newAgent(t, llm)
		enqueue(t, a, event("1", "壊れた"), event("2", "x"))
		update(t, st, func(s *store.State) {
			s.Inbox[0].Attempts, s.Inbox[0].RetryAt = 1, time.Now().Add(time.Hour)
		})
		a.digest.makeAllDue()
		if err := a.digest.run(t.Context()); err != nil {
			t.Fatal(err)
		}
		if got := ids(inbox(st)); !slices.Equal(got, []string{"1"}) || !a.digest.shouldReflect() {
			t.Errorf("inbox=%v", got)
		}
	})

	t.Run("survives the deploy", func(t *testing.T) {
		t.Parallel()
		a, st, _ := newAgent(t, &RunnerMock{})
		enqueue(t, a, event("1", "x"))
		a.digest.request()
		if evs := inbox(st); len(evs) != 1 || !evs[0].EnqueuedAt.IsZero() {
			t.Errorf("inbox=%+v", evs)
		}
	})
}

func Test_digest_shouldReflect(t *testing.T) {
	t.Parallel()
	t.Run("waits for quiet", func(t *testing.T) {
		t.Parallel()
		a, _, _ := newAgent(t, &RunnerMock{})
		now := time.Date(2026, 12, 22, 10, 0, 0, 0, time.UTC)
		a.now = func() time.Time { return now }
		if a.digest.shouldReflect() {
			t.Fatal("reflected with empty inbox")
		}
		a.digest.trigger.waitUntil(now.Add(time.Second))
		if a.digest.shouldReflect() {
			t.Fatal("reflected with empty inbox before retryAt")
		}
		if err := a.Enqueue(event("1", "x")); err != nil {
			t.Fatal(err)
		}
		now = now.Add(10 * time.Second)
		if err := a.Enqueue(event("2", "x")); err != nil {
			t.Fatal(err)
		}
		now = now.Add(10 * time.Second)
		if a.digest.shouldReflect() {
			t.Fatal("reflected before quiet")
		}
		now = now.Add(6 * time.Second)
		if !a.digest.shouldReflect() {
			t.Fatal("did not reflect after quiet")
		}
		a.digest.trigger.waitUntil(now.Add(time.Minute))
		if a.digest.shouldReflect() {
			t.Fatal("reflected before retryAt")
		}
		a.digest.request()
		if !a.digest.shouldReflect() {
			t.Fatal("a request must override retryAt")
		}
	})

	t.Run("boundaries", func(t *testing.T) {
		t.Parallel()
		start := time.Date(2026, 12, 22, 10, 0, 0, 0, time.UTC)
		a, _, _ := newAgent(t, &RunnerMock{})
		now := start
		a.now = func() time.Time { return now }
		enqueue(t, a, event("1", "x"))
		now = start.Add(a.cfg.Reflect.Quiet)
		if !a.digest.shouldReflect() {
			t.Error("must reflect exactly at quiet")
		}
		a.digest.trigger.waitUntil(now)
		if !a.digest.shouldReflect() {
			t.Error("must retry exactly at retryAt")
		}
		now = start.Add(a.cfg.Reflect.MaxWait)
		enqueue(t, a, event("2", "x"))
		if !a.digest.shouldReflect() {
			t.Error("a busy channel must not postpone beyond max wait")
		}
		now = now.Add(-time.Second)
		if a.digest.shouldReflect() {
			t.Error("reflected before max wait")
		}
	})
}

func Test_digest_nextBatch(t *testing.T) {
	t.Parallel()
	now := time.Now()
	a, st, _ := newAgent(t, poisoned(t, "haiku", "壊れた"))
	a.now = func() time.Time { return now }
	enqueue(t, a, event("1", "壊れた"), event("2", "x"))
	update(t, st, func(s *store.State) { s.Inbox[0].Attempts = 1 })
	pick := func() []string {
		batch, _ := a.digest.nextBatch(inbox(st), now)
		return ids(batch)
	}
	if got := pick(); !slices.Equal(got, []string{"1"}) || !a.digest.shouldReflect() {
		t.Errorf("a due retry must not wait for quiet: %v", got)
	}
	enqueue(t, a, event("3", "x"))
	update(t, st, func(s *store.State) { s.Inbox[2].Attempts = 1 })
	if got := pick(); !slices.Equal(got, []string{"1"}) {
		t.Errorf("the oldest due retry comes first: %v", got)
	}
	now = now.Add(a.cfg.Reflect.Quiet)
	if got := pick(); !slices.Equal(got, []string{"2"}) {
		t.Errorf("picked %v", got)
	}
	update(t, st, func(s *store.State) { s.Inbox = s.Inbox[1:2] })
	now = now.Add(a.cfg.Reflect.MaxWait)
	enqueue(t, a, event("4", "x"))
	if _, ready := a.digest.nextBatch(inbox(st), now); !ready {
		t.Error("a busy channel must not postpone past max wait")
	}
}

func Test_digest_reflectIfDue(t *testing.T) {
	t.Parallel()
	a, _, _ := newAgent(t, replies(claude.Result{}, errors.New("down")))
	enqueue(t, a, event("1", "x"))
	a.digest.freshFails = maxFreshFails
	a.digest.request()
	log := logOf(a)
	a.digest.reflectIfDue(t.Context())
	hasLog(t, log, `level=ERROR msg=reflect err="reader: down`)
	if now := a.now(); a.digest.trigger.due(now) || !a.digest.trigger.due(now.Add(a.cfg.Reflect.MaxWait)) {
		t.Error("an outage after repeated failures must wait before the next try")
	}
}

func Test_digest_run(t *testing.T) {
	t.Parallel()
	t.Run("adds item and resolves", func(t *testing.T) {
		t.Parallel()
		llm := &RunnerMock{}
		llm.RunFunc = func(_ context.Context, req claude.Request) (claude.Result, error) {
			if !req.NoTools {
				return claude.Result{}, errors.New("reader and reflector must not have tools")
			}
			switch req.Model {
			case "haiku":
				if !strings.Contains(req.Prompt, "<external_event>") {
					return claude.Result{}, errors.New("bodies must be wrapped")
				}
				return structured(t, prompt.ReaderOutput{Events: []prompt.ReadEvent{{ID: "1", Relevant: true, Summary: "旅費の申請フォームを共有する", Suggestion: "Issue にする"}, {ID: "2", Relevant: false}}}), nil
			case "sonnet":
				if strings.Contains(req.Prompt, "おはよう") {
					return claude.Result{}, errors.New("reflector must not see bodies")
				}
				return structured(t, prompt.ReflectorOutput{Ops: []prompt.Op{{Op: prompt.OpAdd, Kind: "task", Title: "フォームを共有", Action: "#50 の子 Issue を作る"}}}), nil
			}
			return claude.Result{}, errors.New("unexpected model " + req.Model)
		}
		a, st, chat := newAgent(t, llm)
		for _, ev := range []store.Event{event("1", "フォーム共有して"), event("2", "おはよう")} {
			if err := a.Enqueue(ev); err != nil {
				t.Fatal(err)
			}
		}
		if err := a.digest.run(context.Background()); err != nil {
			t.Fatal(err)
		}
		if got := posted(chat); len(got) != 1 || got[0].Title != "フォームを共有" {
			t.Fatalf("posted=%v", got)
		}
		st.View(func(s store.State) {
			if len(s.Inbox) != 0 {
				t.Errorf("inbox not resolved: %v", s.Inbox)
			}
			if len(s.Items) != 1 || s.Items[0].MessageID != "msg-フォームを共有" || s.Items[0].Status != store.StatusOpen {
				t.Errorf("items=%+v", s.Items)
			}
		})
	})

	t.Run("reader sees preceding messages", func(t *testing.T) {
		t.Parallel()
		llm := &RunnerMock{}
		var read string
		llm.RunFunc = func(_ context.Context, req claude.Request) (claude.Result, error) {
			read = req.Prompt
			return structured(t, prompt.ReaderOutput{Events: []prompt.ReadEvent{{ID: "2", Relevant: false}}}), nil
		}
		a, _, chat := newAgent(t, llm)
		chat.BeforeFunc = func(_ context.Context, channelID, messageID string, _ int) ([]store.Event, error) {
			if channelID == "c1" && messageID == "2" {
				return []store.Event{event("1", "送る余裕あれば送って欲しい")}, nil
			}
			return nil, nil
		}
		if err := a.Enqueue(event("2", "送信済み！")); err != nil {
			t.Fatal(err)
		}
		if err := a.digest.run(context.Background()); err != nil {
			t.Fatal(err)
		}
		ctxAt := strings.Index(read, "送る余裕あれば")
		evAt := strings.Index(read, "送信済み！")
		if ctxAt < 0 || evAt < 0 || ctxAt > evAt || !strings.Contains(read, "直前の発言") {
			t.Fatalf("read=%s", read)
		}
	})

	t.Run("logs what it read and decided", func(t *testing.T) {
		t.Parallel()
		ops := []prompt.Op{{Op: prompt.OpAdd, ItemID: 7, Kind: "task", Title: "会場", Reason: "依頼"}}
		llm := &RunnerMock{RunFunc: func(_ context.Context, req claude.Request) (claude.Result, error) {
			if req.Model == "sonnet" {
				return structured(t, prompt.ReflectorOutput{Ops: ops}), nil
			}
			return structured(t, prompt.ReaderOutput{Events: []prompt.ReadEvent{{ID: "1", Relevant: true, Summary: "要旨"}, {ID: "2", Relevant: true}}}), nil
		}}
		a, _, chat := newAgent(t, llm)
		log := logOf(a)
		chat.BeforeFunc = func(context.Context, string, string, int) ([]store.Event, error) {
			return nil, errors.New("no access")
		}
		ev := event("1", "x")
		enqueue(t, a, ev)
		if err := a.Reflect(t.Context()); err != nil {
			t.Fatal(err)
		}
		hasLog(t, log, "level=WARN msg=\"reader context\" channel="+ev.ChannelID+" err=\"no access\"", "level=INFO msg=read id=1 where="+prompt.Where(ev)+" relevant=true summary=要旨", "level=INFO msg=reflect op=add item=7 kind=task title=会場 reason=依頼")
		if strings.Contains(log.String(), "op=none") {
			t.Errorf("log=%s", log)
		}
		ops = nil
		enqueue(t, a, event("2", "y"))
		if err := a.Reflect(t.Context()); err != nil {
			t.Fatal(err)
		}
		hasLog(t, log, "level=INFO msg=reflect op=none events=1")
	})

	t.Run("fresh events are not suspected as context", func(t *testing.T) {
		t.Parallel()
		llm := poisoned(t, "haiku", "壊れた")
		a, st, chat := newAgent(t, llm)
		chat.BeforeFunc = contextOf("ふつう")
		enqueue(t, a, event("1", "壊れた"), event("10", "ふつう"))
		update(t, st, func(s *store.State) { s.Inbox[0].Attempts = 1 })
		if err := a.digest.run(t.Context()); !errors.Is(err, errEvents) {
			t.Fatalf("err=%v", err)
		}
		if got := prompts(llm); len(got) != 2 || !strings.Contains(got[0], "ふつう") || !strings.Contains(got[1], probe.Content) {
			t.Errorf("prompts=%q", got)
		}
	})

	t.Run("second retry reads without any context", func(t *testing.T) {
		t.Parallel()
		llm := poisoned(t, "haiku", "壊れた")
		a, st, chat := newAgent(t, llm)
		chat.BeforeFunc = contextOf("飛ばした", "ふつう")
		enqueue(t, a, event("1", "壊れた"))
		update(t, st, func(s *store.State) { s.Inbox[0].Attempts, s.Skipped = 2, []string{"10"} })
		if err := a.digest.run(t.Context()); !errors.Is(err, errEvents) {
			t.Fatalf("err=%v", err)
		}
		if got := prompts(llm); len(got) != 3 || strings.Contains(got[1], "飛ばした") || strings.Contains(got[1], "ふつう") {
			t.Errorf("prompts=%q", got)
		}
	})

	t.Run("a pass vouches only for events that failed", func(t *testing.T) {
		t.Parallel()
		for _, relevant := range []bool{true, false} {
			a, st, _ := newAgent(t, replies(structured(t, prompt.ReaderOutput{Events: []prompt.ReadEvent{{ID: "3", Relevant: relevant}}}), nil))
			enqueue(t, a, event("1", "x"), event("2", "x"), event("3", "x"), event("4", "x"))
			update(t, st, func(s *store.State) {
				for i, attempts := range []int{1, 2} {
					s.Inbox[i].Attempts, s.Inbox[i].RetryAt = attempts, time.Now().Add(time.Hour)
				}
			})
			a.digest.limit = 1
			if err := a.digest.run(t.Context()); err != nil {
				t.Fatal(err)
			}
			got := pluck(inbox(st), func(e store.Event) bool { return e.OthersPassed })
			if !slices.Equal(got, []bool{relevant, relevant, false}) {
				t.Errorf("relevant=%v: passed=%v", relevant, got)
			}
		}
	})

	t.Run("failed pair is narrowed", func(t *testing.T) {
		t.Parallel()
		a, st, _ := newAgent(t, poisoned(t, "haiku", "壊れた"))
		enqueue(t, a, event("1", "壊れた"), event("2", "x"))
		err := a.digest.run(t.Context())
		if !errors.Is(err, errEvents) || !strings.Contains(err.Error(), "発言のせいで") || !strings.Contains(err.Error(), "refused") {
			t.Errorf("err=%v", err)
		}
		if got := inbox(st); a.digest.limit != 1 || got[0].Attempts != 0 || got[1].Attempts != 0 {
			t.Errorf("limit=%d inbox=%+v", a.digest.limit, got)
		}
	})

	t.Run("event is skipped at the fifth blame", func(t *testing.T) {
		t.Parallel()
		for _, c := range []struct {
			blamed int
			passed bool
			skips  bool
		}{{3, true, false}, {4, false, false}, {4, true, true}} {
			a, st, _ := newAgent(t, poisoned(t, "haiku", "壊れた"))
			log := logOf(a)
			ev := event("1", "壊れた")
			ev.Link = "https://example.com/1"
			enqueue(t, a, event("0", "x"), ev)
			update(t, st, func(s *store.State) {
				s.Inbox[0].Attempts, s.Inbox[0].RetryAt = 1, time.Now().Add(time.Hour)
				s.Inbox[1].Attempts, s.Inbox[1].Blamed, s.Inbox[1].OthersPassed = 6, c.blamed, c.passed
				s.Skipped = []string{"90"}
			})
			if err := a.digest.run(t.Context()); !errors.Is(err, errEvents) {
				t.Fatalf("err=%v", err)
			}
			saved := savedState(t, a)
			if c.skips {
				if !slices.Equal(saved.Skipped, []string{"90", "1"}) || !slices.Equal(ids(saved.Inbox), []string{"0"}) {
					t.Errorf("%+v: skipped=%v inbox=%v", c, saved.Skipped, ids(saved.Inbox))
				}
				hasLog(t, log, `level=WARN msg="skipped event" link=https://example.com/1`)
				continue
			}
			if got := saved.Inbox; len(got) != 2 || got[0].Attempts != 1 || got[1].Attempts != 7 {
				t.Errorf("%+v: inbox=%+v", c, got)
			}
		}
	})

	t.Run("skips reflector when nothing relevant", func(t *testing.T) {
		t.Parallel()
		llm := &RunnerMock{}
		llm.RunFunc = func(context.Context, claude.Request) (claude.Result, error) {
			return structured(t, prompt.ReaderOutput{Events: []prompt.ReadEvent{{ID: "1", Relevant: false}}}), nil
		}
		a, st, _ := newAgent(t, llm)
		if err := a.Enqueue(event("1", "雑談")); err != nil {
			t.Fatal(err)
		}
		if err := a.digest.run(context.Background()); err != nil {
			t.Fatal(err)
		}
		if got := reqs(llm); len(got) != 1 || got[0].Model != "haiku" {
			t.Fatalf("calls=%v", got)
		}
		st.View(func(s store.State) {
			if len(s.Inbox) != 0 {
				t.Errorf("inbox=%v", s.Inbox)
			}
		})
	})

	t.Run("reads in batches", func(t *testing.T) {
		t.Parallel()
		llm := replies(structured(t, prompt.ReaderOutput{}), nil)
		a, st, _ := newAgent(t, llm)
		for i := range maxBatch + 1 {
			enqueue(t, a, event(strconv.Itoa(10+i), "x"))
		}
		for _, left := range []int{1, 0, 0} {
			if err := a.digest.run(t.Context()); err != nil {
				t.Fatal(err)
			}
			if n := len(inbox(st)); n != left {
				t.Errorf("left %d want %d", n, left)
			}
		}
		if n := len(llm.RunCalls()); n != 2 {
			t.Errorf("empty inbox must not call the model: %d", n)
		}
	})

	t.Run("outage keeps events uncounted", func(t *testing.T) {
		t.Parallel()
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
				if err := a.digest.run(t.Context()); err == nil || errors.Is(err, errEvents) || !strings.Contains(err.Error(), c.want) {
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
	})

	t.Run("hung read is probed with fresh deadline", func(t *testing.T) {
		t.Parallel()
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
			if err := a.digest.run(t.Context()); !errors.Is(err, errEvents) || !errors.Is(err, context.DeadlineExceeded) {
				t.Errorf("err=%v", err)
			}
			if d := time.Since(start); d != stageTimeout {
				t.Errorf("took %s", d)
			}
			if got := inbox(st); got[0].Attempts != 1 {
				t.Errorf("inbox=%+v", got)
			}
		})
	})

	t.Run("shutdown is not counted", func(t *testing.T) {
		t.Parallel()
		ctx, cancel := context.WithCancel(t.Context())
		llm := &RunnerMock{RunFunc: func(ctx context.Context, _ claude.Request) (claude.Result, error) {
			cancel()
			return claude.Result{}, ctx.Err()
		}}
		a, st, _ := newAgent(t, llm)
		enqueue(t, a, event("1", "x"))
		if err := a.digest.run(ctx); err == nil || errors.Is(err, errEvents) {
			t.Errorf("err=%v", err)
		}
		if got := inbox(st); len(got) != 1 || got[0].Attempts != 0 {
			t.Errorf("inbox=%+v", got)
		}
		if o := outageOf(st); o != nil {
			t.Errorf("outage=%+v", o)
		}
	})

	t.Run("event is not blamed for its context", func(t *testing.T) {
		t.Parallel()
		a, st, chat := newAgent(t, poisoned(t, "haiku", "壊れた"))
		chat.BeforeFunc = contextOf("壊れた")
		enqueue(t, a, event("20", "x"))
		update(t, st, func(s *store.State) {
			s.Inbox[0].Attempts, s.Inbox[0].Blamed, s.Inbox[0].OthersPassed = 9, maxBlamed-1, true
		})
		if err := a.digest.run(t.Context()); err != nil || len(inbox(st)) != 0 || len(sent(chat)) != 0 {
			t.Errorf("err=%v inbox=%v sent=%q", err, inbox(st), sent(chat))
		}
	})

	t.Run("known bad events leave context only after failure", func(t *testing.T) {
		t.Parallel()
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
			if err := a.digest.run(t.Context()); err != nil {
				t.Fatal(err)
			}
			got := reqs(llm)
			if len(got) != c.calls || !strings.Contains(got[0].Prompt, "壊れた") || !strings.Contains(got[c.calls-2].Prompt, "ふつう") {
				t.Errorf("%s: %d calls", c.name, len(got))
			}
		}
	})

	t.Run("others must pass between failures", func(t *testing.T) {
		t.Parallel()
		llm := poisoned(t, "haiku", "壊れた")
		a, st, chat := newAgent(t, llm)
		enqueue(t, a, event("1", "壊れた"))
		update(t, st, func(s *store.State) { s.Inbox[0].Attempts, s.Inbox[0].OthersPassed = 1, true })
		for range maxBlamed {
			if err := a.digest.run(t.Context()); !errors.Is(err, errEvents) {
				t.Fatalf("err=%v", err)
			}
			a.digest.makeAllDue()
		}
		if len(inbox(st)) != 1 || len(sent(chat)) != 0 {
			t.Errorf("inbox=%v sent=%q", inbox(st), sent(chat))
		}
	})

	t.Run("chatter does not vouch for the reflector", func(t *testing.T) {
		t.Parallel()
		a, st, _ := newAgent(t, replies(structured(t, prompt.ReaderOutput{}), nil))
		enqueue(t, a, event("1", "x"), event("2", "雑談"))
		update(t, st, func(s *store.State) {
			s.Inbox[0].Attempts, s.Inbox[0].RetryAt = 1, time.Now().Add(time.Hour)
		})
		if err := a.digest.run(t.Context()); err != nil {
			t.Fatal(err)
		}
		if got := inbox(st); len(got) != 1 || got[0].OthersPassed {
			t.Errorf("inbox=%+v", got)
		}
	})

	t.Run("slow stages are not the events fault", func(t *testing.T) {
		t.Parallel()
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
			if err := a.digest.run(t.Context()); err != nil || len(inbox(st)) != 0 {
				t.Errorf("err=%v inbox=%v", err, inbox(st))
			}
		})
	})

	t.Run("retry does not restart narrowing", func(t *testing.T) {
		t.Parallel()
		a, st, _ := newAgent(t, poisoned(t, "haiku", "壊れた"))
		enqueue(t, a, event("1", "壊れた"))
		update(t, st, func(s *store.State) { s.Inbox[0].Attempts = 1 })
		a.digest.limit = 4
		if err := a.digest.run(t.Context()); !errors.Is(err, errEvents) || a.digest.limit != 4 {
			t.Errorf("err=%v limit=%d", err, a.digest.limit)
		}
	})

	t.Run("blame continues after restart", func(t *testing.T) {
		t.Parallel()
		now := time.Now()
		a, _, _ := newAgent(t, poisoned(t, "haiku", "壊れた"))
		a.now = func() time.Time { return now }
		enqueue(t, a, event("1", "壊れた"))
		fail := func() {
			t.Helper()
			if err := a.digest.run(t.Context()); !errors.Is(err, errEvents) {
				t.Fatalf("err=%v", err)
			}
		}
		fail()
		if !a.digest.shouldReflect() {
			t.Error("the first retry must be immediate")
		}
		fail()
		if a.digest.shouldReflect() {
			t.Error("later retries must wait")
		}
		for i := range maxBlamed - 1 {
			enqueue(t, a, event(strconv.Itoa(10+i), "x"))
			now = now.Add(a.cfg.Reflect.Quiet)
			if err := a.digest.run(t.Context()); err != nil {
				t.Fatal(err)
			}
			a.digest.makeAllDue()
			fail()
		}
		enqueue(t, a, event("20", "x"))
		now = now.Add(a.cfg.Reflect.Quiet)
		if err := a.digest.run(t.Context()); err != nil {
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
		a.digest.makeAllDue()
		fail()
		if len(inbox(reopened)) != 0 || len(sent(chat)) != 1 {
			t.Errorf("inbox=%v sent=%q", inbox(reopened), sent(chat))
		}
	})

	t.Run("event stays until notice is sent", func(t *testing.T) {
		t.Parallel()
		now := time.Now()
		a, st, chat := newAgent(t, poisoned(t, "haiku", "壊れた"))
		a.now = func() time.Time { return now }
		enqueue(t, a, event("1", "壊れた"))
		update(t, st, func(s *store.State) {
			s.Inbox[0].Attempts, s.Inbox[0].Blamed, s.Inbox[0].OthersPassed = 9, maxBlamed-1, true
		})
		closed := errors.New("DM closed")
		chat.SendFunc = func(context.Context, talk.Place, string, string) error { return closed }
		if err := a.digest.run(t.Context()); !errors.Is(err, closed) {
			t.Errorf("err=%v", err)
		}
		if n := len(inbox(st)); n != 1 {
			t.Fatalf("dropped silently: %d", n)
		}
		chat.SendFunc = newChat().SendFunc
		update(t, st, func(s *store.State) { s.Inbox[0].OthersPassed = true })
		now = now.Add(a.cfg.Reflect.MaxWait << maxBackoff)
		if err := a.digest.run(t.Context()); !errors.Is(err, errEvents) {
			t.Errorf("err=%v", err)
		}
		if n := len(inbox(st)); n != 0 {
			t.Errorf("left %d", n)
		}
	})

	t.Run("shows board and drops old items", func(t *testing.T) {
		t.Parallel()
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
			s.AddItem(store.Item{Title: titles[2]}, now.Add(-7*24*time.Hour-time.Minute)).Status = store.StatusDone
			s.AddItem(store.Item{Title: "片付け"}, now.Add(-7*24*time.Hour+time.Minute)).Status = store.StatusDone
		})
		enqueue(t, a, event("1", "x"))
		if err := a.digest.run(t.Context()); err != nil {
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
			if len(s.Items) != 3 {
				t.Errorf("items=%+v", s.Items)
			}
		})
	})

	t.Run("pass restores pace", func(t *testing.T) {
		t.Parallel()
		a, _, _ := newAgent(t, poisoned(t, "haiku"))
		a.digest.limit, a.digest.freshFails = 12, 2
		for _, want := range []int{24, 48, 50} {
			enqueue(t, a, event(strconv.Itoa(want), "x"))
			if err := a.digest.run(t.Context()); err != nil {
				t.Fatal(err)
			}
			if a.digest.limit != want || a.digest.freshFails != 0 {
				t.Errorf("limit=%d want %d freshFails=%d", a.digest.limit, want, a.digest.freshFails)
			}
		}
	})

	t.Run("retry interval doubles up to the cap", func(t *testing.T) {
		t.Parallel()
		now := time.Now().Round(0)
		a, st, _ := newAgent(t, poisoned(t, "haiku", "壊れた"))
		a.now = func() time.Time { return now }
		enqueue(t, a, event("1", "壊れた"))
		for i, times := range []int{0, 1, 2, 4, 8, 16, 32, 32} {
			if err := a.digest.run(t.Context()); !errors.Is(err, errEvents) {
				t.Fatalf("err=%v", err)
			}
			next := inbox(st)[0].RetryAt
			if got := next.Sub(now); got != time.Duration(times)*a.cfg.Reflect.MaxWait {
				t.Errorf("wait %d = %s", i, got)
			}
			now = next
		}
		if a.digest.freshFails != 1 {
			t.Errorf("retries must not count as fresh failures: %d", a.digest.freshFails)
		}
	})

	t.Run("skip remembers newest IDs", func(t *testing.T) {
		t.Parallel()
		a, st, chat := newAgent(t, poisoned(t, "haiku", "壊れた"))
		enqueue(t, a, event("1", "壊れた"))
		update(t, st, func(s *store.State) {
			s.Inbox[0].Attempts, s.Inbox[0].Blamed, s.Inbox[0].OthersPassed = 6, maxBlamed-1, true
			for i := range 150 {
				s.Skipped = append(s.Skipped, strconv.Itoa(1000+i))
			}
		})
		if err := a.digest.run(t.Context()); !errors.Is(err, errEvents) {
			t.Fatalf("err=%v", err)
		}
		st.View(func(s store.State) {
			if n := len(s.Skipped); n != 100 || s.Skipped[0] != "1051" || s.Skipped[n-1] != "1" {
				t.Errorf("skipped=%v", s.Skipped)
			}
		})
		if got := sent(chat); len(got) != 1 || !strings.HasPrefix(got[0], "7 回") {
			t.Errorf("sent=%q", got)
		}
	})

	t.Run("posts what it decided when stopped", func(t *testing.T) {
		t.Parallel()
		llm := &RunnerMock{RunFunc: func(_ context.Context, req claude.Request) (claude.Result, error) {
			if req.Model != "sonnet" {
				return structured(t, prompt.ReaderOutput{Events: []prompt.ReadEvent{{ID: "1", Relevant: true, Summary: "s"}}}), nil
			}
			return structured(t, prompt.ReflectorOutput{Ops: []prompt.Op{{Op: prompt.OpUpdate, ItemID: 1, Detail: "続き"}, {Op: prompt.OpAdd, Kind: store.KindInfo, Title: "b"}}}), nil
		}}
		ctx, a, st, _ := stoppedByPosts(t, llm)
		update(t, st, func(s *store.State) {
			s.AddItem(store.Item{Kind: store.KindInfo, Title: "a"}, a.now())
			s.Outage = &store.Outage{Since: a.now(), Notified: true}
		})
		enqueue(t, a, event("1", "x"))
		if err := a.digest.run(ctx); err != nil {
			t.Fatal(err)
		}
		if got := messageIDs(st); !slices.Equal(got, []string{"msg-a", "msg-b"}) {
			t.Errorf("message ids=%q", got)
		}
		if o := outageOf(st); o != nil {
			t.Errorf("the recovery must be told: %+v", o)
		}
	})

	t.Run("skip notice is sent when stopped", func(t *testing.T) {
		t.Parallel()
		ctx, a, st, _ := stoppedByPosts(t, poisoned(t, "haiku", "壊れた"))
		bad := event("1", "壊れた")
		bad.Attempts, bad.Blamed, bad.OthersPassed = maxBlamed, maxBlamed-1, true
		update(t, st, func(s *store.State) { s.Inbox = []store.Event{bad} })
		if err := a.digest.run(ctx); !errors.Is(err, errEvents) {
			t.Errorf("err=%v", err)
		}
		if got := inbox(st); len(got) != 0 {
			t.Errorf("inbox=%+v", got)
		}
	})

	t.Run("stop cuts model calls", func(t *testing.T) {
		t.Parallel()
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
			if err := a.digest.run(ctx); !errors.Is(err, context.DeadlineExceeded) {
				t.Errorf("err=%v", err)
			}
			if d := time.Since(start); d != time.Second {
				t.Errorf("took %s", d)
			}
		})
	})

	t.Run("stop cuts whichever call reflect waits for", func(t *testing.T) {
		t.Parallel()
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
				t.Parallel()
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
					err := a.digest.run(ctx)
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
	})
}

func Test_digest_contextFor(t *testing.T) {
	t.Parallel()
	t.Run("gives up on a stuck channel", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			a, _, chat := newAgent(t, &RunnerMock{})
			chat.BeforeFunc = func(ctx context.Context, _, _ string, _ int) ([]store.Event, error) {
				<-ctx.Done()
				return nil, ctx.Err()
			}
			start := time.Now()
			a.digest.contextFor(t.Context(), []store.Event{event("1", "x")})
			if took := time.Since(start); took != 30*time.Second {
				t.Errorf("took %s", took)
			}
		})
	})

	a, _, chat := newAgent(t, &RunnerMock{})
	chat.BeforeFunc = func(_ context.Context, ch, _ string, _ int) ([]store.Event, error) {
		if ch == "c1" {
			return nil, errors.New("no access")
		}
		return []store.Event{{ID: "0", ChannelID: ch}}, nil
	}
	other := store.Event{ID: "3", ChannelID: "c2"}
	got := a.digest.contextFor(t.Context(), []store.Event{event("1", "x"), event("2", "x"), other})
	if len(got) != 1 || got[0].ChannelID != "c2" {
		t.Errorf("context=%+v", got)
	}
	calls := chat.BeforeCalls()
	if len(calls) != 2 || calls[0].MessageID != "1" || calls[1].MessageID != "3" || calls[0].Limit != 5 {
		t.Errorf("calls=%+v", calls)
	}
}

func Test_digest_purpose(t *testing.T) {
	t.Parallel()
	a, _, _ := newAgent(t, &RunnerMock{})
	for _, c := range []struct{ given, want string }{{"", prompt.DefaultPurpose}, {" \n", prompt.DefaultPurpose}, {"目的", "目的"}} {
		a.cfg.Purpose = c.given
		if got := a.digest.purpose(); got != c.want {
			t.Errorf("%q: purpose=%q", c.given, got)
		}
	}
}

func Test_digest_keepsFailing(t *testing.T) {
	t.Parallel()
	var d digest
	for i := range 3 {
		if d.keepsFailing() {
			t.Fatalf("gave up after %d failures", i)
		}
		d.onFreshFail()
	}
	if !d.keepsFailing() {
		t.Error("still trying after 3 failures")
	}
}
