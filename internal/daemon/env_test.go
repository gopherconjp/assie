package daemon_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/gopherconjp/assie/internal/agent"
	"github.com/gopherconjp/assie/internal/config"
	"github.com/gopherconjp/assie/internal/store"
	"github.com/gopherconjp/assie/internal/supervisor"
)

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

func newInstalledEnv(t *testing.T) *daemonEnv {
	t.Helper()
	e := newDaemonEnv(t)
	body, err := os.ReadFile(os.Args[0])
	if err != nil {
		t.Fatal(err)
	}
	e.bin = filepath.Join(e.home, "assie")
	writeExecutable(t, e.bin, body)
	return e
}

func (e *daemonEnv) environ(discord *fakeDiscord) []string {
	return append(os.Environ(),
		"HOME="+e.home, "XDG_CONFIG_HOME="+e.home, config.StateDirEnv+"="+e.state,
		"DISCORD_TOKEN=dummy", fakeDiscordEnv+"="+discord.url)
}

func (e *daemonEnv) launch(t *testing.T, discord *fakeDiscord) *process {
	t.Helper()
	d := &process{cmd: exec.CommandContext(t.Context(), e.bin, "daemon", "--config", e.config), done: make(chan error, 1)}
	d.cmd.Env = e.environ(discord)
	d.cmd.Stderr = &d.stderr
	if err := d.cmd.Start(); err != nil {
		t.Fatal(err)
	}
	go func() { d.done <- d.cmd.Wait() }()
	return d
}

func (e *daemonEnv) startReady(t *testing.T, discord *fakeDiscord) *process {
	t.Helper()
	d := e.launch(t, discord)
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

func (e *daemonEnv) startBusy(t *testing.T, discord *fakeDiscord, prompts func() string) *process {
	t.Helper()
	d := e.startReady(t, discord)
	discord.say("50", "first")
	eventually(t, "the job starts", func() bool { return strings.Contains(prompts(), "first") })
	return d
}

func (e *daemonEnv) blockingClaude(t *testing.T, takes bool) (prompts func() string, finish func()) {
	t.Helper()
	log, done := filepath.Join(e.home, "prompts"), filepath.Join(e.home, "finish")
	take, rest := "", ""
	if takes {
		take = "exec 3<&0\nwhile read -r line <&3; do printf '%s\\n' \"$line\" >> '" + log + "'; printf '{\"isReplay\":true,%s\\n' \"${line#?}\"; done &\n"
		rest = "wait\n"
	}
	writeExecutable(t, e.claude, []byte("#!/bin/sh\nread -r line\nprintf '%s\\n' \"$line\" >> '"+log+"'\ncase \"$line\" in '{'*) ;; *) cat >> '"+log+"' ;; esac\n"+take+
		"while [ ! -e '"+done+"' ]; do sleep 0.05; done\necho '{\"type\":\"result\",\"result\":\"job done\"}'\n"+rest))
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

func (e *daemonEnv) waitForDeploy(t *testing.T, discord *fakeDiscord) {
	t.Helper()
	e.ask(t, agent.QueryDeploy)
	eventually(t, "the new version waits", func() bool {
		s, ok := e.deployStatus()
		return ok && s.State == supervisor.Waiting && len(discord.live()) == 2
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
