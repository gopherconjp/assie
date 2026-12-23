package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func write(t *testing.T, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestLoadDefaults(t *testing.T) {
	c, err := Load(write(t, `
discord: {guild_id: "1", owner_id: "2"}
claude: {workdir: /tmp/w}
routines:
  - {name: mail, every: 4h, prompt: "/sync"}
`))
	if err != nil {
		t.Fatal(err)
	}
	if c.Discord.TokenEnv != "DISCORD_TOKEN" || c.Claude.ReaderModel != "haiku" || c.Reflect.Quiet != 15*time.Second {
		t.Errorf("defaults: %+v", c)
	}
	if c.Routines[0].Every != 4*time.Hour {
		t.Errorf("every: %v", c.Routines[0].Every)
	}
	if !strings.HasSuffix(c.StateDir, ".local/state/discord-agent") || strings.HasPrefix(c.StateDir, "~") {
		t.Errorf("state dir: %s", c.StateDir)
	}
}

func TestLoadValidates(t *testing.T) {
	_, err := Load(write(t, `
routines:
  - {name: a, every: 1m, prompt: x}
  - {name: b, at: "25:00", prompt: x}
  - {name: c, every: 1h, at: "09:00", prompt: x}
`))
	if err == nil {
		t.Fatal("want error")
	}
	for _, want := range []string{"guild_id", "owner_id", "workdir", "at least 5m", "HH:MM", "exactly one"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q missing %q", err, want)
		}
	}
}

func TestExampleConfigLoads(t *testing.T) {
	c, err := Load(filepath.Join("..", "..", "config.example.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if len(c.Routines) == 0 || len(c.ContextCommands) == 0 || c.Purpose == "" {
		t.Errorf("example config lost sections: %+v", c)
	}
}

func TestLoadMakesStateDirAbsolute(t *testing.T) {
	cwd := t.TempDir()
	t.Chdir(cwd)
	c, err := Load(write(t, `
discord: {guild_id: "1", owner_id: "2"}
claude: {workdir: /tmp/w}
state_dir: state
`))
	if err != nil {
		t.Fatal(err)
	}
	want, err := filepath.Abs("state")
	if err != nil {
		t.Fatal(err)
	}
	if c.StateDir != want {
		t.Errorf("state dir: got %s, want %s", c.StateDir, want)
	}
	t.Setenv(StateDirEnv, "state")
	if got := ForClient().StateDir; got != want {
		t.Errorf("client state dir: got %s, want %s", got, want)
	}
}
