package config

import (
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/gopherconjp/assie/internal/pkg/schedule"

	"go.yaml.in/yaml/v3"

	"github.com/google/go-cmp/cmp"
)

func write(t *testing.T, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestLoad(t *testing.T) {
	t.Parallel()
	t.Run("fills defaults", func(t *testing.T) {
		t.Parallel()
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
	})

	t.Run("validates", func(t *testing.T) {
		t.Parallel()
		_, err := Load(write(t, "{}"))
		if err == nil {
			t.Fatal("want error")
		}
		for _, want := range []string{"guild_id", "owner_id", "workdir"} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("error %q missing %q", err, want)
			}
		}
	})

	t.Run("mistyped routine value breaks only that routine", func(t *testing.T) {
		t.Parallel()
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
	})

	t.Run("example config loads", func(t *testing.T) {
		t.Parallel()
		c, err := Load(filepath.Join("..", "..", "..", "config.example.yaml"))
		if err != nil {
			t.Fatal(err)
		}
		if len(c.Routines) == 0 || len(c.ContextCommands) == 0 || c.Purpose == "" {
			t.Errorf("example config lost sections: %+v", c)
		}
	})

	t.Run("makes state dir absolute", func(t *testing.T) {
		t.Parallel()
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
	})

	t.Run("member IDs are user IDs", func(t *testing.T) {
		t.Parallel()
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
	})

	t.Run("reads watch", func(t *testing.T) {
		t.Parallel()
		home, err := os.UserHomeDir()
		if err != nil {
			t.Fatal(err)
		}
		c, err := Load(write(t, "discord: {guild_id: g, owner_id: o}\nclaude: {workdir: /w}\nwatch: {url: 'https://x.test/', label: l, plist: ~/l.plist}\n"))
		if err != nil {
			t.Fatal(err)
		}
		if want := (Watch{URL: "https://x.test/", Label: "l", Plist: filepath.Join(home, "l.plist")}); c.Watch != want {
			t.Errorf("watch=%+v", c.Watch)
		}
	})

	t.Run("checks context commands", func(t *testing.T) {
		t.Parallel()
		base := "discord: {guild_id: g, owner_id: o}\nclaude: {workdir: /w}\ncontext_commands:\n  - "
		for body, ok := range map[string]bool{"{name: a, run: [ls]}": true, "{name: a}": false, "{run: [ls]}": false} {
			if _, err := Load(write(t, base+body)); (err == nil) != ok {
				t.Errorf("%s: err=%v", body, err)
			}
		}
	})

	t.Run("remembers absolute path", func(t *testing.T) {
		t.Parallel()
		p, err := filepath.EvalSymlinks(write(t, "discord: {guild_id: g, owner_id: o}\nclaude: {workdir: /w, parallel: 5}\n"))
		if err != nil {
			t.Fatal(err)
		}
		wd, err := os.Getwd()
		if err != nil {
			t.Fatal(err)
		}
		cwd, err := filepath.EvalSymlinks(wd)
		if err != nil {
			t.Fatal(err)
		}
		relative, err := filepath.Rel(cwd, p)
		if err != nil {
			t.Fatal(err)
		}
		want, err := filepath.Abs(relative)
		if err != nil {
			t.Fatal(err)
		}
		c, err := Load(relative)
		if err != nil {
			t.Fatal(err)
		}
		if c.Path != want {
			t.Errorf("path=%q, want %q", c.Path, want)
		}
		if c.Claude.Parallel != 5 {
			t.Errorf("parallel=%d", c.Claude.Parallel)
		}
	})

	t.Run("reports unreadable file", func(t *testing.T) {
		t.Parallel()
		for _, c := range []struct{ name, path, want string }{{"missing file", filepath.Join(t.TempDir(), "none"), "read config"}, {"broken file", write(t, "discord: [broken"), "parse config"}} {
			if _, err := Load(c.path); err == nil || !strings.Contains(err.Error(), c.want) {
				t.Errorf("%s: %v", c.name, err)
			}
		}
	})
}

func TestGuests_Answered(t *testing.T) {
	t.Parallel()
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

func TestConfig_validate(t *testing.T) {
	t.Parallel()
	for parallel, ok := range map[int]bool{1: true, -1: false} {
		c := Config{Discord: Discord{GuildID: "g", OwnerID: "o"}, Claude: Claude{Workdir: "/w", Parallel: parallel}}
		if err := c.validate(); (err == nil) != ok {
			t.Errorf("parallel=%d: %v", parallel, err)
		}
	}
	for url, ok := range map[string]bool{"": true, "https://x.test/": true, "http://x.test/": false, "x.test": false} {
		c := Config{Discord: Discord{GuildID: "g", OwnerID: "o"}, Claude: Claude{Workdir: "/w"}, Watch: Watch{URL: url}}
		if err := c.validate(); (err == nil) != ok {
			t.Errorf("%q: err=%v", url, err)
		} else if err != nil && !strings.Contains(err.Error(), "watch.url") {
			t.Errorf("%q: the setting to fix is missing: %v", url, err)
		}
	}
}

func TestForClient(t *testing.T) {
	t.Setenv("HOME", "/home/x")
	t.Setenv(StateDirEnv, "")
	if got, want := ForClient().FetchSocket(), filepath.Join("/home/x", ".local/state/assie/fetch.sock"); got != want {
		t.Errorf("default: got %q want %q", got, want)
	}
	t.Setenv(StateDirEnv, "/state")
	if got := ForClient().FetchSocket(); got != "/state/fetch.sock" {
		t.Errorf("env: got %q", got)
	}
	want, err := filepath.Abs("state")
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv(StateDirEnv, "state")
	if got := ForClient().StateDir; got != want {
		t.Errorf("relative: got %q, want %q", got, want)
	}
}

func TestConfig_ApplyDefaults(t *testing.T) {
	t.Run("fills empty", func(t *testing.T) {
		t.Setenv("HOME", "/home/x")
		var c Config
		c.ApplyDefaults()
		want := Config{Discord: Discord{TokenEnv: "DISCORD_TOKEN", Guests: Guests{PerPerson: 10, Total: 30}}, Claude: Claude{Bin: "claude", ReaderModel: "haiku", ReflectorModel: "sonnet", AgentModel: "opus", PermissionMode: "default", Timeout: 20 * time.Minute, RotateAt: 0.5, Parallel: 3}, Reflect: Reflect{Quiet: 15 * time.Second, MaxWait: 5 * time.Minute}, Board: Board{ExpireAfter: 72 * time.Hour}, Watch: Watch{Label: "jp.gophercon.assie", Plist: "/home/x/Library/LaunchAgents/jp.gophercon.assie.plist"}, StateDir: "/home/x/.local/state/assie"}
		if diff := cmp.Diff(want, c); diff != "" {
			t.Errorf("(-want +got):\n%s", diff)
		}
	})

	t.Run("keeps configured", func(t *testing.T) {
		t.Setenv("HOME", "/home/x")
		configured := func() Config {
			return Config{Discord: Discord{TokenEnv: "T", Guests: Guests{Answer: new(false), PerPerson: 1, Total: 2}}, Claude: Claude{Bin: "b", ReaderModel: "r", ReflectorModel: "f", AgentModel: "a", Workdir: "/w", PermissionMode: "plan", Timeout: time.Second, AskPermission: new(false), RotateAt: 0.9, Parallel: 1}, Reflect: Reflect{Quiet: time.Second, MaxWait: 2 * time.Second}, Board: Board{ExpireAfter: time.Hour}, Watch: Watch{URL: "https://w", Label: "l", Plist: "/p"}, StateDir: "/s"}
		}
		c := configured()
		c.ApplyDefaults()
		if diff := cmp.Diff(configured(), c); diff != "" {
			t.Errorf("(-want +got):\n%s", diff)
		}
	})
}

func Test_expandHome(t *testing.T) {
	t.Setenv("HOME", "/home/x")
	for in, want := range map[string]string{"~": "/home/x", "~/w": "/home/x/w", "~other/w": "~other/w", "/w": "/w", "": ""} {
		if got := expandHome(in); got != want {
			t.Errorf("expandHome(%q)=%q want %q", in, got, want)
		}
	}
}

func TestClaude_AsksPermission(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		set  *bool
		want bool
	}{{nil, true}, {new(true), true}, {new(false), false}} {
		if got := (Claude{AskPermission: c.set}).AsksPermission(); got != c.want {
			t.Errorf("want %v, got %v", c.want, got)
		}
	}
}

func TestConfig_Agent(t *testing.T) {
	t.Parallel()
	c := Config{Claude: Claude{Bin: "claude", Workdir: "/w", Timeout: time.Hour, AskPermission: new(false)}, StateDir: "/s", Path: "/c/config.yaml"}
	want := Agent{StateDir: "/s", Workdir: "/w", Timeout: time.Hour}
	if got := c.Agent(); got != want {
		t.Errorf("got %+v, want %+v", got, want)
	}
	c.Claude.AskPermission = nil
	if !c.Agent().AsksPermission {
		t.Error("asks unless told otherwise")
	}
}

func TestConfig_Limits(t *testing.T) {
	t.Parallel()
	c := Config{StateDir: "/s", Path: "/c/config.yaml", Claude: Claude{Bin: "/b/claude", Workdir: "/w"}}
	if got, want := c.Limits(), (Limits{StateDir: "/s", Path: "/c/config.yaml", Bin: "/b/claude", Workdir: "/w"}); got != want {
		t.Errorf("limits=%+v", got)
	}
}

func TestConfig_Talks(t *testing.T) {
	t.Parallel()
	c := Config{Discord: Discord{GuildID: "g"}, Claude: Claude{Timeout: time.Hour, RotateAt: 0.5}}
	if got, want := c.Talks(), (Talks{GuildID: "g", Timeout: time.Hour, RotateAt: 0.5}); got != want {
		t.Errorf("got %+v, want %+v", got, want)
	}
}

func TestConfig_Settings(t *testing.T) {
	t.Parallel()
	c := Config{Claude: Claude{AgentModel: "opus", AllowedTools: []string{"Read"}, PermissionMode: "plan"}, StateDir: "/s", Path: "/c.yaml"}
	if diff := cmp.Diff(Settings{StateDir: "/s", AgentModel: "opus", Path: "/c.yaml", AllowedTools: []string{"Read"}, PermissionMode: "plan"}, c.Settings()); diff != "" {
		t.Error(diff)
	}
}

func TestConfig_Roster(t *testing.T) {
	t.Parallel()
	c := Config{Discord: Discord{OwnerID: "1", MemberIDs: []string{"2"}}}
	if diff := cmp.Diff(Roster{OwnerID: "1", MemberIDs: []string{"2"}, GuestsAnswered: true}, c.Roster()); diff != "" {
		t.Errorf("(-want +got):\n%s", diff)
	}
	c.Discord.Guests.Answer = new(false)
	if c.Roster().GuestsAnswered {
		t.Error("guests are not answered")
	}
}

func TestConfig_Digest(t *testing.T) {
	t.Parallel()
	c := Config{Claude: Claude{ReaderModel: "haiku", ReflectorModel: "sonnet", Workdir: "/w"}, Reflect: Reflect{Quiet: time.Second, MaxWait: time.Minute}, Purpose: "目的", StateDir: "/s", ContextCommands: []ContextCommand{{Name: "issues"}}}
	if got, want := c.Digest(), (Digest{StateDir: "/s", Quiet: time.Second, MaxWait: time.Minute, ReaderModel: "haiku", ReflectorModel: "sonnet", Purpose: "目的", ContextCommands: []ContextCommand{{Name: "issues"}}, Workdir: "/w"}); !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v, want %+v", got, want)
	}
}

func TestPaths_RoutinesPath(t *testing.T) {
	t.Parallel()
	if got := (Paths{StateDir: "/s"}).RoutinesPath(); got != "/s/routines.yaml" {
		t.Errorf("got %q", got)
	}
}

func TestPaths_FetchSocket(t *testing.T) {
	t.Parallel()
	if got := (Paths{StateDir: "/s"}).FetchSocket(); got != "/s/fetch.sock" {
		t.Errorf("got %q", got)
	}
}

func TestPaths_QuerySocket(t *testing.T) {
	t.Parallel()
	if got := (Paths{StateDir: "/s"}).QuerySocket(); got != "/s/query.sock" {
		t.Errorf("got %q", got)
	}
}

func TestPaths_PermissionSocket(t *testing.T) {
	t.Parallel()
	if got := (Paths{StateDir: "/s"}).PermissionSocket(); got != "/s/permission.sock" {
		t.Errorf("got %q", got)
	}
}

func TestRoutine_Schedule(t *testing.T) {
	t.Parallel()
	t.Run("spec", func(t *testing.T) {
		t.Parallel()
		cases := []struct {
			r    Routine
			want schedule.Spec
		}{
			{Routine{Every: time.Hour}, schedule.Spec{Every: time.Hour}},
			{Routine{AfterGap: time.Hour}, schedule.Spec{AfterGap: time.Hour}},
			{Routine{At: "9:05"}, schedule.Spec{Hour: 9, Minute: 5}},
			{Routine{At: "23:30", Days: []int{0, 6}}, schedule.Spec{Hour: 23, Minute: 30, Days: []time.Weekday{time.Sunday, time.Saturday}}},
		}
		for _, c := range cases {
			c.r.Name, c.r.Prompt = "a", "p"
			got, err := c.r.Schedule()
			if err != nil {
				t.Errorf("%+v: %v", c.r, err)
			}
			if diff := cmp.Diff(c.want, got); diff != "" {
				t.Errorf("%+v (-want +got):\n%s", c.r, diff)
			}
		}
	})

	t.Run("reports mistakes", func(t *testing.T) {
		t.Parallel()
		cases := []struct {
			name string
			r    Routine
			want string
		}{
			{"every", Routine{Name: "a", Prompt: "p", Every: time.Hour}, ""},
			{"every at the minimum", Routine{Name: "a", Prompt: "p", Every: 5 * time.Minute}, ""},
			{"at", Routine{Name: "a", Prompt: "p", At: "09:00"}, ""},
			{"no name", Routine{Prompt: "p", Every: time.Hour}, "name and prompt"},
			{"no prompt", Routine{Name: "a", Every: time.Hour}, "name and prompt"},
			{"neither", Routine{Name: "a", Prompt: "p"}, "exactly one"},
			{"both", Routine{Name: "a", Prompt: "p", Every: time.Hour, At: "09:00"}, "exactly one"},
			{"after_gap", Routine{Name: "a", Prompt: "p", AfterGap: 5 * time.Minute}, ""},
			{"after_gap too short", Routine{Name: "a", Prompt: "p", AfterGap: 5*time.Minute - 1}, "after_gap must be at least 5m"},
			{"negative after_gap", Routine{Name: "a", Prompt: "p", AfterGap: -time.Hour}, "after_gap must be at least 5m"},
			{"after_gap with every", Routine{Name: "a", Prompt: "p", AfterGap: time.Hour, Every: time.Hour}, "exactly one of every, at or after_gap"},
			{"after_gap with at", Routine{Name: "a", Prompt: "p", AfterGap: time.Hour, At: "09:00"}, "exactly one"},
			{"all three", Routine{Name: "a", Prompt: "p", AfterGap: time.Hour, Every: time.Hour, At: "09:00"}, "exactly one"},
			{"days on after_gap", Routine{Name: "a", Prompt: "p", AfterGap: time.Hour, Days: []int{1}}, `"a": days needs at`},
			{"too often", Routine{Name: "a", Prompt: "p", Every: 5*time.Minute - 1}, "at least 5m"},
			{"negative", Routine{Name: "a", Prompt: "p", Every: -time.Hour}, "at least 5m"},
			{"bad time", Routine{Name: "a", Prompt: "p", At: "9 o'clock"}, "HH:MM"},
			{"every weekday", Routine{Name: "a", Prompt: "p", At: "09:00", Days: []int{0, 1, 2, 3, 4, 5, 6}}, ""},
			{"Sunday as 7", Routine{Name: "a", Prompt: "p", At: "09:00", Days: []int{1, 7}}, `"a": days must be 0 (Sunday) to 6 (Saturday), got 7`},
			{"negative day", Routine{Name: "a", Prompt: "p", At: "09:00", Days: []int{-1}}, "got -1"},
			{"days on every", Routine{Name: "a", Prompt: "p", Every: time.Hour, Days: []int{1}}, `"a": days needs at`},
		}
		for _, c := range cases {
			_, err := c.r.Schedule()
			if c.want == "" {
				if err != nil {
					t.Errorf("%s: %v", c.name, err)
				}
				continue
			}
			if err == nil || !strings.Contains(err.Error(), c.want) || strings.Contains(err.Error(), "\n") {
				t.Errorf("%s: want only %q, got %v", c.name, c.want, err)
			}
		}
	})
}

func TestLoadRoutines(t *testing.T) {
	t.Parallel()
	if rs, err := LoadRoutines(filepath.Join(t.TempDir(), "none")); rs != nil || err != nil {
		t.Errorf("missing file: %v %v", rs, err)
	}
	for _, c := range []struct{ name, path, want string }{{"directory", t.TempDir(), "read routines"}, {"broken file", write(t, "[broken"), "parse"}} {
		if _, err := LoadRoutines(c.path); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v", c.name, err)
		}
	}
	rs, err := LoadRoutines(write(t, "- {name: a, at: \"09:00\", days: [1], prompt: p}\n"))
	if err != nil {
		t.Fatal(err)
	}
	want := []Routine{{Name: "a", At: "09:00", Days: []int{1}, Prompt: "p"}}
	if diff := cmp.Diff(want, rs, cmp.AllowUnexported(Routine{})); diff != "" {
		t.Errorf("(-want +got):\n%s", diff)
	}
}
