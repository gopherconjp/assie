package claude

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestLimitsOnlyKeepsDenyAndAsk(t *testing.T) {
	config, work := t.TempDir(), t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", config)
	if got, err := LimitsOnly(work); got != `{"permissions":{}}` || err != nil {
		t.Errorf("without settings: %s err=%v", got, err)
	}
	if err := os.Mkdir(filepath.Join(work, ".claude"), 0o700); err != nil {
		t.Fatal(err)
	}
	put := func(path, body string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	put(filepath.Join(config, "settings.json"), `{"model":"x","permissions":{"allow":["Bash(rm *)"],"deny":["Read(/keys/**)","Read(~/.ssh/**)","Bash(/bin/rm *)"]}}`)
	put(filepath.Join(work, ".claude", "settings.json"), `{"hooks":{},"permissions":{"deny":["Read(./.env)","Edit(/private/**)"],"ask":["Read(//abs/**)"]}}`)
	put(filepath.Join(work, ".claude", "settings.local.json"), `{"permissions":{"ask":["WebSearch"]}}`)
	want := `{"permissions":{"deny":["Read(/` + config + `/keys/**)","Read(~/.ssh/**)","Bash(/bin/rm *)","Read(./.env)","Edit(/` + work + `/private/**)"],"ask":["Read(//abs/**)","WebSearch"]}}`
	if got, err := LimitsOnly(work); got != want || err != nil {
		t.Errorf("got %s\nwant %s\nerr=%v", got, want, err)
	}
	put(filepath.Join(work, ".claude", "settings.local.json"), `{broken`)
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

func TestEnvironKeepsOnlyNamedVariables(t *testing.T) {
	t.Setenv("ASSIE_TEST_SECRET", "x")
	t.Setenv("LANG", "ja_JP.UTF-8")
	if env := (Request{Env: []string{"A=1"}}).environ(); !slices.Contains(env, "ASSIE_TEST_SECRET=x") || !slices.Contains(env, "A=1") {
		t.Errorf("the environment must be inherited by default: %q", env)
	}
	if env := (Request{Env: []string{"A=1"}, KeepEnv: []string{"LANG"}}).environ(); len(env) != 2 || !slices.Contains(env, "LANG=ja_JP.UTF-8") || !slices.Contains(env, "A=1") {
		t.Errorf("env=%q", env)
	}
}
