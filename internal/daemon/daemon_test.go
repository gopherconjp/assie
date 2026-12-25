package daemon

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/gopherconjp/assie/internal/agent"
	"github.com/gopherconjp/assie/internal/supervisor"
)

func TestSecondDaemonLeavesTheFirstAlone(t *testing.T) {
	t.Parallel()
	e := newDaemonEnv(t)
	first := e.startReady(t)
	second := e.launch(t)
	second.waitFailed(t)
	if out := second.stderr.String(); !strings.Contains(out, "すでに動いています") || !strings.Contains(out, e.state) {
		t.Errorf("second daemon said %q", out)
	}
	if !e.serving(t) {
		t.Error("first daemon is unreachable after the second one")
	}
	first.stop(t, syscall.SIGTERM)
}

func TestDaemonRestarts(t *testing.T) {
	t.Parallel()
	for _, sig := range []syscall.Signal{syscall.SIGKILL, syscall.SIGTERM} {
		t.Run(sig.String(), func(t *testing.T) {
			t.Parallel()
			e := newDaemonEnv(t)
			for range 3 {
				e.startReady(t).stop(t, sig)
			}
		})
	}
}

func TestWorkerDoesNotOutliveItsParent(t *testing.T) {
	t.Parallel()
	e := newDaemonEnv(t)
	prompts, _ := e.blockingClaude(t)
	d := e.startReady(t)
	eventually(t, "the job starts", func() bool { return strings.Contains(prompts(), firstDM) })
	d.stop(t, syscall.SIGKILL)
	eventually(t, "the worker stops", func() bool {
		_, serving := e.deployStatus()
		return !serving
	})
}

func TestDaemonRecordsHowLongItWasStopped(t *testing.T) {
	t.Parallel()
	e := newDaemonEnv(t)
	from := time.Now().Add(-time.Hour).UTC().Truncate(time.Second)
	e.writeState(t, `{"alive_at":"`+from.Format(time.RFC3339)+`"}`)
	for range 2 {
		e.startReady(t).stop(t, syscall.SIGTERM)
	}
	s := e.saved(t)
	if len(s.Gaps) != 1 || !s.Gaps[0].From.Equal(from) || time.Since(s.Gaps[0].Until) > time.Minute || s.AliveAt.Before(s.Gaps[0].Until) {
		t.Errorf("alive=%v gaps=%+v", s.AliveAt, s.Gaps)
	}
}

func TestGapIsMeasuredFromTheKeptState(t *testing.T) {
	t.Parallel()
	e := newDaemonEnv(t)
	from := time.Now().Add(-time.Hour).UTC().Truncate(time.Second)
	path := e.writeState(t, `{"items":"broken","alive_at":"`+time.Now().UTC().Format(time.RFC3339)+`"}`)
	if err := os.WriteFile(path+".previous", []byte(`{"alive_at":"`+from.Format(time.RFC3339)+`"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	e.startReady(t).stop(t, syscall.SIGTERM)
	if got := e.saved(t).Gaps; len(got) != 1 || !got[0].From.Equal(from) {
		t.Errorf("gaps=%v", got)
	}
}

func TestDaemonStartsFromTheKeptStateWhenTheLatestIsUnreadable(t *testing.T) {
	t.Parallel()
	e := newDaemonEnv(t)
	path := e.writeState(t, `{"items":"broken"}`)
	if err := os.WriteFile(path+".previous", []byte(waitingItem()), 0o600); err != nil {
		t.Fatal(err)
	}
	d := e.startReady(t)
	if got := e.ask(t, agent.QueryBoard); !strings.Contains(got, `"id": 1`) {
		t.Errorf("board=%s", got)
	}
	if s, ok := e.deployStatus(); !ok || s.State != supervisor.Failed || !strings.Contains(s.Error, "控えに戻しました") {
		t.Errorf("deploy=%+v", s)
	}
	if _, err := os.Stat(path + ".previous"); !os.IsNotExist(err) {
		t.Errorf("the copy is left behind: %v", err)
	}
	d.stop(t, syscall.SIGTERM)
}

func TestDeploySwapsAfterTheWorkEnds(t *testing.T) {
	t.Parallel()
	e := newDaemonEnv(t)
	prompts, finish := e.blockingClaude(t)
	d := e.startReady(t)
	eventually(t, "the job starts", func() bool { return strings.Contains(prompts(), firstDM) })
	before := e.saved(t).AliveAt
	e.ask(t, agent.QueryDeploy)
	eventually(t, "the new version waits", func() bool {
		s, ok := e.deployStatus()
		return ok && s.State == supervisor.Waiting
	})
	time.Sleep(300 * time.Millisecond)
	if got := e.saved(t).AliveAt; before.IsZero() || !got.Equal(before) {
		t.Errorf("alive_at moved from %v to %v while the new version waits", before, got)
	}
	if n := strings.Count(prompts(), firstDM); n != 1 {
		t.Errorf("the new version worked while it waits: %d", n)
	}
	finish()
	eventually(t, "the swap is over", func() bool {
		s, ok := e.deployStatus()
		return ok && s == supervisor.Deploy{} && e.saved(t).AliveAt.After(before)
	})
	if got := e.saved(t).Gaps; len(got) != 0 {
		t.Errorf("the swap was recorded as a gap: %v", got)
	}
	if got, want := e.ask(t, agent.QueryStatus), `"supervisor_version": "`+agent.Version()+`"`; !strings.Contains(got, want) {
		t.Errorf("no %s in %s", want, got)
	}
	d.stop(t, syscall.SIGTERM)
}

func TestDeployKeepsTheOldVersionWhenTheNewOneCannotPrepare(t *testing.T) {
	t.Parallel()
	e := newDaemonEnv(t)
	d := e.startReady(t)
	if err := os.WriteFile(e.config, []byte("discord: {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	e.ask(t, agent.QueryDeploy)
	e.waitDeployFailed(t, "guild_id")
	d.stop(t, syscall.SIGTERM)
}

func TestDeployRestartsTheOldVersionWhenTheNewOneFailsAtStart(t *testing.T) {
	t.Parallel()
	e := newDaemonEnv(t)
	body, err := os.ReadFile(os.Args[0])
	if err != nil {
		t.Fatal(err)
	}
	e.bin = filepath.Join(e.home, "assie")
	writeExecutable(t, e.bin, body)
	d := e.startReady(t)
	writeExecutable(t, e.bin, []byte("#!/bin/sh\necho '{\"type\":\"ready\"}'\nread line\necho '{\"type\":\"failed\",\"error\":\"broken\"}'\nexit 1\n"))
	e.ask(t, agent.QueryDeploy)
	e.waitDeployFailed(t, "broken")
	d.stop(t, syscall.SIGTERM)
}

func TestSwapThatFailsIsShorterThanTheShortestGap(t *testing.T) {
	t.Parallel()
	const shortest = 5 * time.Minute
	l := supervisor.DefaultLimits
	if down := l.Leave + l.Start + l.Settle; down >= shortest {
		t.Errorf("a failed swap may take %s and run after_gap routines", down)
	}
}
