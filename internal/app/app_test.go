package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/gopherconjp/assie/internal/adapter/discord"
	"github.com/gopherconjp/assie/internal/app/assistant"
	"github.com/gopherconjp/assie/internal/app/assistant/query"
	"github.com/gopherconjp/assie/internal/app/assistant/talk"
	"github.com/gopherconjp/assie/internal/app/config"
	"github.com/gopherconjp/assie/internal/app/handover"
)

const asDaemonEnv = "ASSIE_TEST_DAEMON"

func TestMain(m *testing.M) {
	if os.Getenv(asDaemonEnv) == "" {
		os.Exit(runIsolated(m))
	}
	if err := runAsDaemon(os.Args[1], os.Args[2:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func runIsolated(m *testing.M) int {
	home, err := os.MkdirTemp("", "assie-home")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	defer func() { _ = os.RemoveAll(home) }()
	for k, v := range map[string]string{"HOME": home, "XDG_CONFIG_HOME": filepath.Join(home, ".config"), config.StateDirEnv: filepath.Join(home, "state")} {
		if err := os.Setenv(k, v); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
	}
	return m.Run()
}

func runAsDaemon(command string, args []string) error {
	var opts WorkerOptions
	flags := flag.NewFlagSet(command, flag.ExitOnError)
	opts.Bind(flags)
	if err := flags.Parse(args); err != nil {
		return fmt.Errorf("parse the flags: %w", err)
	}
	if command != WorkerCommand {
		return Run(context.Background(), opts.Config, false)
	}
	bot := newGatewayMock()
	bot.StartFunc = func(ctx context.Context, _ discord.Inbox, owner discord.OwnerActions) error {
		return owner.Converse(ctx, assistant.Msg{Place: talk.OwnerDM, ID: "50", Text: firstDM})
	}
	return runWorker(context.Background(), opts, connectTo(bot))
}

func (e *daemonEnv) launch(t *testing.T) *process {
	t.Helper()
	d := &process{cmd: exec.CommandContext(t.Context(), e.bin, "daemon", "--config", e.config), done: make(chan error, 1)}
	d.cmd.Env = append(os.Environ(),
		"HOME="+e.home, "XDG_CONFIG_HOME="+e.home, config.StateDirEnv+"="+e.state,
		"DISCORD_TOKEN=dummy", asDaemonEnv+"=1", "GORACE=atexit_sleep_ms=0")
	d.cmd.Stderr = &d.stderr
	if err := d.cmd.Start(); err != nil {
		t.Fatal(err)
	}
	go func() { d.done <- d.cmd.Wait() }()
	return d
}

func (e *daemonEnv) startReady(t *testing.T) *process {
	t.Helper()
	d := e.launch(t)
	deadline := time.After(30 * time.Second)
	for {
		select {
		case err := <-d.done:
			t.Fatalf("daemon exited before serving: %v\n%s", err, d.stderr.String())
		case <-deadline:
			t.Fatal("daemon did not start serving")
		case <-time.After(50 * time.Millisecond):
		}
		if e.serving(t) {
			return d
		}
	}
}

func (e *daemonEnv) serving(t *testing.T) bool {
	t.Helper()
	paths := e.paths()
	for _, path := range []string{paths.FetchSocket(), paths.PermissionSocket()} {
		if _, err := os.Stat(path); err != nil {
			return false
		}
	}
	return query.Send(t.Context(), paths.QuerySocket(), query.Query{Name: query.Status}, io.Discard) == nil
}

func (e *daemonEnv) ask(t *testing.T, name string) string {
	t.Helper()
	var out bytes.Buffer
	if err := query.Send(t.Context(), e.paths().QuerySocket(), query.Query{Name: name}, &out); err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	return out.String()
}

func (e *daemonEnv) deployStatus() (handover.Status, bool) {
	var out bytes.Buffer
	if err := query.Send(context.Background(), e.paths().QuerySocket(), query.Query{Name: query.Status}, &out); err != nil {
		return handover.Status{}, false
	}
	var s struct {
		Deploy handover.Status `json:"deploy"`
	}
	return s.Deploy, json.Unmarshal(out.Bytes(), &s) == nil
}

func (e *daemonEnv) waitDeployFailed(t *testing.T, reason string) {
	t.Helper()
	eventually(t, "the failure is shown", func() bool {
		s, ok := e.deployStatus()
		return ok && s.State == handover.Failed && strings.Contains(s.Error, reason)
	})
}

type process struct {
	cmd    *exec.Cmd
	stderr bytes.Buffer
	done   chan error
}

func (d *process) stop(t *testing.T, sig os.Signal) {
	t.Helper()
	if err := d.cmd.Process.Signal(sig); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-d.done:
		if sig == syscall.SIGTERM && err != nil {
			t.Errorf("daemon stopped with %v\n%s", err, d.stderr.String())
		}
	case <-time.After(10 * time.Second):
		t.Fatalf("daemon did not stop on %v", sig)
	}
}

func (d *process) waitFailed(t *testing.T) {
	t.Helper()
	select {
	case err := <-d.done:
		if exit, ok := errors.AsType[*exec.ExitError](err); !ok || exit.ExitCode() != 1 {
			t.Errorf("daemon exited with %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("daemon kept running")
	}
}

func waitingItem() string {
	now := time.Now().Format(time.RFC3339)
	return `{"items":[{"id":1,"kind":"task","title":"t","status":"open","message_id":"100","created_at":"` + now + `","updated_at":"` + now + `"}],"next_item_id":1}`
}

func TestRun(t *testing.T) {
	t.Parallel()
	t.Run("second daemon leaves the first alone", func(t *testing.T) {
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
	})

	t.Run("daemon restarts", func(t *testing.T) {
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
	})

	t.Run("worker does not outlive its parent", func(t *testing.T) {
		t.Parallel()
		e := newDaemonEnv(t)
		prompts, _ := e.blockingClaude(t)
		d := e.startReady(t)
		waitJob(t, prompts)
		d.stop(t, syscall.SIGKILL)
		eventually(t, "the worker stops", func() bool {
			_, serving := e.deployStatus()
			return !serving
		})
	})

	t.Run("daemon records how long it was stopped", func(t *testing.T) {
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
	})

	t.Run("gap is measured from the kept state", func(t *testing.T) {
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
	})

	t.Run("daemon starts from the kept state when the latest is unreadable", func(t *testing.T) {
		t.Parallel()
		e := newDaemonEnv(t)
		path := e.writeState(t, `{"items":"broken"}`)
		if err := os.WriteFile(path+".previous", []byte(waitingItem()), 0o600); err != nil {
			t.Fatal(err)
		}
		d := e.startReady(t)
		if got := e.ask(t, query.Board); !strings.Contains(got, `"id": 1`) {
			t.Errorf("board=%s", got)
		}
		if s, ok := e.deployStatus(); !ok || s.State != handover.Failed || !strings.Contains(s.Error, "控えに戻しました") {
			t.Errorf("deploy=%+v", s)
		}
		if _, err := os.Stat(path + ".previous"); !os.IsNotExist(err) {
			t.Errorf("the copy is left behind: %v", err)
		}
		d.stop(t, syscall.SIGTERM)
	})

	t.Run("deploy swaps after the work ends", func(t *testing.T) {
		t.Parallel()
		e := newDaemonEnv(t)
		prompts, finish := e.blockingClaude(t)
		d := e.startReady(t)
		waitJob(t, prompts)
		before := e.saved(t).AliveAt
		e.ask(t, query.Deploy)
		eventually(t, "the new version waits", func() bool {
			s, ok := e.deployStatus()
			return ok && s.State == handover.Waiting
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
			return ok && s == handover.Status{} && e.saved(t).AliveAt.After(before)
		})
		if got := e.saved(t).Gaps; len(got) != 0 {
			t.Errorf("the swap was recorded as a gap: %v", got)
		}
		if got, want := e.ask(t, query.Status), `"supervisor_version": "`+assistant.Version()+`"`; !strings.Contains(got, want) {
			t.Errorf("no %s in %s", want, got)
		}
		d.stop(t, syscall.SIGTERM)
	})

	t.Run("deploy keeps the old version when the new one cannot prepare", func(t *testing.T) {
		t.Parallel()
		e := newDaemonEnv(t)
		d := e.startReady(t)
		if err := os.WriteFile(e.config, []byte("discord: {}\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		e.ask(t, query.Deploy)
		e.waitDeployFailed(t, "guild_id")
		d.stop(t, syscall.SIGTERM)
	})

	t.Run("deploy restarts the old version when the new one fails at start", func(t *testing.T) {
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
		e.ask(t, query.Deploy)
		e.waitDeployFailed(t, "broken")
		d.stop(t, syscall.SIGTERM)
	})

	t.Run("swap that fails is shorter than the shortest gap", func(t *testing.T) {
		t.Parallel()
		const shortest = 5 * time.Minute
		l := handover.DefaultLimits
		if down := l.Leave + l.Start + l.Settle; down >= shortest {
			t.Errorf("a failed swap may take %s and run after_gap routines", down)
		}
	})
}
