package config

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"gopkg.in/yaml.v3"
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
	if !strings.HasSuffix(c.StateDir, ".local/state/assie") || strings.HasPrefix(c.StateDir, "~") {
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
			_, err := rs[i].Schedule()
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

func TestMemberIDsAreUserIDs(t *testing.T) {
	load := func(discord string) (*Config, error) {
		return Load(write(t, "discord: {guild_id: \"1\", owner_id: \"2\""+discord+"}\nclaude: {workdir: /tmp/w}\n"))
	}
	if c, err := load(""); err != nil || len(c.Discord.MemberIDs) != 0 {
		t.Errorf("no one may ask by default: %+v err=%v", c, err)
	}
	if c, err := load(`, member_ids: ["21", 1234567890123456789]`); err != nil || !slices.Equal(c.Discord.MemberIDs, []string{"21", "1234567890123456789"}) {
		t.Errorf("config=%+v err=%v", c, err)
	}
	for _, bad := range []string{"alice", "<@21>", "@everyone", ""} {
		if _, err := load(`, member_ids: ["21", "` + bad + `"]`); err == nil || !strings.Contains(err.Error(), "discord.member_ids") {
			t.Errorf("%q: err=%v", bad, err)
		}
	}
}

func TestGuestsAreAnsweredUnlessTurnedOff(t *testing.T) {
	for given, want := range map[string]bool{"": true, "answer: true": true, "answer: false": false} {
		var c Config
		if err := yaml.Unmarshal([]byte("discord: {guests: {"+given+"}}"), &c); err != nil || c.Discord.Guests.Answered() != want {
			t.Errorf("%q: answered=%v err=%v", given, c.Discord.Guests.Answered(), err)
		}
	}
	c := Config{Discord: Discord{GuildID: "g", OwnerID: "o", Guests: Guests{PerPerson: -1}}, Claude: Claude{Workdir: "/w"}}
	if err := c.validate(); err == nil || !strings.Contains(err.Error(), "discord.guests") {
		t.Errorf("err=%v", err)
	}
}

func TestWatchURLMustBeHTTPS(t *testing.T) {
	for url, ok := range map[string]bool{"": true, "https://x.test/": true, "http://x.test/": false, "x.test": false} {
		c := Config{Discord: Discord{GuildID: "g", OwnerID: "o"}, Claude: Claude{Workdir: "/w"}, Watch: Watch{URL: url}}
		if err := c.validate(); (err == nil) != ok {
			t.Errorf("%q: err=%v", url, err)
		} else if err != nil && !strings.Contains(err.Error(), "watch.url") {
			t.Errorf("%q: the setting to fix is missing: %v", url, err)
		}
	}
}

func TestLoadReadsWatch(t *testing.T) {
	t.Setenv("HOME", "/home/x")
	c, err := Load(write(t, "discord: {guild_id: g, owner_id: o}\nclaude: {workdir: /w}\nwatch: {url: 'https://x.test/', label: l, plist: ~/l.plist}\n"))
	if err != nil {
		t.Fatal(err)
	}
	if want := (Watch{URL: "https://x.test/", Label: "l", Plist: "/home/x/l.plist"}); c.Watch != want {
		t.Errorf("watch=%+v", c.Watch)
	}
}
