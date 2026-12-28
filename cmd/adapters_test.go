package cmd

import (
	"log/slog"
	"testing"

	"github.com/gopherconjp/assie/internal/adapter/claude"
	"github.com/gopherconjp/assie/internal/app/config"
)

func Test_newAdapters(t *testing.T) {
	t.Parallel()
	a := newAdapters()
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
