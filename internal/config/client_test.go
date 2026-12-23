package config

import (
	"path/filepath"
	"testing"
)

func TestForClientFindsStateDir(t *testing.T) {
	t.Setenv("HOME", "/home/x")
	t.Setenv(StateDirEnv, "")
	if got, want := ForClient().FetchSocket(), filepath.Join("/home/x", ".local/state/discord-agent/fetch.sock"); got != want {
		t.Errorf("default: got %q want %q", got, want)
	}
	t.Setenv(StateDirEnv, "/state")
	if got := ForClient().FetchSocket(); got != "/state/fetch.sock" {
		t.Errorf("env: got %q", got)
	}
}
