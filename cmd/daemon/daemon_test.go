package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/gopherconjp/assie/cmd/cmdtest"
	"github.com/gopherconjp/assie/cmd/worker"
	"github.com/gopherconjp/assie/internal/app/assistant"
	"github.com/gopherconjp/assie/internal/app/assistant/ai"
	"github.com/gopherconjp/assie/internal/app/assistant/query"
	"github.com/gopherconjp/assie/internal/app/assistant/talk"
	"github.com/gopherconjp/assie/internal/app/config"
	"github.com/gopherconjp/assie/internal/app/handover"
)

const asDaemonEnv = "ASSIE_TEST_DAEMON"

func TestMain(m *testing.M) {
	if os.Getenv(asDaemonEnv) == "" {
		os.Exit(cmdtest.Isolate(m))
	}
	if err := runAsDaemon(os.Args[1], os.Args[2:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func runAsDaemon(command string, args []string) error {
	var opts worker.Options
	flags := flag.NewFlagSet(command, flag.ExitOnError)
	opts.Bind(flags)
	if err := flags.Parse(args); err != nil {
		return fmt.Errorf("parse the flags: %w", err)
	}
	log := slog.New(slog.NewTextHandler(os.Stderr, nil))
	if command != worker.Command {
		return Run(context.Background(), opts.Config, log)
	}
	bot := cmdtest.NewGateway()
	bot.StartFunc = func(ctx context.Context, _ assistant.Inbox, owner assistant.OwnerActions) error {
		return owner.Converse(ctx, assistant.Msg{Place: talk.OwnerDM, ID: "50", Text: cmdtest.FirstDM})
	}
	adapters := worker.Adapters{
		Connect:         func(config.Discord, string, *slog.Logger) (worker.Gateway, error) { return bot, nil },
		Runner:          func(string) ai.Runner { return cmdtest.NewRunner(filepath.Dir(opts.Config)) },
		Machine:         cmdtest.NewMachine(),
		ServePermission: cmdtest.ServePermission,
	}
	return worker.Run(context.Background(), opts, adapters, log)
}

func launch(t *testing.T, e *cmdtest.Env) *process {
	t.Helper()
	d := &process{cmd: exec.CommandContext(t.Context(), e.Bin, "daemon", "--config", e.Config), done: make(chan error, 1)}
	d.cmd.Env = append(os.Environ(),
		"HOME="+e.Home, "XDG_CONFIG_HOME="+e.Home, config.StateDirEnv+"="+e.State,
		"DISCORD_TOKEN=dummy", asDaemonEnv+"=1", "GORACE=atexit_sleep_ms=0")
	d.cmd.Stderr = &d.stderr
	if err := d.cmd.Start(); err != nil {
		t.Fatal(err)
	}
	go func() { d.done <- d.cmd.Wait() }()
	return d
}

func startReady(t *testing.T, e *cmdtest.Env) *process {
	t.Helper()
	d := launch(t, e)
	deadline := time.After(30 * time.Second)
	for {
		select {
		case err := <-d.done:
			t.Fatalf("daemon exited before serving: %v\n%s", err, d.stderr.String())
		case <-deadline:
			t.Fatal("daemon did not start serving")
		case <-time.After(50 * time.Millisecond):
		}
		if serving(t, e) {
			return d
		}
	}
}

func serving(t *testing.T, e *cmdtest.Env) bool {
	t.Helper()
	paths := e.Paths()
	for _, path := range []string{paths.FetchSocket(), paths.PermissionSocket()} {
		if _, err := os.Stat(path); err != nil {
			return false
		}
	}
	return query.Send(t.Context(), paths.QuerySocket(), query.Query{Name: query.Status}, io.Discard) == nil
}

func ask(t *testing.T, e *cmdtest.Env, name string) string {
	t.Helper()
	var out bytes.Buffer
	if err := query.Send(t.Context(), e.Paths().QuerySocket(), query.Query{Name: name}, &out); err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	return out.String()
}

func deployStatus(e *cmdtest.Env) (handover.Status, bool) {
	var out bytes.Buffer
	if err := query.Send(context.Background(), e.Paths().QuerySocket(), query.Query{Name: query.Status}, &out); err != nil {
		return handover.Status{}, false
	}
	var s struct {
		Deploy handover.Status `json:"deploy"`
	}
	return s.Deploy, json.Unmarshal(out.Bytes(), &s) == nil
}

func waitDeployFailed(t *testing.T, e *cmdtest.Env, reason string) {
	t.Helper()
	cmdtest.WaitFor(t, "the failure is shown", func() bool {
		s, ok := deployStatus(e)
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

func writeExecutable(t *testing.T, path string, body []byte) {
	t.Helper()
	syscall.ForkLock.RLock()
	defer syscall.ForkLock.RUnlock()
	tmp := path + ".new"
	if err := os.WriteFile(tmp, body, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(tmp, path); err != nil {
		t.Fatal(err)
	}
}

func TestRun(t *testing.T) {
	t.Parallel()
	t.Run("second daemon leaves the first alone", func(t *testing.T) {
		t.Parallel()
		e := cmdtest.NewEnv(t)
		first := startReady(t, e)
		second := launch(t, e)
		second.waitFailed(t)
		if out := second.stderr.String(); !strings.Contains(out, "すでに動いています") || !strings.Contains(out, e.State) {
			t.Errorf("second daemon said %q", out)
		}
		if !serving(t, e) {
			t.Error("first daemon is unreachable after the second one")
		}
		first.stop(t, syscall.SIGTERM)
	})

	t.Run("daemon restarts", func(t *testing.T) {
		t.Parallel()
		for _, sig := range []syscall.Signal{syscall.SIGKILL, syscall.SIGTERM} {
			t.Run(sig.String(), func(t *testing.T) {
				t.Parallel()
				e := cmdtest.NewEnv(t)
				for range 3 {
					startReady(t, e).stop(t, sig)
				}
			})
		}
	})

	t.Run("worker does not outlive its parent", func(t *testing.T) {
		t.Parallel()
		e := cmdtest.NewEnv(t)
		prompts, _ := e.BlockingRunner(t)
		d := startReady(t, e)
		cmdtest.WaitJob(t, prompts)
		d.stop(t, syscall.SIGKILL)
		cmdtest.WaitFor(t, "the worker stops", func() bool {
			_, serving := deployStatus(e)
			return !serving
		})
	})

	t.Run("daemon records how long it was stopped", func(t *testing.T) {
		t.Parallel()
		e := cmdtest.NewEnv(t)
		from := time.Now().Add(-time.Hour).UTC().Truncate(time.Second)
		e.WriteState(t, `{"alive_at":"`+from.Format(time.RFC3339)+`"}`)
		for range 2 {
			startReady(t, e).stop(t, syscall.SIGTERM)
		}
		s := e.Saved(t)
		if len(s.Gaps) != 1 || !s.Gaps[0].From.Equal(from) || time.Since(s.Gaps[0].Until) > time.Minute || s.AliveAt.Before(s.Gaps[0].Until) {
			t.Errorf("alive=%v gaps=%+v", s.AliveAt, s.Gaps)
		}
	})

	t.Run("gap is measured from the kept state", func(t *testing.T) {
		t.Parallel()
		e := cmdtest.NewEnv(t)
		from := time.Now().Add(-time.Hour).UTC().Truncate(time.Second)
		path := e.WriteState(t, `{"items":"broken","alive_at":"`+time.Now().UTC().Format(time.RFC3339)+`"}`)
		if err := os.WriteFile(path+".previous", []byte(`{"alive_at":"`+from.Format(time.RFC3339)+`"}`), 0o600); err != nil {
			t.Fatal(err)
		}
		startReady(t, e).stop(t, syscall.SIGTERM)
		if got := e.Saved(t).Gaps; len(got) != 1 || !got[0].From.Equal(from) {
			t.Errorf("gaps=%v", got)
		}
	})

	t.Run("daemon starts from the kept state when the latest is unreadable", func(t *testing.T) {
		t.Parallel()
		e := cmdtest.NewEnv(t)
		path := e.WriteState(t, `{"items":"broken"}`)
		if err := os.WriteFile(path+".previous", []byte(waitingItem()), 0o600); err != nil {
			t.Fatal(err)
		}
		d := startReady(t, e)
		if got := ask(t, e, query.Board); !strings.Contains(got, `"id": 1`) {
			t.Errorf("board=%s", got)
		}
		if s, ok := deployStatus(e); !ok || s.State != handover.Failed || !strings.Contains(s.Error, "控えに戻しました") {
			t.Errorf("deploy=%+v", s)
		}
		if _, err := os.Stat(path + ".previous"); !os.IsNotExist(err) {
			t.Errorf("the copy is left behind: %v", err)
		}
		d.stop(t, syscall.SIGTERM)
	})

	t.Run("deploy swaps after the work ends", func(t *testing.T) {
		t.Parallel()
		e := cmdtest.NewEnv(t)
		prompts, finish := e.BlockingRunner(t)
		d := startReady(t, e)
		cmdtest.WaitJob(t, prompts)
		before := e.Saved(t).AliveAt
		ask(t, e, query.Deploy)
		cmdtest.WaitFor(t, "the new version waits", func() bool {
			s, ok := deployStatus(e)
			return ok && s.State == handover.Waiting
		})
		time.Sleep(300 * time.Millisecond)
		if got := e.Saved(t).AliveAt; before.IsZero() || !got.Equal(before) {
			t.Errorf("alive_at moved from %v to %v while the new version waits", before, got)
		}
		if n := strings.Count(prompts(), cmdtest.FirstDM); n != 1 {
			t.Errorf("the new version worked while it waits: %d", n)
		}
		finish()
		cmdtest.WaitFor(t, "the swap is over", func() bool {
			s, ok := deployStatus(e)
			return ok && s == handover.Status{} && e.Saved(t).AliveAt.After(before)
		})
		if got := e.Saved(t).Gaps; len(got) != 0 {
			t.Errorf("the swap was recorded as a gap: %v", got)
		}
		if got, want := ask(t, e, query.Status), `"supervisor_version": "`+assistant.Version()+`"`; !strings.Contains(got, want) {
			t.Errorf("no %s in %s", want, got)
		}
		d.stop(t, syscall.SIGTERM)
	})

	t.Run("deploy keeps the old version when the new one cannot prepare", func(t *testing.T) {
		t.Parallel()
		e := cmdtest.NewEnv(t)
		d := startReady(t, e)
		if err := os.WriteFile(e.Config, []byte("discord: {}\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		ask(t, e, query.Deploy)
		waitDeployFailed(t, e, "guild_id")
		d.stop(t, syscall.SIGTERM)
	})

	t.Run("deploy restarts the old version when the new one fails at start", func(t *testing.T) {
		t.Parallel()
		e := cmdtest.NewEnv(t)
		body, err := os.ReadFile(os.Args[0])
		if err != nil {
			t.Fatal(err)
		}
		e.Bin = filepath.Join(e.Home, "assie")
		writeExecutable(t, e.Bin, body)
		d := startReady(t, e)
		writeExecutable(t, e.Bin, []byte("#!/bin/sh\necho '{\"type\":\"ready\"}'\nread line\necho '{\"type\":\"failed\",\"error\":\"broken\"}'\nexit 1\n"))
		ask(t, e, query.Deploy)
		waitDeployFailed(t, e, "broken")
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
