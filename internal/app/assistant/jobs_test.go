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

func startAgent(t *testing.T, a *Assistant) (stop func()) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { a.Run(ctx); close(done) }()
	return func() {
		cancel()
		<-done
	}
}

func Test_jobs_take(t *testing.T) {
	t.Parallel()
	channel := func(id string) lane { return lane{place: talk.Channel(id)} }
	ownerDM, guest, otherGuest := lane{place: talk.OwnerDM}, lane{place: talk.Guest("c", "98")}, lane{place: talk.Guest("c", "99")}
	for _, c := range []struct {
		name    string
		waiting []lane
		want    []lane
	}{
		{"one at a time in a place", []lane{channel("a"), channel("a"), channel("b")}, []lane{channel("a"), channel("b")}},
		{"up to the limit", []lane{channel("a"), {item: 1}, {item: 2}}, []lane{channel("a"), {item: 1}}},
		{"owners DM is not held back by the limit", []lane{channel("a"), channel("b"), channel("c"), ownerDM}, []lane{channel("a"), channel("b"), ownerDM}},
		{"guests run one at a time", []lane{guest, otherGuest, channel("a"), channel("b")}, []lane{guest, channel("a"), channel("b")}},
		{"people in one channel are apart", []lane{channel("a"), {place: talk.Member("a", "21")}}, []lane{channel("a"), {place: talk.Member("a", "21")}}},
	} {
		j := newJobs(2)
		for _, l := range c.waiting {
			j.add(job{lane: l})
		}
		var got []lane
		for next, ok := j.take(); ok; next, ok = j.take() {
			got = append(got, next.lane)
		}
		if !slices.Equal(got, c.want) {
			t.Errorf("%s: got %+v, want %+v", c.name, got, c.want)
		}
	}
}

func Test_jobs_giveRoomWhileAsking(t *testing.T) {
	t.Parallel()
	j := newJobs(1)
	first, second := lane{item: 1}, lane{item: 2}
	takes := func(want lane) {
		t.Helper()
		if got, _ := j.take(); got.lane != want {
			t.Errorf("took %+v, want %+v", got.lane, want)
		}
	}
	for _, l := range []lane{first, second, second, first} {
		j.add(job{lane: l})
	}
	takes(first)
	takes(lane{})
	answered, also := j.giveRoomWhileAsking(first), j.giveRoomWhileAsking(first)
	takes(second)
	answered()
	j.finish(second)
	takes(second)
	also()
	j.finish(second)
	takes(lane{})
	late := j.giveRoomWhileAsking(first)
	j.finish(first)
	takes(first)
	late()
	j.add(job{lane: second})
	takes(lane{})
	j.giveRoomWhileAsking(lane{item: 9})()
}

func TestAssistant_submit(t *testing.T) {
	t.Parallel()
	a, _, _ := newAgent(t, &RunnerMock{})
	ctx, stop := context.WithCancel(t.Context())
	accepted := a.submit(ctx, lane{item: 1}, func(context.Context) {})
	stop()
	if refused := !a.submit(ctx, lane{item: 2}, func(context.Context) {}); !accepted || !refused || waitingJobs(a) != 1 {
		t.Errorf("accepted=%v refused=%v waiting=%d", accepted, refused, waitingJobs(a))
	}
}

func TestAssistant_work(t *testing.T) {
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
			defer startAgent(t, a)()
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
				a.submit(t.Context(), lane{item: i + 1}, func(context.Context) {
					time.Sleep(time.Duration(i+1) * time.Second)
					ended <- i
				})
			}
			stop := startAgent(t, a)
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
			defer startAgent(t, a)()
			for i := range 5 {
				a.submit(t.Context(), lane{item: i + 1}, func(context.Context) { time.Sleep(time.Duration(i+1) * time.Second) })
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
