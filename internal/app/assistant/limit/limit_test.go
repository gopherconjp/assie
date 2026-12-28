package limit

import (
	"bytes"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/gopherconjp/assie/internal/adapter/claude"
	"github.com/gopherconjp/assie/internal/app/config"
)

func newLimits(t *testing.T) *Limits {
	t.Helper()
	dir := t.TempDir()
	return &Limits{
		Config:  config.Limits{Paths: config.Paths{StateDir: dir}, Workdir: dir},
		Self:    "/bin/assie",
		Log:     slog.New(slog.DiscardHandler),
		Account: func() *regexp.Regexp { return regexp.MustCompile(`@account\.example`) },
	}
}

func logOf(l *Limits) *bytes.Buffer {
	var out bytes.Buffer
	l.Log = slog.New(slog.NewTextHandler(&out, nil))
	return &out
}

func hasLog(t *testing.T, out *bytes.Buffer, lines ...string) {
	t.Helper()
	for _, line := range lines {
		if !strings.Contains(out.String(), line) {
			t.Errorf("missing %q in %s", line, out)
		}
	}
}

func writeFile(t *testing.T, path, body string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestLimits_ToRequester(t *testing.T) {
	parent := filepath.Join(t.TempDir(), "tmp")
	if err := os.Mkdir(parent, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TMPDIR", parent)
	l := newLimits(t)
	logs := logOf(l)
	settings := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", settings)
	writeFile(t, filepath.Join(settings, "settings.json"), "{")
	if _, err := l.ToRequester(&claude.Request{}); err == nil || !strings.HasPrefix(err.Error(), "設定ファイルの拒否の規則を読めないので、メンバーの依頼を動かしません: ") {
		t.Errorf("err=%v", err)
	}
	writeFile(t, filepath.Join(settings, "settings.json"), "{}")
	for _, broken := range []bool{false, true} {
		cleanUp, err := l.ToRequester(&claude.Request{})
		if err != nil {
			t.Fatal(err)
		}
		if broken {
			if err := os.Rename(parent, parent+"-moved"); err != nil {
				t.Fatal(err)
			}
			writeFile(t, parent, "")
		}
		cleanUp()
		if got := logs.Len() > 0; got != broken {
			t.Errorf("broken=%v logs=%s", broken, logs)
		}
	}
	hasLog(t, logs, `msg="remove the temporary directory of a member's request" err=`)
}

func TestLimits_ToMember(t *testing.T) {
	configDir := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", configDir)
	t.Setenv("GH_CONFIG_DIR", "/moved/gh")
	t.Setenv("XDG_CONFIG_HOME", "/moved/config")
	l := newLimits(t)
	l.Config.Bin = "/opt/claude"
	dir := "/" + l.Config.StateDir + "/**"
	writeFile(t, filepath.Join(configDir, "settings.json"), `{"permissions":{"allow":["Bash"],"deny":["Read(~/keys/**)"]}}`)
	req := claude.Request{Dir: "/w", DisallowedTools: []string{"own"}, Env: []string{"A=b"}}
	cleanUp, err := l.ToMember(&req)
	if err != nil {
		t.Fatal(err)
	}
	for _, rule := range []string{"Read(" + dir + ")", "Edit(" + dir + ")", "Read(/" + configDir + "/**)", "Edit(/" + configDir + "/**)", fmt.Sprintf("Read(//private/tmp/claude-%d/**)", os.Getuid()), "mcp__claude_ai_*", "mcp__*discord*", "Read(~/.ssh/**)", "Read(~/.claude/**)", "Bash(gh auth *)", "Bash(gh api * -X*)", "Bash(gh repo delete *)", "Bash(/bin/assie deploy*)", "Bash(/bin/assie watch*)", "Edit(//w/.claude/settings*)", "Edit(//w/.mcp.json*)", "mcp__claude-artifacts*", "Read(//moved/gh/**)", "Read(//moved/config/gh/**)", "Read(//moved/config/git/credentials)", "Bash(gh config *)", "Bash(gh issue delete *)", "Bash(gh -* issue delete *)", "Bash(gh issue -* delete *)", "Bash(git push *--force*)", "Bash(git -* push *--force*)", "Bash(git push * :f*)", "Bash(git -* push * :f*)", "Bash(claude *)", "Bash(/opt/claude *)", "Bash(osascript *)"} {
		if !slices.Contains(req.DisallowedTools, rule) {
			t.Errorf("missing %s in %q", rule, req.DisallowedTools)
		}
	}
	if i := slices.IndexFunc(req.DisallowedTools, func(rule string) bool { return strings.Contains(rule, ":*") }); i >= 0 {
		t.Errorf("claude reads :* as an old prefix rule, so the other * match nothing: %s", req.DisallowedTools[i])
	}
	for _, server := range []string{"claude-code-remote*", "claude-in-chrome*", "computer-use*", "thunderbird*", "*chrome-devtools*"} {
		if !slices.Contains(req.DisallowedTools, "mcp__"+server) {
			t.Errorf("missing %s", server)
		}
	}
	for _, path := range []string{"~/.gnupg/**", "~/.aws/**", "~/.config/gh/**", "~/.config/gcloud/**", "~/.config/git/credentials", "~/.docker/config.json", "~/.kube/**", "~/.npmrc", "~/.netrc", "~/.git-credentials", "~/.claude.json*", "~/Library/**", "//**/.env*"} {
		if !slices.Contains(req.DisallowedTools, "Read("+path+")") || !slices.Contains(req.DisallowedTools, "Edit("+path+")") {
			t.Errorf("missing %s", path)
		}
	}
	if req.DisallowedTools[0] != "own" || !slices.Equal(req.Tools, []string{"Read", "Grep", "Glob", "Bash", "Edit", "Write", "WebFetch", "WebSearch", "Agent"}) {
		t.Errorf("disallowed=%q tools=%q", req.DisallowedTools, req.Tools)
	}
	if !req.NoSettings || req.Settings != `{"permissions":{"deny":["Read(~/keys/**)"]}}` {
		t.Errorf("no settings=%v settings=%s", req.NoSettings, req.Settings)
	}
	if want := []string{"PATH", "HOME", "USER", "LOGNAME", "SHELL", "LANG", "LC_ALL", "LC_CTYPE", "TZ", "TMPDIR", "XDG_CONFIG_HOME", "XDG_CACHE_HOME", "XDG_DATA_HOME", "XDG_STATE_HOME", "CLAUDE_CONFIG_DIR", "GH_CONFIG_DIR", "GH_HOST", config.StateDirEnv}; !slices.Equal(req.KeepEnv, want) {
		t.Errorf("keep=%q", req.KeepEnv)
	}
	tmp, ok := strings.CutPrefix(req.Env[len(req.Env)-1], "CLAUDE_CODE_TMPDIR=")
	if !ok || !slices.Equal(req.Env[:2], []string{"A=b", "CLAUDE_CODE_DISABLE_AUTO_MEMORY=1"}) || !strings.HasPrefix(req.PluginDir, tmp) {
		t.Errorf("env=%q plugin=%q", req.Env, req.PluginDir)
	}
	if _, err := os.Stat(tmp); err != nil {
		t.Error(err)
	}
	cleanUp()
	if _, err := os.Stat(tmp); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the temporary directory must be removed: %v", err)
	}
	for _, broken := range []struct{ name, value, want string }{{"TMPDIR", "/none", "メンバーの依頼の一時ディレクトリを作れません: "}, {"CLAUDE_CONFIG_DIR", "relative", "会話の記録の場所が分からないので、メンバーの依頼を動かしません: "}} {
		t.Setenv(broken.name, broken.value)
		if _, err := l.ToMember(&claude.Request{}); err == nil || !strings.HasPrefix(err.Error(), broken.want) {
			t.Errorf("%s: err=%v", broken.name, err)
		}
	}
}

func TestLimits_privateDirs(t *testing.T) {
	t.Setenv("CLAUDE_CONFIG_DIR", "/claude")
	l := Limits{Config: config.Limits{Paths: config.Paths{StateDir: "/s"}}}
	uid := fmt.Sprintf("/claude-%d", os.Getuid())
	for shared, want := range map[string][]string{"": {"/s", "/claude", "/tmp" + uid, "/private/tmp" + uid}, "/shared": {"/s", "/claude", "/tmp" + uid, "/private/tmp" + uid, "/shared" + uid}} {
		t.Setenv("CLAUDE_CODE_TMPDIR", shared)
		if got, err := l.privateDirs(); err != nil || !slices.Equal(got, want) {
			t.Errorf("dirs=%q err=%v", got, err)
		}
	}
}

func TestLimits_DenyRules(t *testing.T) {
	t.Parallel()
	l := Limits{Config: config.Limits{Paths: config.Paths{StateDir: "/s"}}}
	want := []string{"Edit(//s/state.json*)", "Edit(//s/a.md*)", "Edit(//s/b.md*)"}
	if got := l.DenyRules("/s/a.md", "/s/b.md"); !slices.Equal(got, want) {
		t.Errorf("rules=%q", got)
	}
	l.Config.Path = "/c/config.yaml"
	if got := l.DenyRules(); !slices.Equal(got, []string{"Edit(//s/state.json*)", "Read(//c/**)", "Edit(//c/**)"}) {
		t.Errorf("rules=%q", got)
	}
}
