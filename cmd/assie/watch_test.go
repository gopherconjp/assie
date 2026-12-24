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
	"time"

	"github.com/gopherconjp/assie/internal/config"
	"github.com/gopherconjp/assie/internal/socket"
	"github.com/gopherconjp/assie/internal/store"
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

func watchConfig(t *testing.T, more string) (dir, path string) {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "watch")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	path = filepath.Join(dir, "config.yaml")
	yaml := "discord: {guild_id: '3', owner_id: '4'}\nclaude: {workdir: '" + dir + "'}\nstate_dir: '" + dir + "'\n" + more
	if err := os.WriteFile(path, []byte(yaml), 0o600); err != nil {
		t.Fatal(err)
	}
	return dir, path
}

func TestWatchDoesNotStartWithoutWhatItNeeds(t *testing.T) {
	const page = "watch: {url: 'https://x.test'}\n"
	for _, c := range []struct {
		name, more, token, id, secret string
		spoil                         func(t *testing.T, dir, path string)
		fails                         string
	}{
		{name: "no config", token: "dummy", spoil: func(t *testing.T, _, path string) {
			if err := os.Remove(path); err != nil {
				t.Fatal(err)
			}
		}, fails: "config.yaml"},
		{name: "unreadable env", token: "dummy", spoil: func(t *testing.T, dir, _ string) {
			if err := os.Mkdir(filepath.Join(dir, "env"), 0o700); err != nil {
				t.Fatal(err)
			}
		}, fails: "env"},
		{name: "already watching", token: "dummy", spoil: func(t *testing.T, dir, _ string) {
			if err := store.LockUntilExit(dir, store.WatchLock); err != nil {
				t.Fatal(err)
			}
		}, fails: "watch はすでに動いています"},
		{name: "lock that cannot be opened", token: "dummy", spoil: func(t *testing.T, dir, _ string) {
			if err := os.Mkdir(filepath.Join(dir, "watch.lock"), 0o700); err != nil {
				t.Fatal(err)
			}
		}, fails: "watch.lock"},
		{name: "no bot token", fails: "DISCORD_TOKEN"},
		{name: "no secret", more: page, token: "dummy", id: "id", fails: config.WatchClientSecretEnv},
		{name: "no id", more: page, token: "dummy", secret: "secret", fails: config.WatchClientIDEnv},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir, path := watchConfig(t, c.more)
			t.Setenv("DISCORD_TOKEN", c.token)
			t.Setenv(config.WatchClientIDEnv, c.id)
			t.Setenv(config.WatchClientSecretEnv, c.secret)
			if c.spoil != nil {
				c.spoil(t, dir, path)
			}
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			if err := runWatch(ctx, path, false); err == nil || !strings.Contains(err.Error(), c.fails) {
				t.Errorf("err=%v", err)
			}
		})
	}
}

func TestWatchRecordsTheAnswerOfTheDaemon(t *testing.T) {
	for _, c := range []struct{ name, more, id, secret string }{
		{"no page", "", "", ""},
		{"unreachable page", "watch: {url: 'https://127.0.0.1:1/'}\n", "id", "secret"},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir, path := watchConfig(t, c.more)
			t.Setenv("DISCORD_TOKEN", "dummy")
			t.Setenv(config.WatchClientIDEnv, c.id)
			t.Setenv(config.WatchClientSecretEnv, c.secret)
			ln, err := socket.Listen(t.Context(), config.Paths{StateDir: dir}.QuerySocket())
			if err != nil {
				t.Fatal(err)
			}
			go func() {
				_ = socket.ServeText(t.Context(), ln, func(context.Context, map[string]any) (string, error) { return `{"version":"v1"}`, nil }, slog.New(slog.DiscardHandler))
			}()
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			done := make(chan error, 1)
			go func() { done <- runWatch(ctx, path, false) }()
			for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(10 * time.Millisecond) {
				if b, _ := os.ReadFile(filepath.Join(dir, "watch.json")); strings.Contains(string(b), "last_alive") {
					break
				}
				if time.Now().After(deadline) {
					t.Error("the answer is not recorded")
					break
				}
			}
			cancel()
			if err := <-done; err != nil {
				t.Errorf("err=%v", err)
			}
		})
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
	discord := newFakeDiscord(t)
	d := e.startReady(t, discord)
	h, err := askHealth(t.Context(), filepath.Join(e.state, "query.sock"))
	if err != nil || h == nil || h.Version == "" || h.SupervisorVersion == "" || h.StartedAt.IsZero() {
		t.Errorf("health=%+v err=%v", h, err)
	}
	discord.say("50", "claude がないので失敗する")
	eventually(t, "the failure is shown", func() bool {
		h, err := askHealth(t.Context(), filepath.Join(e.state, "query.sock"))
		return err == nil && h != nil && len(h.Errors) > 0
	})
	d.stop(t, syscall.SIGTERM)
}

func TestWatchReadsTheGivenConfig(t *testing.T) {
	cmd := watchCommand()
	missing := filepath.Join(t.TempDir(), "other.yaml")
	cmd.SetArgs([]string{"--debug", "--config", missing})
	if err := cmd.ExecuteContext(t.Context()); err == nil || !strings.Contains(err.Error(), missing) {
		t.Errorf("err=%v", err)
	}
}
