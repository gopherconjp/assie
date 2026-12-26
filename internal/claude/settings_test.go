package claude

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLimitsOnly(t *testing.T) {
	config, work := t.TempDir(), t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", config)
	if got, err := LimitsOnly(work); got != `{"permissions":{}}` || err != nil {
		t.Errorf("without settings: %s err=%v", got, err)
	}
	if err := os.Mkdir(filepath.Join(work, ".claude"), 0o700); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(config, "settings.json"), `{"model":"x","permissions":{"allow":["Bash(rm *)"],"deny":["Read(/keys/**)","Read(~/.ssh/**)","Bash(/bin/rm *)"]}}`)
	write(t, filepath.Join(work, ".claude", "settings.json"), `{"hooks":{},"permissions":{"deny":["Read(./.env)","Edit(/private/**)"],"ask":["Read(//abs/**)"]}}`)
	write(t, filepath.Join(work, ".claude", "settings.local.json"), `{"permissions":{"ask":["WebSearch"]}}`)
	want := `{"permissions":{"deny":["Read(/` + config + `/keys/**)","Read(~/.ssh/**)","Bash(/bin/rm *)","Read(./.env)","Edit(/` + work + `/private/**)"],"ask":["Read(//abs/**)","WebSearch"]}}`
	if got, err := LimitsOnly(work); got != want || err != nil {
		t.Errorf("got %s\nwant %s\nerr=%v", got, want, err)
	}
	write(t, filepath.Join(work, ".claude", "settings.local.json"), `{broken`)
	if got, err := LimitsOnly(work); err == nil {
		t.Errorf("limits that cannot be read must not be dropped silently: %s", got)
	}
}

func TestConfigDir(t *testing.T) {
	t.Setenv("HOME", "/home/u")
	for env, want := range map[string]string{"": "/home/u/.claude", "/etc/claude": "/etc/claude"} {
		t.Setenv("CLAUDE_CONFIG_DIR", env)
		if got, err := ConfigDir(); got != want || err != nil {
			t.Errorf("%q: dir=%q err=%v", env, got, err)
		}
	}
	t.Setenv("CLAUDE_CONFIG_DIR", "relative")
	if got, err := ConfigDir(); err == nil {
		t.Errorf("claude resolves it from another directory: %q", got)
	}
}
