package main

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/gopherconjp/assie/internal/config"
	"github.com/gopherconjp/assie/internal/socket"
)

func TestAskHealthTakesAnyReplyAsAlive(t *testing.T) {
	for _, c := range []struct {
		name    string
		reply   string
		err     error
		version string
	}{
		{"health", `{"version":"v1"}`, nil, "v1"},
		{"a version without the query", "", errors.New("常駐プロセスが知らない問い合わせです"), ""},
		{"an unknown shape", "[]", nil, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir, err := os.MkdirTemp("/tmp", "watch")
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = os.RemoveAll(dir) }()
			path := filepath.Join(dir, "s")
			if _, err := askHealth(t.Context(), path); err == nil {
				t.Error("no socket must be an error")
			}
			ln, err := socket.Listen(t.Context(), path)
			if err != nil {
				t.Fatal(err)
			}
			go func() {
				_ = socket.ServeText(t.Context(), ln, func(context.Context, map[string]any) (string, error) { return c.reply, c.err }, slog.New(slog.DiscardHandler))
			}()
			h, err := askHealth(t.Context(), path)
			if err != nil {
				t.Fatal(err)
			}
			if (h != nil) != (c.version != "") || h != nil && h.Version != c.version {
				t.Errorf("health=%+v", h)
			}
		})
	}
}

func TestWatchNeedsTheServiceTokenForThePage(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	yaml := "discord: {guild_id: '3', owner_id: '4'}\nclaude: {workdir: '" + dir + "'}\nwatch: {url: 'https://x.test'}\nstate_dir: '" + dir + "'\n"
	if err := os.WriteFile(path, []byte(yaml), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("DISCORD_TOKEN", "dummy")
	t.Setenv(config.WatchClientIDEnv, "id")
	t.Setenv(config.WatchClientSecretEnv, "")
	if err := runWatch(t.Context(), path, false); err == nil || !strings.Contains(err.Error(), config.WatchClientSecretEnv) {
		t.Errorf("err=%v", err)
	}
}

func TestServiceTokenIsNotLeftForChildProcesses(t *testing.T) {
	t.Setenv(config.WatchClientIDEnv, "id")
	t.Setenv(config.WatchClientSecretEnv, "secret")
	token, err := takeServiceToken()
	if err != nil || token.ID != "id" || token.Secret != "secret" {
		t.Errorf("token=%+v err=%v", token, err)
	}
	for _, name := range []string{config.WatchClientIDEnv, config.WatchClientSecretEnv} {
		if v, set := os.LookupEnv(name); set {
			t.Errorf("%s=%q", name, v)
		}
	}
}

func TestRunningDaemonAnswersItsHealth(t *testing.T) {
	t.Parallel()
	e := newDaemonEnv(t)
	d := e.startReady(t, newFakeDiscord(t))
	h, err := askHealth(t.Context(), filepath.Join(e.state, "query.sock"))
	if err != nil || h == nil || h.Version == "" || h.SupervisorVersion == "" || h.StartedAt.IsZero() {
		t.Errorf("health=%+v err=%v", h, err)
	}
	d.stop(t, syscall.SIGTERM)
}
