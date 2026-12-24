package config

import (
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/gopherconjp/assie/internal/schedule"
)

func TestApplyDefaultsFillsEmpty(t *testing.T) {
	t.Setenv("HOME", "/home/x")
	var c Config
	c.ApplyDefaults()
	want := Config{
		Discord: Discord{TokenEnv: "DISCORD_TOKEN", Guests: Guests{PerPerson: 10, Total: 30}},
		Claude: Claude{
			Bin: "claude", ReaderModel: "haiku", ReflectorModel: "sonnet", AgentModel: "opus",
			PermissionMode: "default", Timeout: 20 * time.Minute, RotateAt: 0.5,
		},
		Reflect:  Reflect{Quiet: 15 * time.Second, MaxWait: 5 * time.Minute},
		Board:    Board{ExpireAfter: 72 * time.Hour},
		Watch:    Watch{Label: "jp.gophercon.assie", Plist: "/home/x/Library/LaunchAgents/jp.gophercon.assie.plist"},
		StateDir: "/home/x/.local/state/assie",
	}
	if !reflect.DeepEqual(c, want) {
		t.Errorf("got %+v\nwant %+v", c, want)
	}
}

func TestApplyDefaultsKeepsConfigured(t *testing.T) {
	t.Setenv("HOME", "/home/x")
	configured := func() Config {
		return Config{
			Discord: Discord{TokenEnv: "T", Guests: Guests{Answer: new(false), PerPerson: 1, Total: 2}},
			Claude: Claude{
				Bin: "b", ReaderModel: "r", ReflectorModel: "f", AgentModel: "a", Workdir: "/w",
				PermissionMode: "plan", Timeout: time.Second, AskPermission: new(false), RotateAt: 0.9,
			},
			Reflect:  Reflect{Quiet: time.Second, MaxWait: 2 * time.Second},
			Board:    Board{ExpireAfter: time.Hour},
			Watch:    Watch{URL: "https://w", Label: "l", Plist: "/p"},
			StateDir: "/s",
		}
	}
	c := configured()
	c.ApplyDefaults()
	if want := configured(); !reflect.DeepEqual(c, want) {
		t.Errorf("got %+v\nwant %+v", c, want)
	}
}

func TestExpandHome(t *testing.T) {
	t.Setenv("HOME", "/home/x")
	for in, want := range map[string]string{"~": "/home/x", "~/w": "/home/x/w", "~other/w": "~other/w", "/w": "/w", "": ""} {
		if got := expandHome(in); got != want {
			t.Errorf("expandHome(%q)=%q want %q", in, got, want)
		}
	}
}

func TestAsksPermissionUnlessTurnedOff(t *testing.T) {
	for _, c := range []struct {
		set  *bool
		want bool
	}{{nil, true}, {new(true), true}, {new(false), false}} {
		if got := (Claude{AskPermission: c.set}).AsksPermission(); got != c.want {
			t.Errorf("want %v, got %v", c.want, got)
		}
	}
}

func TestStatePaths(t *testing.T) {
	p := Paths{StateDir: "/s"}
	got := []string{p.RoutinesPath(), p.FetchSocket(), p.QuerySocket(), p.PermissionSocket()}
	want := []string{"/s/routines.yaml", "/s/fetch.sock", "/s/query.sock", "/s/permission.sock"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %v", got)
	}
}

func TestRoutineScheduleReportsMistakes(t *testing.T) {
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
}

func TestRoutineSchedule(t *testing.T) {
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
		if got, err := c.r.Schedule(); err != nil || !reflect.DeepEqual(got, c.want) {
			t.Errorf("%+v: got %+v %v, want %+v", c.r, got, err, c.want)
		}
	}
}

func TestLoadChecksContextCommands(t *testing.T) {
	base := "discord: {guild_id: g, owner_id: o}\nclaude: {workdir: /w}\ncontext_commands:\n  - "
	for body, ok := range map[string]bool{"{name: a, run: [ls]}": true, "{name: a}": false, "{run: [ls]}": false} {
		if _, err := Load(write(t, base+body)); (err == nil) != ok {
			t.Errorf("%s: err=%v", body, err)
		}
	}
}

func TestLoadRemembersAbsolutePath(t *testing.T) {
	p := write(t, "discord: {guild_id: g, owner_id: o}\nclaude: {workdir: /w}\n")
	t.Chdir(filepath.Dir(p))
	c, err := Load(filepath.Base(p))
	if err != nil {
		t.Fatal(err)
	}
	if !filepath.IsAbs(c.Path) || filepath.Base(c.Path) != filepath.Base(p) {
		t.Errorf("path=%q", c.Path)
	}
}

func TestLoadReportsUnreadableFile(t *testing.T) {
	if _, err := Load(filepath.Join(t.TempDir(), "none")); err == nil || !strings.Contains(err.Error(), "read config") {
		t.Errorf("missing file: %v", err)
	}
	if _, err := Load(write(t, "discord: [broken")); err == nil || !strings.Contains(err.Error(), "parse config") {
		t.Errorf("broken file: %v", err)
	}
}

func TestLoadRoutines(t *testing.T) {
	if rs, err := LoadRoutines(filepath.Join(t.TempDir(), "none")); rs != nil || err != nil {
		t.Errorf("missing file: %v %v", rs, err)
	}
	if _, err := LoadRoutines(t.TempDir()); err == nil || !strings.Contains(err.Error(), "read routines") {
		t.Errorf("directory: %v", err)
	}
	if _, err := LoadRoutines(write(t, "[broken")); err == nil || !strings.Contains(err.Error(), "parse") {
		t.Errorf("broken file: %v", err)
	}
	rs, err := LoadRoutines(write(t, "- {name: a, at: \"09:00\", days: [1], prompt: p}\n"))
	if want := []Routine{{Name: "a", At: "09:00", Days: []int{1}, Prompt: "p"}}; err != nil || !reflect.DeepEqual(rs, want) {
		t.Errorf("got %+v %v", rs, err)
	}
}
