package config

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestApplyDefaultsFillsEmpty(t *testing.T) {
	t.Setenv("HOME", "/home/x")
	var c Config
	c.ApplyDefaults()
	want := Config{
		Discord: Discord{TokenEnv: "DISCORD_TOKEN"},
		Claude: Claude{
			Bin: "claude", ReaderModel: "haiku", ReflectorModel: "sonnet", AgentModel: "opus",
			PermissionMode: "default", Timeout: 20 * time.Minute, AskPermission: new(true), RotateAt: 0.5,
		},
		Reflect:  Reflect{Quiet: 15 * time.Second, MaxWait: 5 * time.Minute},
		Board:    Board{ExpireAfter: 72 * time.Hour},
		StateDir: "/home/x/.local/state/discord-agent",
	}
	if !reflect.DeepEqual(c, want) {
		t.Errorf("got %+v\nwant %+v", c, want)
	}
}

func TestApplyDefaultsKeepsConfigured(t *testing.T) {
	t.Setenv("HOME", "/home/x")
	configured := func() Config {
		return Config{
			Discord: Discord{TokenEnv: "T"},
			Claude: Claude{
				Bin: "b", ReaderModel: "r", ReflectorModel: "f", AgentModel: "a", Workdir: "/w",
				PermissionMode: "plan", Timeout: time.Second, AskPermission: new(false), RotateAt: 0.9,
			},
			Reflect:  Reflect{Quiet: time.Second, MaxWait: 2 * time.Second},
			Board:    Board{ExpireAfter: time.Hour},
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

func TestStatePaths(t *testing.T) {
	c := Config{StateDir: "/s"}
	got := []string{c.RoutinesPath(), c.FetchSocket(), c.QuerySocket(), c.PermissionSocket()}
	want := []string{"/s/routines.yaml", "/s/fetch.sock", "/s/query.sock", "/s/permission.sock"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %v", got)
	}
}

func TestRoutineValidate(t *testing.T) {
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
		{"too often", Routine{Name: "a", Prompt: "p", Every: 5*time.Minute - 1}, "at least 5m"},
		{"negative", Routine{Name: "a", Prompt: "p", Every: -time.Hour}, "at least 5m"},
		{"bad time", Routine{Name: "a", Prompt: "p", At: "9 o'clock"}, "HH:MM"},
	}
	for _, c := range cases {
		err := c.r.Validate()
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

func TestLoadEnvFileQuotes(t *testing.T) {
	cases := map[string]string{
		`"a b"`: "a b",
		`'a b'`: "a b",
		`""`:    "",
		`"`:     `"`,
		`"a'`:   `"a'`,
		`a"`:    `a"`,
		`"a`:    `"a`,
		`xax`:   "xax",
	}
	for raw, want := range cases {
		t.Setenv("DA_TEST_Q", "")
		if err := os.Unsetenv("DA_TEST_Q"); err != nil {
			t.Fatal(err)
		}
		if err := LoadEnvFile(write(t, " DA_TEST_Q = "+raw+" \n")); err != nil {
			t.Fatal(err)
		}
		if got := os.Getenv("DA_TEST_Q"); got != want {
			t.Errorf("%s: got %q want %q", raw, got, want)
		}
	}
}

func TestLoadEnvFileErrorsNameTheLine(t *testing.T) {
	for _, body := range []string{"# c\n\n=v\n", "# c\n\nNOEQUALS\n"} {
		if err := LoadEnvFile(write(t, body)); err == nil || !strings.Contains(err.Error(), ":3:") {
			t.Errorf("%q: %v", body, err)
		}
	}
	if err := LoadEnvFile(t.TempDir()); err == nil {
		t.Error("want error for a directory")
	}
}
