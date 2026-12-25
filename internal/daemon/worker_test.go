package daemon_test

import (
	"os"
	"os/exec"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/gopherconjp/assie/internal/config"
	"github.com/gopherconjp/assie/internal/daemon"
)

func TestWorkerRefusesAChangedStateDir(t *testing.T) {
	t.Parallel()
	e := newDaemonEnv(t)
	cmd := exec.CommandContext(t.Context(), e.bin, daemon.WorkerCommand, "--config", e.config, "--state-dir", e.state+"-old", "--self", e.bin, "--check")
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

func TestWorkerDoesNotOutliveItsParent(t *testing.T) {
	t.Parallel()
	e := newInstalledEnv(t)
	prompts, _ := e.blockingClaude(t, true)
	discord := newFakeDiscord(t)
	d := e.startBusy(t, discord, prompts)
	d.stop(t, syscall.SIGKILL)
	eventually(t, "the worker stops", func() bool {
		_, serving := e.deployStatus()
		return !serving
	})
}
