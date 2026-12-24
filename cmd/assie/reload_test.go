package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/gopherconjp/assie/internal/agent"
	"github.com/gopherconjp/assie/internal/config"
	"github.com/gopherconjp/assie/internal/supervisor"
)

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

func (e *daemonEnv) ask(t *testing.T, name string) string {
	t.Helper()
	var out bytes.Buffer
	if err := agent.Ask(t.Context(), config.Paths{StateDir: e.state}.QuerySocket(), agent.Query{Name: name}, &out); err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	return out.String()
}

func (e *daemonEnv) reloadStatus() (supervisor.Reload, bool) {
	var out bytes.Buffer
	if err := agent.Ask(context.Background(), config.Paths{StateDir: e.state}.QuerySocket(), agent.Query{Name: agent.QueryStatus}, &out); err != nil {
		return supervisor.Reload{}, false
	}
	var s struct {
		Reload supervisor.Reload `json:"reload"`
	}
	return s.Reload, json.Unmarshal(out.Bytes(), &s) == nil
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(30 * time.Second); !ok(); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("timed out: %s", what)
		}
	}
}

func dm(id, text string) string {
	return `{"id":"` + id + `","channel_id":"1","content":"` + text + `","author":{"id":"4"}}`
}

func (f *fakeDiscord) say(id, text string) {
	f.events <- `{"op":0,"s":2,"t":"MESSAGE_CREATE","d":` + dm(id, text) + `}`
}

func (e *daemonEnv) blockingClaude(t *testing.T, takes bool) (prompts func() string, finish func()) {
	t.Helper()
	log, done := filepath.Join(e.home, "prompts"), filepath.Join(e.home, "finish")
	take, rest := "", ""
	if takes {
		take = "exec 3<&0\nwhile read -r line <&3; do printf '%s\\n' \"$line\" >> '" + log + "'; printf '{\"isReplay\":true,%s\\n' \"${line#?}\"; done &\n"
		rest = "wait\n"
	}
	writeExecutable(t, e.claude, []byte("#!/bin/sh\nread -r line\nprintf '%s\\n' \"$line\" >> '"+log+"'\n"+take+
		"while [ ! -e '"+done+"' ]; do sleep 0.05; done\necho '{\"type\":\"result\",\"result\":\"job done\"}'\n"+rest))
	finish = func() { _ = os.WriteFile(done, nil, 0o600) }
	t.Cleanup(finish)
	return func() string {
		b, _ := os.ReadFile(log)
		return string(b)
	}, finish
}

func TestReloadWaitsForTheWorkAndPicksUpWhatArrivedInBetween(t *testing.T) {
	t.Parallel()
	for name, takes := range map[string]bool{"handed over": true, "queued again": false} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newInstalledEnv(t)
			prompts, finish := e.blockingClaude(t, takes)
			discord := newFakeDiscord(t)
			d := e.startReady(t, discord)
			discord.say("50", "first")
			eventually(t, "the job starts", func() bool { return strings.Contains(prompts(), "first") })

			e.ask(t, agent.QueryReload)
			eventually(t, "the new version waits", func() bool {
				s, ok := e.reloadStatus()
				return ok && s.State == supervisor.Waiting
			})
			discord.say("51", "second")
			if takes {
				eventually(t, "the running job takes the DM", func() bool { return strings.Contains(prompts(), "second") })
			}
			time.Sleep(300 * time.Millisecond)
			if got := discord.connections.Load(); got != 1 {
				t.Fatalf("switched while a job was running: %d connections", got)
			}

			discord.history.Store("[" + dm("60", "third") + "," + dm("51", "second") + "," + dm("50", "first") + "]")
			finish()
			eventually(t, "every request runs", func() bool { return strings.Contains(prompts(), "third") })
			if got := regexp.MustCompile("first|second|third").FindAllString(prompts(), -1); strings.Join(got, " ") != "first second third" {
				t.Errorf("prompts=%q", got)
			}
			if got := discord.connections.Load(); got != 2 {
				t.Errorf("connections=%d", got)
			}
			eventually(t, "the reload is over", func() bool {
				s, ok := e.reloadStatus()
				return ok && s == supervisor.Reload{}
			})
			d.stop(t, syscall.SIGTERM)
		})
	}
}

func TestFirstStartDoesNotRunOldDMs(t *testing.T) {
	t.Parallel()
	e := newDaemonEnv(t)
	prompts, finish := e.blockingClaude(t, false)
	finish()
	discord := newFakeDiscord(t)
	discord.lastUnknown.Store(true)
	discord.history.Store("[" + dm("50", "old") + "]")
	d := e.startReady(t, discord)
	discord.say("9000000000000000000", "new")
	eventually(t, "the new request runs", func() bool { return strings.Contains(prompts(), "new") })
	if strings.Contains(prompts(), "old") {
		t.Errorf("prompts=%q", prompts())
	}
	d.stop(t, syscall.SIGTERM)
}

func TestReloadKeepsTheOldVersionWhenTheNewOneCannotPrepare(t *testing.T) {
	t.Parallel()
	e := newInstalledEnv(t)
	discord := newFakeDiscord(t)
	d := e.startReady(t, discord)
	if err := os.WriteFile(e.config, []byte("discord: {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	e.ask(t, agent.QueryReload)
	eventually(t, "the failure is shown", func() bool {
		s, ok := e.reloadStatus()
		return ok && s.State == supervisor.Failed && strings.Contains(s.Error, "guild_id")
	})
	if got := discord.connections.Load(); got != 1 {
		t.Errorf("connections=%d", got)
	}
	d.stop(t, syscall.SIGTERM)
}

func TestWorkerRefusesAChangedStateDir(t *testing.T) {
	t.Parallel()
	e := newDaemonEnv(t)
	cmd := exec.CommandContext(t.Context(), e.bin, workerCommandName, "--config", e.config, "--state-dir", e.state+"-old", "--self", e.bin, "--check")
	cmd.Env = append(os.Environ(), "HOME="+e.home, "XDG_CONFIG_HOME="+e.home, config.StateDirEnv+"="+e.state,
		"DISCORD_TOKEN=dummy", fakeDiscordEnv+"="+newFakeDiscord(t).url)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = stdin.Close() }()
	timer := time.AfterFunc(10*time.Second, func() { _ = stdin.Close() })
	defer timer.Stop()
	out, err := cmd.Output()
	if err == nil || !strings.Contains(string(out), `"type":"failed"`) || !strings.Contains(string(out), "state_dir") {
		t.Errorf("err=%v out=%s", err, out)
	}
}

func TestReloadRestartsTheOldVersionWhenTheNewOneFailsAtStart(t *testing.T) {
	t.Parallel()
	e := newInstalledEnv(t)
	discord := newFakeDiscord(t)
	d := e.startReady(t, discord)
	writeExecutable(t, e.bin, []byte("#!/bin/sh\necho '{\"type\":\"ready\"}'\nread line\necho '{\"type\":\"failed\",\"error\":\"broken\"}'\nexit 1\n"))
	e.ask(t, agent.QueryReload)
	eventually(t, "the old version is back", func() bool {
		s, ok := e.reloadStatus()
		return ok && s.State == supervisor.Failed && strings.Contains(s.Error, "broken")
	})
	if got := discord.connections.Load(); got != 2 {
		t.Errorf("connections=%d", got)
	}
	d.stop(t, syscall.SIGTERM)
}

func TestReloadKeepsTheOldVersionWhenDiscordRefusesTheNewSettings(t *testing.T) {
	t.Parallel()
	e := newInstalledEnv(t)
	discord := newFakeDiscord(t)
	d := e.startReady(t, discord)
	discord.refuseDM.Store(true)
	e.ask(t, agent.QueryReload)
	eventually(t, "the failure is shown", func() bool {
		s, ok := e.reloadStatus()
		return ok && s.State == supervisor.Failed && strings.Contains(s.Error, "open DM")
	})
	if got := discord.connections.Load(); got != 1 {
		t.Errorf("connections=%d", got)
	}
	d.stop(t, syscall.SIGTERM)
}

func TestWorkerDoesNotOutliveItsParent(t *testing.T) {
	t.Parallel()
	e := newInstalledEnv(t)
	prompts, _ := e.blockingClaude(t, true)
	discord := newFakeDiscord(t)
	d := e.startReady(t, discord)
	discord.say("50", "first")
	eventually(t, "the job starts", func() bool { return strings.Contains(prompts(), "first") })
	d.stop(t, syscall.SIGKILL)
	eventually(t, "the worker stops", func() bool {
		_, serving := e.reloadStatus()
		return !serving
	})
}
