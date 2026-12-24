package agent

import (
	"context"
	"errors"
	"slices"
	"strings"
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
	relevant := readerOutput{Events: []readEvent{{ID: "1", Relevant: true, Summary: "s"}}}
	cases := []struct {
		name  string
		waits func(claude.Request) bool
		fails func(claude.Request) bool
		read  readerOutput
	}{
		{name: "context"},
		{name: "reader", waits: func(r claude.Request) bool { return r.Model == "haiku" }},
		{name: "reader probe", waits: isProbe, fails: func(r claude.Request) bool { return r.Model == "haiku" }},
		{name: "reflector", waits: func(r claude.Request) bool { return r.Model == "sonnet" }, read: relevant},
		{name: "reflector probe", waits: isProbe, fails: func(r claude.Request) bool { return r.Model == "sonnet" }, read: relevant},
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
					case c.fails != nil && c.fails(req):
						return claude.Result{}, errors.New("down")
					case req.Model == "sonnet":
						return structured(t, reflectorOutput{}), nil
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

func TestStopCutsModelChecksButShowsTheResult(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		llm := withModels()
		a, _, chat := newAgent(t, llm)
		p := shown(t, a, chat, "!model")
		llm.ModelsFunc = func(ctx context.Context, _ string) ([]claude.Model, error) {
			<-ctx.Done()
			return nil, ctx.Err()
		}
		llm.RunFunc = func(ctx context.Context, _ claude.Request) (claude.Result, error) {
			<-ctx.Done()
			return claude.Result{}, ctx.Err()
		}
		var results []string
		chat.PostPickerFunc = func(ctx context.Context, p Picker) error {
			results = append(results, p.Text)
			return ctx.Err()
		}
		chat.UpdatePickerFunc = func(ctx context.Context, _ string, p Picker) error {
			results = append(results, p.Result)
			return ctx.Err()
		}
		ctx, stop := context.WithCancel(t.Context())
		start := time.Now()
		if err := a.Pick(ctx, "card", p.Key, 1); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		stop()
		synctest.Wait()
		if err := a.Converse(ctx, dm("2", "!model")); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		if len(results) != 3 || !strings.Contains(results[1], "切り替えませんでした") || !strings.Contains(results[2], "取れませんでした") {
			t.Errorf("results=%q", results)
		}
		if d := time.Since(start); d != 0 {
			t.Errorf("took %s", d)
		}
		if got := sent(chat); len(got) != 0 {
			t.Errorf("sent=%q", got)
		}
	})
}

func TestRefusalsAreSentWhenStopped(t *testing.T) {
	a, _, chat := newAgent(t, &RunnerMock{})
	a.cfg.Discord.Guests = config.Guests{}
	var errs []error
	chat.SendFunc = func(ctx context.Context, _ Dest, _, _ string) error {
		errs = append(errs, ctx.Err())
		return nil
	}
	ctx, stop := context.WithCancel(t.Context())
	stop()
	if a.AdmitGuest(ctx, Msg{Dest: GuestDest("c9", "31"), ID: "1", Text: "調べて"}) {
		t.Error("admitted over the limit")
	}
	if err := a.Converse(ctx, Msg{Dest: MemberDest("c9", "21"), ID: "2", Text: "!reset"}); err != nil {
		t.Error(err)
	}
	if got := replied(chat); !slices.Equal(got, []string{"1: " + guestsBusy, "2: " + onlyOwnerCommands}) || !slices.Equal(errs, []error{nil, nil}) {
		t.Errorf("replied=%q errs=%v", got, errs)
	}
}
