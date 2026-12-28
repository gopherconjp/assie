package watch

//go:generate go tool mimic gen -o messenger_mock_test.go -pkg watch -skip-ensure . Messenger

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gopherconjp/assie/cmd/cmdtest"
	"github.com/gopherconjp/assie/internal/app/config"
	"github.com/gopherconjp/assie/internal/app/store"
	"github.com/gopherconjp/assie/internal/pkg/socket"
)

func TestMain(m *testing.M) { os.Exit(cmdtest.Isolate(m)) }

func Test_askHealth(t *testing.T) {
	t.Parallel()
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
			t.Parallel()
			dir, err := os.MkdirTemp("/tmp", "watch")
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = os.RemoveAll(dir) }()
			path := filepath.Join(dir, "s")
			if _, err = askHealth(t.Context(), path); err == nil {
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

func Test_run(t *testing.T) {
	connect := func(string, string) (Messenger, error) { return &MessengerMock{}, nil }
	t.Run("watch does not start without what it needs", func(t *testing.T) {
		const page = "watch: {url: 'https://x.test'}\n"
		for _, c := range []struct {
			name, more, token, id, secret string
			spoil                         func(t *testing.T, dir, path string)
			fails                         string
		}{
			{name: "no config", token: "dummy", spoil: func(t *testing.T, _, path string) {
				t.Helper()
				if err := os.Remove(path); err != nil {
					t.Fatal(err)
				}
			}, fails: "config.yaml"},
			{name: "unreadable env", token: "dummy", spoil: func(t *testing.T, dir, _ string) {
				t.Helper()
				if err := os.Mkdir(filepath.Join(dir, "env"), 0o700); err != nil {
					t.Fatal(err)
				}
			}, fails: "env"},
			{name: "already watching", token: "dummy", spoil: func(t *testing.T, dir, _ string) {
				t.Helper()
				if err := store.LockUntilExit(dir, store.WatchLock); err != nil {
					t.Fatal(err)
				}
			}, fails: "watch はすでに動いています"},
			{name: "lock that cannot be opened", token: "dummy", spoil: func(t *testing.T, dir, _ string) {
				t.Helper()
				if err := os.Mkdir(filepath.Join(dir, "watch.lock"), 0o700); err != nil {
					t.Fatal(err)
				}
			}, fails: "watch.lock"},
			{name: "no bot token", fails: "DISCORD_TOKEN"},
			{name: "no id and no secret", more: page, token: "dummy", fails: config.WatchClientIDEnv},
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
				if err := run(ctx, path, connect, slog.New(slog.DiscardHandler)); err == nil || !strings.Contains(err.Error(), c.fails) {
					t.Errorf("err=%v", err)
				}
			})
		}
	})

	t.Run("watch records the answer of the daemon", func(t *testing.T) {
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
				go func() { done <- run(ctx, path, connect, slog.New(slog.DiscardHandler)) }()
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
	})
}
