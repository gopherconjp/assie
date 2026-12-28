package claude

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/gopherconjp/assie/internal/app/assistant/ai"
)

func TestMachine_AccountEmail(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", dir)
	if _, err := (Machine{}).AccountEmail(); err == nil {
		t.Error("a missing file must be reported")
	}
	if err := os.WriteFile(filepath.Join(dir, ".claude.json"), []byte(`{"oauthAccount":{"emailAddress":"a@example.com"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if got, err := (Machine{}).AccountEmail(); got != "a@example.com" || err != nil {
		t.Errorf("email=%q err=%v", got, err)
	}
}

func TestMachine_WriteHideAccount(t *testing.T) {
	t.Parallel()
	dir, err := (Machine{}).WriteHideAccount(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{".claude-plugin/plugin.json", "hooks/hooks.json", "hooks/register.ts"} {
		if b, err := os.ReadFile(filepath.Join(dir, name)); err != nil || len(b) == 0 {
			t.Errorf("%s: %v", name, err)
		}
	}
	args := strings.Join(Args(ai.Request{PluginDir: dir, MCPConfig: "{}", OnlyMCPConfig: true}), " ")
	if !strings.Contains(args, "--plugin-dir "+dir) || !slices.Contains(strings.Fields(args), "--strict-mcp-config") {
		t.Errorf("args=%s", args)
	}
}
