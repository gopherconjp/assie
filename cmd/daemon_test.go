package cmd

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/gopherconjp/assie/internal/app/assistant"
)

//nolint:paralleltest
func Test_versionCommand(t *testing.T) {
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
