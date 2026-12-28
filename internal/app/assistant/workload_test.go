package assistant

import (
	"context"
	"slices"
	"strconv"
	"testing"
	"testing/synctest"
	"time"

	"github.com/gopherconjp/assie/internal/adapter/claude"
	"github.com/gopherconjp/assie/internal/app/assistant/talk"
	"github.com/gopherconjp/assie/internal/app/store"
)

func Test_workload_submit(t *testing.T) {
	t.Parallel()
	a, _, _ := newAgent(t, &RunnerMock{})
	ctx, stop := context.WithCancel(t.Context())
	job := func(context.Context) {}
	accepted := a.work.submit(ctx, lane{item: 1}, job)
	stop()
	if refused := !a.work.submit(ctx, lane{item: 2}, job); !accepted || !refused || waitingJobs(a) != 1 {
		t.Errorf("accepted=%v refused=%v waiting=%d", accepted, refused, waitingJobs(a))
	}
	runJobs(a)
	if !leaving(a)() {
		t.Error("a refused job must not keep the agent")
	}
	if a.work.submit(t.Context(), lane{item: 3}, job) {
		t.Error("accepted after leaving")
	}
}

func Test_workload_run(t *testing.T) {
	t.Parallel()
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

	t.Run("a stop waits for every running work and starts no more", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			a, _, _ := newAgent(t, &RunnerMock{})
			ended := make(chan int, 10)
			for i := range 5 {
				a.work.submit(t.Context(), lane{item: i + 1}, func(context.Context) {
					time.Sleep(time.Duration(i+1) * time.Second)
					ended <- i
				})
			}
			stop := running(t.Context(), a)
			synctest.Wait()
			stop()
			if len(ended) != 3 || waitingJobs(a) != 2 {
				t.Errorf("ended=%d waiting=%d", len(ended), waitingJobs(a))
			}
		})
	})

	t.Run("leaves after every parallel work", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			a, _, _ := newAgent(t, &RunnerMock{})
			defer running(t.Context(), a)()
			for i := range 5 {
				a.work.submit(t.Context(), lane{item: i + 1}, func(context.Context) { time.Sleep(time.Duration(i+1) * time.Second) })
			}
			left, leave := context.WithCancel(t.Context())
			defer leave()
			a.LeaveWhenIdle(leave)
			time.Sleep(6 * time.Second)
			if left.Err() != nil {
				t.Error("left while the last work was running")
			}
			time.Sleep(2 * time.Second)
			if left.Err() == nil {
				t.Error("must leave after the last work")
			}
		})
	})
}
