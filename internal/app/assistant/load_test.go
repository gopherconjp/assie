package assistant

import (
	"context"
	"errors"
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

func leaving(a *Assistant) func() bool {
	left := false
	a.LeaveWhenIdle(func() { left = true })
	return func() bool { return left }
}

func TestAssistant_LeaveWhenIdle(t *testing.T) {
	t.Parallel()
	t.Run("leaves at once when idle", func(t *testing.T) {
		t.Parallel()
		a, _, _ := newAgent(t, &RunnerMock{})
		if !leaving(a)() {
			t.Error("an idle agent must leave at once")
		}
		if a.Accept() {
			t.Error("nothing may be accepted after leaving")
		}
		if a.work.Submit(t.Context(), workload.Lane{Place: talk.OwnerDM}, func(context.Context) {}) || waitingJobs(a) != 0 {
			t.Error("nothing may be queued after leaving")
		}
		a.Go(func() { t.Error("nothing may start after leaving") })
		time.Sleep(10 * time.Millisecond)
	})

	t.Run("leaves after everything accepted", func(t *testing.T) {
		t.Parallel()
		a, _, chat := newAgent(t, replies(claude.Result{Text: "ok"}, nil))
		say(t, a, dm("1", "a"))
		left := leaving(a)
		if left() || !a.Accept() {
			t.Fatal("a queued request must keep the agent, and requests must still be accepted")
		}
		say(t, a, Msg{Place: talk.Channel("c"), ID: "2", Text: "b"})
		a.Release()
		runJobs(a)
		if !left() || len(sent(chat)) != 2 {
			t.Errorf("left=%v sent=%q", left(), sent(chat))
		}
	})

	t.Run("DM handed to the running work keeps the agent", func(t *testing.T) {
		t.Parallel()
		var left func() bool
		stays := func(when string) {
			t.Helper()
			if left() {
				t.Errorf("left %s", when)
			}
		}
		a, _, chat, _ := working(t, func(a *Assistant, l *claude.Live) (string, error) {
			left = leaving(a)
			say(t, a, dm("2", "渡る"))
			l.OnTaken("2")
			stays("while the work has a DM")
			if _, err := finishWith(l, "直しました。", true); err != nil {
				return "", err
			}
			say(t, a, dm("3", "渡らない"))
			stays("before the next answer of the same run")
			return "", errors.New("crashed")
		}, func(*Assistant, *claude.Live) (string, error) {
			stays("before the DM queued again was answered")
			return "答え", nil
		})
		converse(t, a, dm("1", "直して"))
		if got := replied(chat); !left() || len(got) == 0 || got[len(got)-1] != "3: 答え" {
			t.Errorf("left=%v replied=%q", left(), got)
		}
	})

	t.Run("running work keeps the agent", func(t *testing.T) {
		t.Parallel()
		for name, setup := range map[string]func(*testing.T, *Assistant){
			"routine": func(_ *testing.T, a *Assistant) {
				a.routines.fixed = []config.Routine{{Name: "monitor", Every: time.Hour, Prompt: "p"}}
			},
			"reflect": func(t *testing.T, a *Assistant) {
				t.Helper()
				enqueue(t, a, event("1", "x"))
			},
		} {
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				synctest.Test(t, func(t *testing.T) {
					var runErr error
					llm := &RunnerMock{RunFunc: func(ctx context.Context, req claude.Request) (claude.Result, error) {
						time.Sleep(30 * time.Second)
						runErr = errors.Join(runErr, ctx.Err())
						if req.NoTools {
							return structured(t, prompt.ReaderOutput{}), nil
						}
						return claude.Result{Text: "見ました"}, nil
					}}
					a, _, _ := newAgent(t, llm)
					setup(t, a)
					ctx, stop := context.WithCancel(t.Context())
					defer stop()
					done := make(chan struct{})
					go func() { a.Run(ctx); close(done) }()
					for len(llm.RunCalls()) == 0 {
						time.Sleep(time.Second)
					}
					a.LeaveWhenIdle(stop)
					synctest.Wait()
					if ctx.Err() != nil {
						t.Error("left while the work was running")
					}
					<-done
					if runErr != nil {
						t.Errorf("the work was cut: %v", runErr)
					}
				})
			})
		}
	})

	t.Run("stays until the state is saved", func(t *testing.T) {
		t.Parallel()
		a, st, _ := newAgent(t, &RunnerMock{})
		unblock := blockSaves(t, a)
		_ = st.Update(func(s *store.State) bool { s.DMCursor = "1"; return true })
		left := leaving(a)
		if left() || !a.Accept() {
			t.Fatal("left with unsaved state")
		}
		unblock()
		a.Release()
		if !left() {
			t.Error("must leave once the state is saved")
		}
	})
}

func TestAssistant_Stay(t *testing.T) {
	t.Parallel()
	a, _, _ := newAgent(t, &RunnerMock{})
	if !a.Accept() {
		t.Fatal("must accept")
	}
	left := leaving(a)
	a.Stay()
	a.Release()
	if left() || !a.Accept() {
		t.Fatal("must keep accepting requests after the work")
	}
	left = leaving(a)
	a.Release()
	if !left() {
		t.Error("must leave when asked again")
	}
	a.Stay()
	if a.Accept() {
		t.Error("nothing may be accepted after leaving")
	}
}

func TestAssistant_Go(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		a, _, _ := newAgent(t, &RunnerMock{})
		end := make(chan struct{})
		a.Go(func() { <-end })
		left := leaving(a)
		if left() {
			t.Error("left while the work was running")
		}
		close(end)
		synctest.Wait()
		if !left() {
			t.Error("did not leave after the work")
		}
	})
}
