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
	"github.com/gopherconjp/assie/internal/adapter/claude/prompt"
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
			if err := a.Decide(t.Context(), id, ActionApprove, ""); err != nil {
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
			a.cfg.Board.ExpireAfter = 90 * time.Second
			a.cards.addItem(prompt.Op{Kind: "task", Title: "x"})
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
			a, _, chat := newAgent(t, llm)
			a.routines.fixed = []config.Routine{{Name: "mail", Every: time.Hour, Prompt: "p"}}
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
		})
	})

	t.Run("poison event is skipped without holding others", func(t *testing.T) {
		t.Parallel()
		for model, bad := range map[string]string{"haiku": "壊れた", "sonnet": "要旨17"} {
			t.Run(model, func(t *testing.T) {
				t.Parallel()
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
			})
		}
	})

	t.Run("lone event survives long outage", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			start := time.Now()
			llm := &RunnerMock{RunFunc: func(context.Context, claude.Request) (claude.Result, error) {
				if time.Since(start) < 3*time.Hour {
					return claude.Result{}, errors.New("limit reached")
				}
				return structured(t, prompt.ReaderOutput{}), nil
			}}
			a, st, chat := newAgent(t, llm)
			enqueue(t, a, event("1", "x"))
			stop := running(t.Context(), a)
			defer stop()
			time.Sleep(3 * time.Hour)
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
	})

	t.Run("broken model does not burn calls", func(t *testing.T) {
		t.Parallel()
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
	})

	t.Run("nothing is skipped until another event passes", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			start := time.Now()
			llm := &RunnerMock{RunFunc: func(_ context.Context, req claude.Request) (claude.Result, error) {
				if !isProbe(req) && time.Since(start) < 7*time.Hour {
					return claude.Result{}, errors.New("connection reset")
				}
				return structured(t, prompt.ReaderOutput{}), nil
			}}
			a, st, chat := newAgent(t, llm)
			for i := 10; i < 18; i++ {
				enqueue(t, a, event(strconv.Itoa(i), "x"))
			}
			stop := running(t.Context(), a)
			defer stop()
			time.Sleep(6 * time.Hour)
			synctest.Wait()
			if got := inbox(st); len(got) != 8 || got[0].Attempts < maxBlamed {
				t.Fatalf("left %d: %+v", len(got), got)
			}
			time.Sleep(5 * time.Hour)
			synctest.Wait()
			if len(inbox(st)) != 0 || len(sent(chat)) != 0 {
				t.Errorf("inbox=%v sent=%q", inbox(st), sent(chat))
			}
		})
	})

	t.Run("one pass during outage drops nothing", func(t *testing.T) {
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
			for i := 10; i < 18; i++ {
				enqueue(t, a, event(strconv.Itoa(i), "x"))
			}
			stop := running(t.Context(), a)
			defer stop()
			time.Sleep(2 * time.Hour)
			enqueue(t, a, event("40", "たまたま"))
			time.Sleep(6 * time.Hour)
			synctest.Wait()
			if got := inbox(st); len(got) != 8 || len(sent(chat)) != 0 {
				t.Errorf("left %d sent=%d", len(got), len(sent(chat)))
			}
		})
	})

	t.Run("unknown context does not hold event", func(t *testing.T) {
		t.Parallel()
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
			{"approved item", func(ctx context.Context, a *Assistant) error { return a.Decide(ctx, 1, ActionApprove, "") }, "m1: 反映しました: 済みました"},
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

func TestAssistant_RequestReflect(t *testing.T) {
	t.Parallel()
	a, _, _ := newAgent(t, &RunnerMock{})
	enqueue(t, a, event("1", "x"))
	a.RequestReflect()
	if !a.digest.shouldReflect() {
		t.Error("a request must not wait for quiet")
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
			a.cards.addItem(prompt.Op{Kind: "task", Title: "x"})
			stop := running(t.Context(), a)
			time.Sleep(2*(slow+sweepEvery) + time.Second)
			stop()
			if want := []time.Duration{0, slow + sweepEvery, 2 * (slow + sweepEvery)}; !slices.Equal(began, want) {
				t.Errorf("began=%v want %v", began, want)
			}
		})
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
