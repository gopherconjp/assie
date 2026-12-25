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

	"github.com/gopherconjp/assie/internal/agent"
	"github.com/gopherconjp/assie/internal/config"
	"github.com/gopherconjp/assie/internal/discordbot"
	"github.com/gopherconjp/assie/internal/store"
	"github.com/gopherconjp/assie/internal/supervisor"
)

const (
	asDaemonEnv = "ASSIE_TEST_DAEMON"
	firstDM     = "first"
)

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
	flags.StringVar(&opts.Config, ConfigFlag, "", "")
	flags.StringVar(&opts.StateDir, StateDirFlag, "", "")
	flags.StringVar(&opts.Self, SelfFlag, "", "")
	flags.BoolVar(&opts.Check, CheckFlag, false, "")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if command != WorkerCommand {
		return Run(context.Background(), opts.Config, false)
	}
	bot := newGatewayMock()
	bot.StartFunc = func(ctx context.Context, _ discordbot.Inbox, owner discordbot.OwnerActions) error {
		return owner.Converse(ctx, agent.Msg{Dest: agent.OwnerDM, ID: "50", Text: firstDM})
	}
	return runWorker(context.Background(), opts, func(config.Discord, string, *slog.Logger) (gateway, error) { return bot, nil })
}

type daemonEnv struct {
	home   string
	state  string
	config string
	claude string
	bin    string
}

func newDaemonEnv(t *testing.T) *daemonEnv {
	t.Helper()
	home, err := os.MkdirTemp("", "assie")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(home) })
	e := &daemonEnv{home: home, state: filepath.Join(home, "state"), config: filepath.Join(home, "config.yaml"), claude: filepath.Join(home, "claude"), bin: os.Args[0]}
	yaml := "discord: {guild_id: '3', owner_id: '4'}\nclaude: {bin: '" + e.claude + "', workdir: '" + home + "'}\nstate_dir: '" + e.state + "'\n"
	if err := os.WriteFile(e.config, []byte(yaml), 0o600); err != nil {
		t.Fatal(err)
	}
	return e
}

func (e *daemonEnv) launch(t *testing.T) *process {
	t.Helper()
	d := &process{cmd: exec.CommandContext(t.Context(), e.bin, "daemon", "--config", e.config), done: make(chan error, 1)}
	d.cmd.Env = append(os.Environ(),
		"HOME="+e.home, "XDG_CONFIG_HOME="+e.home, config.StateDirEnv+"="+e.state,
		"DISCORD_TOKEN=dummy", asDaemonEnv+"=1")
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
	paths := config.Paths{StateDir: e.state}
	for _, path := range []string{paths.FetchSocket(), paths.PermissionSocket()} {
		if _, err := os.Stat(path); err != nil {
			return false
		}
	}
	return agent.Ask(t.Context(), paths.QuerySocket(), agent.Query{Name: agent.QueryStatus}, io.Discard) == nil
}

func (e *daemonEnv) sockets() map[string]string {
	paths := config.Paths{StateDir: e.state}
	return map[string]string{"fetch": paths.FetchSocket(), "query": paths.QuerySocket(), "permission": paths.PermissionSocket()}
}

func (e *daemonEnv) writeState(t *testing.T, body string) string {
	t.Helper()
	if err := os.MkdirAll(e.state, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(e.state, store.FileName)
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func (e *daemonEnv) ask(t *testing.T, name string) string {
	t.Helper()
	var out bytes.Buffer
	if err := agent.Ask(t.Context(), config.Paths{StateDir: e.state}.QuerySocket(), agent.Query{Name: name}, &out); err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	return out.String()
}

func (e *daemonEnv) deployStatus() (supervisor.Deploy, bool) {
	var out bytes.Buffer
	if err := agent.Ask(context.Background(), config.Paths{StateDir: e.state}.QuerySocket(), agent.Query{Name: agent.QueryStatus}, &out); err != nil {
		return supervisor.Deploy{}, false
	}
	var s struct {
		Deploy supervisor.Deploy `json:"deploy"`
	}
	return s.Deploy, json.Unmarshal(out.Bytes(), &s) == nil
}

func (e *daemonEnv) blockingClaude(t *testing.T) (prompts func() string, finish func()) {
	t.Helper()
	log, done := filepath.Join(e.home, "prompts"), filepath.Join(e.home, "finish")
	writeExecutable(t, e.claude, []byte("#!/bin/sh\nread -r line\nprintf '%s\\n' \"$line\" >> '"+log+"'\n"+
		"while [ ! -e '"+done+"' ]; do sleep 0.05; done\necho '{\"type\":\"result\",\"result\":\"job done\"}'\n"))
	finish = func() { _ = os.WriteFile(done, nil, 0o600) }
	t.Cleanup(finish)
	return func() string {
		b, _ := os.ReadFile(log)
		return string(b)
	}, finish
}

func (e *daemonEnv) saved(t *testing.T) store.State {
	t.Helper()
	st, err := store.Open(e.state)
	if err != nil {
		t.Fatal(err)
	}
	var saved store.State
	st.View(func(s store.State) { saved = s })
	return saved
}

func (e *daemonEnv) waitDeployFailed(t *testing.T, reason string) {
	t.Helper()
	eventually(t, "the failure is shown", func() bool {
		s, ok := e.deployStatus()
		return ok && s.State == supervisor.Failed && strings.Contains(s.Error, reason)
	})
}

type process struct {
	cmd    *exec.Cmd
	stderr bytes.Buffer
	done   chan error
}

func (d *process) signal(t *testing.T, sig os.Signal) {
	t.Helper()
	if err := d.cmd.Process.Signal(sig); err != nil {
		t.Fatal(err)
	}
}

func (d *process) stop(t *testing.T, sig os.Signal) {
	t.Helper()
	d.signal(t, sig)
	d.waitStopped(t, sig)
}

func (d *process) waitStopped(t *testing.T, sig os.Signal) {
	t.Helper()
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

const runningItem = `{"items":[{"id":1,"status":"running","message_id":"100"}]}`

func waitingItem() string {
	now := time.Now().Format(time.RFC3339)
	return `{"dm_channel":"1","dm_cursor":"1","items":[{"id":1,"kind":"task","title":"t","action":"itemwork","status":"open","message_id":"100","created_at":"` + now + `","updated_at":"` + now + `"}],"next_item_id":1}`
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

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(30 * time.Second); !ok(); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("timed out: %s", what)
		}
	}
}
