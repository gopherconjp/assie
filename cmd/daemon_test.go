package cmd

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/gopherconjp/assie/internal/agent"
)

func Test_versionCommand(t *testing.T) {
	if out, err := execute(t, "version"); err != nil || out != agent.Version()+"\n" {
		t.Errorf("out=%q err=%v, want %q", out, err, agent.Version())
	}
}

func Test_watchCommand(t *testing.T) {
	cmd := watchCommand()
	missing := filepath.Join(t.TempDir(), "other.yaml")
	cmd.SetArgs([]string{"--debug", "--config", missing})
	if err := cmd.ExecuteContext(t.Context()); err == nil || !strings.Contains(err.Error(), missing) {
		t.Errorf("err=%v", err)
	}
}
