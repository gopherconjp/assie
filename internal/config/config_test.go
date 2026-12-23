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
	_, err := Load(write(t, "{}"))
	if err == nil {
		t.Fatal("want error")
	}
	for _, want := range []string{"guild_id", "owner_id", "workdir"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q missing %q", err, want)
		}
	}
}

func TestLoadKeepsBrokenRoutines(t *testing.T) {
	c, err := Load(write(t, `
discord: {guild_id: "1", owner_id: "2"}
claude: {workdir: /tmp/w}
routines:
  - {name: a, every: 1m, prompt: x}
  - {name: b, every: 1h, prompt: x}
`))
	if err != nil {
		t.Fatalf("a broken routine must not stop the daemon: %v", err)
	}
	if len(c.Routines) != 2 || c.Routines[0].Validate() == nil || c.Routines[1].Validate() != nil {
		t.Errorf("routines=%+v", c.Routines)
	}
}

func TestRoutineKey(t *testing.T) {
	morning := Routine{Name: "確認", At: "09:00", Days: []int{1, 5}, Prompt: "x"}
	same := []Routine{
		{Name: "確認", At: "9:00", Days: []int{5, 1, 1}, Prompt: "言い回しを変えた"},
	}
	differ := []Routine{
		{Name: "確認", At: "21:00", Days: []int{1, 5}},
		{Name: "確認", At: "09:00", Days: []int{1}},
		{Name: "確認", At: "09:00"},
		{Name: "確認", Every: 9 * time.Hour},
		{Name: "別の確認", At: "09:00", Days: []int{1, 5}},
	}
	for _, r := range same {
		if r.Key() != morning.Key() {
			t.Errorf("%+v: key %q, want %q", r, r.Key(), morning.Key())
		}
	}
	for _, r := range differ {
		if r.Key() == morning.Key() {
			t.Errorf("%+v must differ from %q", r, morning.Key())
		}
	}
	daily, every := Routine{Name: "a", At: "09:00"}, Routine{Name: "a", At: "09:00", Days: []int{6, 5, 4, 3, 2, 1, 0}}
	if daily.Key() != every.Key() || daily.Key() != "at=09:00 a" {
		t.Errorf("every weekday is daily: %q, %q", daily.Key(), every.Key())
	}
	if got := (Routine{Name: "at=09:00 a", Every: 4 * time.Hour}).Key(); got != "every=4h0m0s at=09:00 a" {
		t.Errorf("key=%q", got)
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
