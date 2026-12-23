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

func TestMistypedRoutineValueBreaksOnlyThatRoutine(t *testing.T) {
	items := "- {name: a, every: 30min, prompt: x}\n- {name: b, at: \"09:00\", days: [mon], prompt: x}\n- {name: c, every: 5, prompt: x}\n- d\n- {name: e, every: 1h, prompt: x}\n"
	c, err := Load(write(t, "discord: {guild_id: \"1\", owner_id: \"2\"}\nclaude: {workdir: /tmp/w}\nroutines:\n"+items))
	if err != nil {
		t.Fatalf("a mistyped routine value must not stop the daemon: %v", err)
	}
	fromFile, err := LoadRoutines(write(t, items))
	if err != nil {
		t.Fatalf("a mistyped routine value must not drop the whole file: %v", err)
	}
	wants := [][]string{
		{`routine "a": cannot`, "cannot unmarshal !!str `30min`"},
		{`routine "b": cannot`, "cannot unmarshal !!str `mon`"},
		{`routine "c": cannot`, "cannot unmarshal !!int `5`"},
		{`routine "": cannot`, "cannot unmarshal !!str `d`"},
		nil,
	}
	for _, rs := range [][]Routine{c.Routines, fromFile} {
		if len(rs) != len(wants) {
			t.Fatalf("routines=%+v", rs)
		}
		for i, want := range wants {
			err := rs[i].Validate()
			if want == nil {
				if err != nil {
					t.Errorf("routine %d: %v", i, err)
				}
				continue
			}
			if err == nil || !strings.HasPrefix(err.Error(), want[0]) || !strings.Contains(err.Error(), want[1]) || strings.Contains(err.Error(), "\n") {
				t.Errorf("routine %d: want only %q, got %v", i, want, err)
			}
		}
	}
}

func TestRoutineKey(t *testing.T) {
	morning := Routine{Name: "確認", At: "09:00", Days: []int{1, 5}, Prompt: "x"}
	same := Routine{Name: "確認", At: "9:00", Days: []int{5, 1, 1}, Prompt: "言い回しを変えた"}
	differ := []Routine{
		{Name: "確認", At: "21:00", Days: []int{1, 5}},
		{Name: "確認", At: "09:00", Days: []int{1}},
		{Name: "確認", At: "09:00"},
		{Name: "確認", Every: 9 * time.Hour},
		{Name: "別の確認", At: "09:00", Days: []int{1, 5}},
	}
	if same.Key() != morning.Key() {
		t.Errorf("key %q, want %q", same.Key(), morning.Key())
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
