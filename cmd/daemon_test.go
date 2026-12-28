package cmd

import (
	"log/slog"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gopherconjp/assie/internal/adapter/claude"
	"github.com/gopherconjp/assie/internal/app/assistant"
	"github.com/gopherconjp/assie/internal/app/config"
)

func Test_versionCommand(t *testing.T) {
	t.Parallel()
	if out, err := execute(t, "version"); err != nil || out != assistant.Version()+"\n" {
		t.Errorf("out=%q err=%v, want %q", out, err, assistant.Version())
	}
}

func Test_watchCommand(t *testing.T) {
	t.Parallel()
	cmd := watchCommand()
	missing := filepath.Join(t.TempDir(), "other.yaml")
	cmd.SetArgs([]string{"--debug", "--config", missing})
	if err := cmd.ExecuteContext(t.Context()); err == nil || !strings.Contains(err.Error(), missing) {
		t.Errorf("err=%v", err)
	}
}

func Test_newWorkerAdapters(t *testing.T) {
	t.Parallel()
	a := newWorkerAdapters()
	if bot, err := a.Connect(config.Discord{}, "dummy", slog.New(slog.DiscardHandler)); err != nil || bot == nil {
		t.Errorf("bot=%v err=%v", bot, err)
	}
	if got := a.Runner("bin"); got != (claude.CLI{Bin: "bin"}) {
		t.Errorf("runner=%+v", got)
	}
	if a.Machine == nil || a.ServePermission == nil {
		t.Errorf("adapters=%+v", a)
	}
}

func Test_newMessenger(t *testing.T) {
	t.Parallel()
	if m, err := newMessenger("4", "dummy"); err != nil || m == nil {
		t.Errorf("messenger=%v err=%v", m, err)
	}
}

func Test_newLogger(t *testing.T) {
	t.Parallel()
	for _, debug := range []bool{false, true} {
		if log := newLogger(debug); log.Enabled(t.Context(), slog.LevelDebug) != debug || !log.Enabled(t.Context(), slog.LevelInfo) {
			t.Errorf("debug=%v: wrong level", debug)
		}
	}
}
