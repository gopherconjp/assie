package agent

import (
	"context"
	"errors"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/gopherconjp/assie/internal/claude"
	"github.com/gopherconjp/assie/internal/config"
	"github.com/gopherconjp/assie/internal/store"
)

func stoppedByPosts(t *testing.T, llm claude.Runner) (context.Context, *Agent, *store.Store, *ChatMock) {
	t.Helper()
	a, st, chat := newAgent(t, llm)
	ctx, stop := context.WithCancel(t.Context())
	post := func(ctx context.Context) error { stop(); return ctx.Err() }
	chat.PostItemFunc = func(ctx context.Context, it store.Item) (string, error) { return "msg-" + it.Title, post(ctx) }
	chat.UpdateItemFunc = func(ctx context.Context, _ store.Item) error { return post(ctx) }
	chat.PostQuestionFunc = func(ctx context.Context, _ store.Question) (string, error) { return "question", post(ctx) }
	chat.SendFunc = func(ctx context.Context, _ Dest, _, _ string) error { return post(ctx) }
	return ctx, a, st, chat
}

func messageIDs(st *store.Store) []string {
	var out []string
	st.View(func(s store.State) {
		for _, it := range s.Items {
			out = append(out, it.MessageID)
		}
	})
	return out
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
			return structured(t, readerOutput{Events: []readEvent{{ID: "1", Relevant: true, Summary: "s"}}}), nil
		}
		return structured(t, reflectorOutput{Ops: []op{
			{Op: opUpdate, ItemID: 1, Detail: "続き"},
			{Op: opAdd, Kind: store.KindInfo, Title: "b"},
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

func TestOutageNoticeIsSentWhenStopped(t *testing.T) {
	ctx, a, st, _ := stoppedByPosts(t, replies(claude.Result{}, errors.New("down")))
	long := a.now().Add(-2 * outageNotifyAfter)
	update(t, st, func(s *store.State) {
		s.Outage = &store.Outage{Since: long, Last: a.now(), Failures: outageMinFailures}
	})
	enqueue(t, a, event("1", "x"))
	if err := a.Reflect(ctx); err == nil {
		t.Fatal("want error")
	}
	if o := outageOf(st); o == nil || !o.Notified {
		t.Errorf("outage=%+v", o)
	}
}

func TestReflectorOutageNoticeIsSentWhenStopped(t *testing.T) {
	ctx, a, st, _ := stoppedByPosts(t, stages(t, readerOutput{}, func() error { return errors.New("down") }))
	last := a.now().Add(-a.cfg.Reflect.MaxWait)
	update(t, st, func(s *store.State) {
		s.Outage = &store.Outage{Since: a.now().Add(-2 * outageNotifyAfter), Last: last, Failures: outageMinFailures, Reflector: true}
	})
	enqueue(t, a, event("1", "x"))
	if err := a.Reflect(ctx); err != nil {
		t.Fatal(err)
	}
	if o := outageOf(st); o == nil || !o.Notified {
		t.Errorf("outage=%+v", o)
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

func TestDecisionIsShownWhenStopped(t *testing.T) {
	ctx, a, st, _ := stoppedByPosts(t, &RunnerMock{})
	id := addOpenItem(t, st, store.Item{Kind: store.KindInfo, Title: "a"})
	if err := a.Decide(ctx, id, ActionAck, ""); err != nil {
		t.Fatal(err)
	}
	if it := itemOf(st, id); it.SyncedAt.Before(it.UpdatedAt) {
		t.Errorf("item=%+v", it)
	}
}

func TestQuestionFromAgentIsPostedWhenStopped(t *testing.T) {
	ctx, a, _, _ := stoppedByPosts(t, &RunnerMock{})
	if _, err := a.answer(ctx, in(a.turns.begin(inDM, ""), releaseQuery())); err != nil {
		t.Error(err)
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
