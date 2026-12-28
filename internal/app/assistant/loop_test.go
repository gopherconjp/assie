package assistant

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/gopherconjp/assie/internal/adapter/claude"
	"github.com/gopherconjp/assie/internal/app/assistant/board"
	"github.com/gopherconjp/assie/internal/app/assistant/prompt"
	"github.com/gopherconjp/assie/internal/app/assistant/talk"
	"github.com/gopherconjp/assie/internal/app/assistant/workload"
	"github.com/gopherconjp/assie/internal/app/config"
	"github.com/gopherconjp/assie/internal/app/store"
)

func enqueue(t *testing.T, a *Assistant, evs ...store.Event) {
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

func running(ctx context.Context, a *Assistant) (stop func()) {
	ctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() { a.Run(ctx); close(done) }()
	return func() { cancel(); <-done }
}

func TestAssistant_Run(t *testing.T) {
	t.Parallel()
	t.Run("answers a guest while the owner's work runs", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			a, _, chat := newAgent(t, replies(claude.Result{Text: "ok"}, nil))
			stop := running(t.Context(), a)
			defer stop()
			release := make(chan struct{})
			defer close(release)
			a.work.Submit(t.Context(), workload.Lane{Item: 1}, func(context.Context) { <-release })
			say(t, a, fromGuest("m", "調べて"))
			synctest.Wait()
			if to := sentTo(chat); !slices.Equal(to, []string{"c9/m"}) {
				t.Errorf("answered %q", to)
			}
		})
	})

	t.Run("a long request holds back only its own talk", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			finish := make(chan struct{})
			llm := &RunnerMock{}
			a, st, chat := newAgent(t, llm)
			long := Msg{Place: talk.Channel("c9"), ID: "1", Text: "長い依頼"}
			llm.RunFunc = func(_ context.Context, req claude.Request) (claude.Result, error) {
				if req.Resume == "" && len(llm.RunCalls()) == 1 {
					<-finish
				}
				return claude.Result{Text: "答え", SessionID: "s" + strconv.Itoa(len(llm.RunCalls()))}, nil
			}
			defer running(t.Context(), a)()
			say(t, a, long)
			synctest.Wait()
			id := addOpenItem(t, st, store.Item{Kind: store.KindTask, Title: "x", Action: "y"})
			if err := a.Decide(t.Context(), id, board.Approve, ""); err != nil {
				t.Fatal(err)
			}
			say(t, a, Msg{Place: talk.Channel("c9"), ID: "2", Text: "続き"}, Msg{Place: talk.Channel("c9"), ID: "3", Text: "もう 1 つ"}, fromMember("4", "調べて"), dm("5", "状況は"))
			synctest.Wait()
			got := pluck(chat.SendCalls(), func(c ChatMockSendCall) string { return c.ReplyTo })
			slices.Sort(got)
			if !slices.Equal(got, []string{"4", "5", "m1"}) || itemOf(st, id).Status != store.StatusDone {
				t.Errorf("answered=%q item=%+v", got, itemOf(st, id))
			}
			if h := a.health(); h.Running != 1 || h.Waiting != 1 {
				t.Errorf("running=%d waiting=%d", h.Running, h.Waiting)
			}
			close(finish)
			synctest.Wait()
			if all := reqs(llm); len(all) != 5 || all[4].Resume == "" {
				t.Errorf("runs=%d last=%+v", len(all), all[len(all)-1])
			}
			if ids := replied(chat); ids[len(ids)-1] != "3: 答え" {
				t.Errorf("replied=%q", ids)
			}
		})
	})

	t.Run("reflects after quiet and waits after failure", func(t *testing.T) {
		t.Parallel()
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
	})

	t.Run("keeps board in sync and expires", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			a, st, chat := newAgent(t, &RunnerMock{})
			if a.cards.ExpireAfter != a.cfg.Board.ExpireAfter {
				t.Errorf("expire after %s", a.cards.ExpireAfter)
			}
			a.cards.ExpireAfter = 90 * time.Second
			a.cards.Apply(t.Context(), []prompt.Op{{Op: prompt.OpAdd, Kind: "task", Title: "x"}})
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
	})

	t.Run("works through jobs and routines", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			llm := replies(claude.Result{Text: "ok"}, nil)
			a, st, chat := newAgent(t, llm)
			a.routines.Fixed = []config.Routine{{Name: "mail", Every: time.Hour, Prompt: "p"}}
			stop := running(t.Context(), a)
			defer stop()
			if err := a.Converse(t.Context(), Msg{Place: talk.OwnerDM, ID: "m", Text: "調べて"}); err != nil {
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
			st.View(func(s store.State) {
				wallClock(t, s.AliveAt)
				wallClock(t, s.RoutineLast["every=1h0m0s mail"])
			})
		})
	})

	t.Run("sweep finishes when stopped", func(t *testing.T) {
		t.Parallel()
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
	})

	t.Run("running work is reported and nothing new is taken after stop", func(t *testing.T) {
		t.Parallel()
		cases := []struct {
			name  string
			start func(context.Context, *Assistant) error
			want  string
		}{
			{"conversation", func(ctx context.Context, a *Assistant) error { return a.Converse(ctx, dm("1", "直して")) }, "1: 済みました"},
			{"approved item", func(ctx context.Context, a *Assistant) error { return a.Decide(ctx, 1, board.Approve, "") }, "m1: 反映しました: 済みました"},
		}
		for _, c := range cases {
			t.Run(c.name, func(t *testing.T) {
				t.Parallel()
				synctest.Test(t, func(t *testing.T) {
					llm := &RunnerMock{}
					a, st, chat := newAgent(t, llm)
					for _, title := range []string{"a", "b"} {
						addOpenItem(t, st, store.Item{Kind: store.KindTask, Title: title})
					}
					chat.SendFunc = func(ctx context.Context, _ talk.Place, _, _ string) error { return ctx.Err() }
					ctx, stop := context.WithCancel(t.Context())
					llm.RunFunc = func(runCtx context.Context, _ claude.Request) (claude.Result, error) {
						stop()
						if err := a.Converse(ctx, Msg{Place: talk.Channel("c9"), ID: "2", Text: "止めたあとの依頼"}); err != nil {
							t.Error(err)
						}
						if err := a.Decide(ctx, 2, board.Approve, ""); err == nil {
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
					if n := len(llm.RunCalls()); n != 1 || waitingJobs(a) != 0 {
						t.Errorf("runs=%d jobs=%d", n, waitingJobs(a))
					}
					if it := itemOf(st, 2); it.Status != store.StatusOpen {
						t.Errorf("item=%+v", it)
					}
				})
			})
		}
	})
}

func TestAssistant_Reflect(t *testing.T) {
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
		if err := a.Reflect(context.Background()); err != nil {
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
			if len(s.Items) != 3 {
				t.Errorf("items=%+v", s.Items)
			}
		})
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
		if err := a.Reflect(ctx); err != nil {
			t.Fatal(err)
		}
		if got := messageIDs(st); !slices.Equal(got, []string{"msg-a", "msg-b"}) {
			t.Errorf("message ids=%q", got)
		}
		if o := savedState(t, a).Outage; o != nil {
			t.Errorf("the recovery must be told: %+v", o)
		}
	})
}

func TestAssistant_RequestReflect(t *testing.T) {
	t.Parallel()
	a, _, _ := newAgent(t, &RunnerMock{})
	enqueue(t, a, event("1", "x"))
	a.RequestReflect()
	if got := savedState(t, a).Inbox; len(got) != 1 || !got[0].EnqueuedAt.IsZero() {
		t.Errorf("a request must not wait for quiet: %+v", got)
	}
}

func TestAssistant_sweep(t *testing.T) {
	t.Parallel()
	t.Run("slow sweeps are spaced apart", func(t *testing.T) {
		t.Parallel()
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
			update(t, a.st, func(s *store.State) { s.AddItem(store.Item{Title: "x"}, a.now()) })
			stop := running(t.Context(), a)
			time.Sleep(2*(slow+sweepEvery) + time.Second)
			stop()
			if want := []time.Duration{0, slow + sweepEvery, 2 * (slow + sweepEvery)}; !slices.Equal(began, want) {
				t.Errorf("began=%v want %v", began, want)
			}
		})
	})

	t.Run("tells the recovery that was not told", func(t *testing.T) {
		t.Parallel()
		a, st, chat := newAgent(t, &RunnerMock{})
		update(t, st, func(s *store.State) {
			s.Outage = &store.Outage{Since: time.Now(), Notified: true, Until: time.Now()}
		})
		a.sweep(t.Context())
		if got := sent(chat); len(got) != 1 || savedState(t, a).Outage != nil {
			t.Errorf("sent=%q", got)
		}
	})

	t.Run("saves what could not be saved", func(t *testing.T) {
		t.Parallel()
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
	})
}
