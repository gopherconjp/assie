package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"strconv"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/gopherconjp/assie/internal/claude"
	"github.com/gopherconjp/assie/internal/config"
	"github.com/gopherconjp/assie/internal/prompt"
	"github.com/gopherconjp/assie/internal/store"
	"github.com/gopherconjp/assie/internal/supervisor"
)

func leaving(a *Agent) func() bool {
	left := false
	a.LeaveWhenIdle(func() { left = true })
	return func() bool { return left }
}

func TestLeavesAtOnceWhenIdle(t *testing.T) {
	a, _, _ := newAgent(t, &RunnerMock{})
	if !leaving(a)() {
		t.Error("an idle agent must leave at once")
	}
	if a.Accept() {
		t.Error("nothing may be accepted after leaving")
	}
	if a.submit(t.Context(), a.jobs, func(context.Context) {}) || len(a.jobs) != 0 {
		t.Error("nothing may be queued after leaving")
	}
	a.Go(func() { t.Error("nothing may start after leaving") })
	time.Sleep(10 * time.Millisecond)
}

func TestLeavesAfterEverythingAccepted(t *testing.T) {
	a, _, chat := newAgent(t, replies(claude.Result{Text: "ok"}, nil))
	say(t, a, dm("1", "a"))
	left := leaving(a)
	if left() || !a.Accept() {
		t.Fatal("a queued request must keep the agent, and requests must still be accepted")
	}
	say(t, a, Msg{Dest: ChannelDest("c"), ID: "2", Text: "b"})
	a.Release()
	runJobs(a)
	if !left() || len(sent(chat)) != 2 {
		t.Errorf("left=%v sent=%q", left(), sent(chat))
	}
}

func TestStaysWhenLeavingIsCalledOff(t *testing.T) {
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

func TestBackgroundWorkKeepsTheAgentOnlyUntilItEnds(t *testing.T) {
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

func TestDMHandedToTheRunningWorkKeepsTheAgent(t *testing.T) {
	var left func() bool
	stays := func(when string) {
		t.Helper()
		if left() {
			t.Errorf("left %s", when)
		}
	}
	a, _, chat, _ := working(t, func(a *Agent, l *claude.Live) (string, error) {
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
	}, func(*Agent, *claude.Live) (string, error) {
		stays("before the DM queued again was answered")
		return "答え", nil
	})
	talk(t, a, dm("1", "直して"))
	if got := replied(chat); !left() || len(got) == 0 || got[len(got)-1] != "3: 答え" {
		t.Errorf("left=%v replied=%q", left(), got)
	}
}

func TestRunningWorkKeepsTheAgent(t *testing.T) {
	for name, setup := range map[string]func(*testing.T, *Agent){
		"routine": func(_ *testing.T, a *Agent) {
			a.cfg.Routines = []config.Routine{{Name: "monitor", Every: time.Hour, Prompt: "p"}}
		},
		"reflect": func(t *testing.T, a *Agent) { enqueue(t, a, event("1", "x")) },
	} {
		t.Run(name, func(t *testing.T) {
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
}

func TestEachDMIsTakenOnce(t *testing.T) {
	a, _, _ := newAgent(t, &RunnerMock{})
	for _, latest := range []string{"100", "300"} {
		if err := a.StartDMs("dm", latest); err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range []struct {
		id   string
		want bool
	}{{"99", false}, {"100", false}, {"200", true}, {"200", false}, {"1000", true}} {
		if got := a.TakeDM(c.id); got != c.want {
			t.Errorf("TakeDM(%s)=%v", c.id, got)
		}
	}
	if got := savedState(t, a).DMCursor; got != "1000" {
		t.Errorf("cursor=%s", got)
	}
	if a.LastSeen() != "" {
		t.Error("the DM cursor must not move the start of channels")
	}
}

func TestAnotherDMStartsFromItsLatest(t *testing.T) {
	a, _, _ := newAgent(t, &RunnerMock{})
	for _, start := range [][2]string{{"old", "100"}, {"new", "200"}} {
		if err := a.StartDMs(start[0], start[1]); err != nil {
			t.Fatal(err)
		}
	}
	if a.TakeDM("150") {
		t.Error("a DM sent before the owner changed must not run")
	}
}

func TestStaysUntilTheStateIsSaved(t *testing.T) {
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
}

func TestRequestedReflectSurvivesTheDeploy(t *testing.T) {
	a, st, _ := newAgent(t, &RunnerMock{})
	enqueue(t, a, event("1", "x"))
	a.RequestReflect()
	if evs := inbox(st); len(evs) != 1 || !evs[0].EnqueuedAt.IsZero() {
		t.Errorf("inbox=%+v", evs)
	}
}

func TestDeployGoesToTheSupervisor(t *testing.T) {
	a, _, _ := newAgent(t, replies(claude.Result{}, nil))
	if _, err := a.answer(t.Context(), Query{Name: QueryDeploy}); err == nil {
		t.Error("without a supervisor the request must fail")
	}
	in, parent := io.Pipe()
	var out bytes.Buffer
	link, _ := supervisor.Connect(t.Context(), in, &out)
	a.RunUnder(link, "/copy/assie")
	if got := ask(t, a, Query{Name: QueryDeploy}); got != deployAccepted || out.String() != "{\"type\":\"deploy\"}\n" {
		t.Errorf("answered %q, said %q", got, out.String())
	}
	if got := ask(t, a, Query{Name: QueryStatus}); strings.Contains(got, `"deploy"`) {
		t.Errorf("status=%s", got)
	}
	if _, err := io.WriteString(parent, `{"type":"deploy","deploy":{"state":"waiting","version":"v2","at":"2026-12-23T00:00:00.5Z"}}`+"\n"); err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(5 * time.Second); link.Deploy() == nil && time.Now().Before(deadline); {
		time.Sleep(time.Millisecond)
	}
	var status struct{ Deploy supervisor.Deploy }
	if err := json.Unmarshal([]byte(ask(t, a, Query{Name: QueryStatus})), &status); err != nil {
		t.Fatal(err)
	}
	if d := status.Deploy; d.State != supervisor.Waiting || d.Version != "v2" || d.At.Nanosecond() != 0 {
		t.Errorf("deploy=%+v", d)
	}
	_ = parent.Close()
	if _, err := a.runAgent(t.Context(), "p", ""); err != nil {
		t.Fatal(err)
	}
	req := reqs(a.llm.(*RunnerMock))[0]
	if !strings.Contains(req.MCPConfig, "/copy/assie") || strings.Contains(req.AppendSystem, "/copy/assie") {
		t.Errorf("the permission prompt runs from the copy, and the commands do not: %s", req.MCPConfig)
	}
}

func TestTakeRemembersTheLatestAcrossVersions(t *testing.T) {
	dir := t.TempDir()
	open := func() *Agent {
		t.Helper()
		st, err := store.Open(dir)
		if err != nil {
			t.Fatal(err)
		}
		return New(&config.Config{StateDir: dir}, st, nil, nil, "", slog.New(slog.DiscardHandler))
	}
	a := open()
	for i := range keepTaken + 1 {
		if id := strconv.Itoa(i); !a.Take(id) || a.Take(id) {
			t.Fatalf("%s must be taken once", id)
		}
	}
	next := open()
	if next.Take(strconv.Itoa(keepTaken)) || next.Take("1") || !next.Take("0") {
		t.Error("the next version must know the latest ones")
	}
}
