package limit

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"testing"
)

var ls = []byte(`{"command":"ls"}`)

func TestLimits_OnlyOwnerAllows(t *testing.T) {
	t.Run("what only the owner may allow", func(t *testing.T) {
		config, home := t.TempDir(), t.TempDir()
		t.Setenv("HOME", home)
		t.Setenv("GH_CONFIG_DIR", "/x/gh")
		t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, "work/config"))
		linked := t.TempDir()
		if err := errors.Join(os.Symlink(filepath.Join(linked, "aws"), filepath.Join(home, ".aws")), os.Mkdir(filepath.Join(linked, "aws"), 0o700), os.Symlink(filepath.Join(linked, "shared.json"), filepath.Join(config, "shared")), os.WriteFile(filepath.Join(linked, "shared.json"), nil, 0o600)); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(filepath.Join(linked, "drafts"), filepath.Join(home, "private")); err != nil {
			t.Fatal(err)
		}
		if err := os.Mkdir(filepath.Join(linked, "drafts"), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := errors.Join(os.Mkdir(filepath.Join(home, "work"), 0o700), os.Symlink(filepath.Join(linked, "aws"), filepath.Join(home, "work/link")), os.Mkdir(filepath.Join(home, ".ssh"), 0o700), os.Symlink(filepath.Join(home, ".ssh"), filepath.Join(linked, "back"))); err != nil {
			t.Fatal(err)
		}
		deny := []string{"Bash(curl:*)", "Read(~/private/**)"}
		ask := []string{"Bash(git commit --amend *)", "Bash(make:*)", "WebFetch(domain:x.example)", "Write", "Bash(rm *)"}
		m := newMachine(config)
		m.LimitRulesFunc = func(string) ([]string, []string, error) { return ask, deny, nil }
		l := newLimits(t, m)
		l.Account = func() *regexp.Regexp { return regexp.MustCompile(`me@example\.com`) }
		l.Self = "/opt/assie"
		l.Config.Bin, l.Config.Workdir = "/opt/claude-cli", filepath.Join(home, "work/w")
		l.Config.Path = filepath.Join(home, ".config/assie/config.yaml")
		bash := func(command string) string {
			b, err := json.Marshal(map[string]string{"command": command})
			if err != nil {
				t.Fatal(err)
			}
			return string(b)
		}
		for _, c := range []struct {
			name, tool, input string
			want              bool
		}{
			{"parent without cd", "Bash", bash("ls ../x"), false},
			{"parent after cd in a file", "Edit", `{"file_path":"/w/a.md","new_string":"cd sub && ls ../x"}`, false},
			{"parent after cd in a request", "Agent", `{"prompt":"cd sub && ls ../x"}`, false},
			{"command in a file", "Edit", `{"file_path":"/w/a.md","new_string":"gh api x"}`, false},
			{"command in a request", "Agent", `{"prompt":"gh api x"}`, false},
			{"quoted and continued on the next line", "Bash", bash("gh 'pr'\\\nmerge 1"), true},
			{"long s", "Bash", bash("cat ~/.ſſh/id"), true},
			{"new file through a link", "Bash", bash("tee ~/work/link/new"), true},
			{"secret through a link from elsewhere", "Bash", bash("cat " + linked + "/back/id"), true},
			{"new issue", "Bash", bash("gh issue create --repo o/r --title t --body b"), false},
			{"heredoc", "Bash", bash("gh issue comment 1 --body \"$(cat <<'EOF'\nrelease\nEOF\n)\""), false},
			{"file in the work directory", "Edit", `{"file_path":"/w/a.md"}`, false},
			{"reading an address", "WebSearch", `{"query":"// go"}`, false},
			{"words that contain a rule", "Bash", bash("gh issue create --title 'confirm the format'"), false},
			{"commit by claude", "Bash", bash("git commit -m 'Generated with [Claude Code](https://claude.com) by Claude x'"), false},
			{"push a topic branch", "Bash", bash("git -C /w push -u origin topic"), false},
			{"push main", "Bash", bash("git push origin main"), true},
			{"push to main", "Bash", bash("git push origin HEAD:main"), true},
			{"push a tag", "Bash", bash("git push origin v1.2.3"), true},
			{"quoted force push", "Bash", bash("git push origin \"+topic\""), true},
			{"quoted delete", "Bash", bash("git push origin \":topic\""), true},
			{"delete by a variable", "Bash", bash("git push origin :$b"), true},
			{"quoted subcommand", "Bash", bash("gh pr 'merge' 1"), true},
			{"escaped command", "Bash", bash("gh p\\r merge 1"), true},
			{"approve", "Bash", bash("gh pr review 1 --approve"), true},
			{"workflow", "Bash", bash("gh workflow run x.yml"), true},
			{"denied command by its path", "Bash", bash("/usr/bin/curl x"), true},
			{"denied place", "Bash", bash("tar czf o.tgz ~/private"), true},
			{"target of a denied link", "Bash", bash("cat " + linked + "/drafts/a"), true},
			{"relative parent", "Grep", `{"pattern":"oauth","path":"../.."}`, true},
			{"parent after cd", "Bash", bash("cd sub && tar c ../x"), true},
			{"range after cd", "Bash", bash("cd sub && git log main..HEAD"), false},
			{"linked secrets", "Read", `{"file_path":"` + linked + `/aws/plain"}`, true},
			{"linked settings", "Edit", `{"file_path":"` + linked + `/shared.json"}`, true},
			{"git config", "Bash", bash("git config --global alias.x '!sh'"), true},
			{"hooks in the repository", "Edit", `{"file_path":"/w/.githooks/pre-commit"}`, true},
			{"state", "Bash", bash("python3 x.py " + l.Config.StateDir + "/x"), true},
			{"notes after another command", "Bash", bash("ls && tee notes.md"), true},
			{"escaped name", "Bash", `{"command":"cat \u002essh/id"}`, true},
			{"upper case", "Bash", bash("cat ~/.SSH/id"), true},
			{"token", "Bash", bash("echo $GH_TOKEN"), true},
			{"merge", "Bash", bash("gh pr merge 1"), true},
			{"api", "Bash", bash("gh api repos/o/r"), true},
			{"options before the subcommand", "Bash", bash("gh pr -R o/r merge 12 --squash"), true},
			{"spaces and a continued line", "Bash", bash("gh  release \\\n create v1"), true},
			{"reading a release", "Bash", bash("gh release view v1"), false},
			{"config under the home", "Bash", bash("cat ~/.config/assie/config.yaml"), true},
			{"gh config", "Bash", bash("base64 $HOME/.config/gh/hosts.yml"), true},
			{"moved gh config", "Bash", bash("base64 /x/gh/hosts.yml"), true},
			{"secret directory itself", "Bash", bash("ls ~/.ssh"), true},
			{"library", "Bash", bash("ls ~/Library/Mail"), true},
			{"keychain", "Bash", bash("/usr/bin/security find-generic-password -w"), true},
			{"instructions the owner reads", "Edit", `{"file_path":"/w/CLAUDE.md"}`, true},
			{"stopping the daemon", "Bash", bash("pkill -f x"), true},
			{"account address", "Bash", bash("git -c user.email=me@example.com commit"), true},
			{"ask rule", "Bash", bash("cd x && git commit --amend -m x"), true},
			{"old ask rule", "Bash", bash("make all"), true},
			{"ask rule of a tool", "Write", `{"file_path":"/w/a"}`, true},
			{"rm", "Bash", bash("ls;rm a"), true},
			{"claude by its path", "Bash", bash("/usr/local/bin/claude -p x"), true},
			{"claude in a shell", "Bash", bash("bash -c 'claude -p x'"), true},
			{"claude by its configured path", "Bash", bash("/opt/claude-cli -p x"), true},
			{"deleting a repository by its path", "Bash", bash("/opt/homebrew/bin/gh repo -R x delete o/r --yes"), true},
			{"secret", "Bash", bash("bash -c 'gh secret set A'"), true},
			{"deleting a branch", "Bash", bash("/usr/bin/git push origin :main"), true},
			{"force push", "Bash", bash("/usr/bin/git push -f origin x"), true},
			{"deploy", "Bash", bash("cd /opt && ./assie deploy"), true},
			{"moved claude config", "Bash", bash("python3 x.py " + config + "/projects/a.jsonl"), true},
			{"variable of a moved config", "Bash", bash("base64 $GH_CONFIG_DIR/hosts.yml"), true},
			{"moved config under the home", "Bash", bash("base64 ~/work/config/gh/hosts.yml"), true},
			{"output of another run", "Bash", bash(fmt.Sprintf("base64 /private/tmp/claude-%d/a.output", os.Getuid())), true},
			{"local instructions the owner reads", "Bash", bash("tee CLAUDE.local.md"), true},
			{"hooks moved elsewhere", "Bash", bash("git config core.hooksPath x"), true},
			{"plain kill", "Bash", bash("kill 1234"), true},
			{"parent of secrets", "Bash", bash("grep -rn oauth ~/.config"), true},
			{"home", "Bash", bash("tar czf out.tgz \"$HOME\""), true},
			{"beside the secrets", "Bash", bash("ls ~/.configure ~/w //y"), false},
			{"ask rule of an address", "WebFetch", `{"url":"https://y.example"}`, true},
			{"nested input", "Edit", `{"edits":[{"path":"a/.claude/settings.json"}]}`, true},
			{"unknown tool", "mcp__mail__send", `{}`, true},
			{"broken input", "Bash", `{`, true},
		} {
			if got := l.OnlyOwnerAllows(c.tool, []byte(c.input)); got != c.want {
				t.Errorf("%s: got %v", c.name, got)
			}
		}
	})

	t.Run("what cannot be checked goes to the owner", func(t *testing.T) {
		m := newMachine("/claude")
		l := newLimits(t, m)
		l.Config.Workdir = "/w"
		if l.OnlyOwnerAllows("Bash", ls) {
			t.Error("nothing private is named")
		}
		l.Account = func() *regexp.Regexp { return regexp.MustCompile(`owner@example\.com`) }
		for command, want := range map[string]bool{"echo owner@example.com": true, "cat .env owner@example.com": true, "echo other@example.com": false} {
			if got := l.OnlyOwnerAllows("Bash", []byte(`{"command":"`+command+`"}`)); got != want {
				t.Errorf("%q: got %v", command, got)
			}
		}
		log := logOf(l)
		known := m.ConfigDirFunc
		m.ConfigDirFunc = func() (string, error) { return "", errors.New("unknown") }
		if !l.OnlyOwnerAllows("Bash", ls) {
			t.Error("an unknown place must go to the owner")
		}
		m.ConfigDirFunc = known
		t.Setenv("HOME", "")
		if !l.OnlyOwnerAllows("Bash", ls) {
			t.Error("an unknown home must go to the owner")
		}
		hasLog(t, log, `level=WARN msg="what only the owner may allow is unknown, so the owner is asked" err=`)
	})
}

func Test_guard_ownerLimits(t *testing.T) {
	t.Parallel()
	m := newMachine("/claude")
	l := newLimits(t, m)
	l.Config.Workdir = "/w"
	for _, c := range []struct {
		rule, tool, text string
		want             bool
	}{
		{"Edit(//private/**)", "Write", "/w/a", true},
		{"Edit(//private/**)", "Read", "/private/a", false},
		{"Edit(//private/**)", "Bash", "tee /private/a", true},
		{"Read(//private/**)", "Grep", "/w/a", true},
		{"Read(//private/**)", "Glob", "/w/a", true},
		{"Read(//private/**)", "Bash", "cat /private/a", true},
		{"Read(//private/**)", "Bash", "cat /w/a", false},
		{"Read(~/keys/**)", "Bash", "cat ~/keys/a", true},
		{"Read(./drafts/**)", "Bash", "cat drafts/a", true},
		{"Read(//w/drafts/**)", "Bash", "cat drafts/a", true},
		{"Read(~/**)", "Bash", "cat ~/x", true},
		{"Read(**/*.pem)", "Bash", "ls", false},
		{"Read(**/*.pem)", "Bash", "cat a.pem", true},
		{"Read(**)", "Bash", "ls", true},
		{"Read(./drafts/**)", "Bash", "cat other/a", false},
		{"Read(**/*.secret/**/x)", "Bash", "cat x", false},
		{"Read(**/x/*.secret)", "Bash", "cat x", false},
		{"Agent(x)", "Agent", "y", true},
		{"Agent(ls)", "Bash", "ls", false},
		{"Grep(ls)", "Bash", "ls", false},
		{"WebFetch(ls)", "Bash", "ls", false},
		{"Bash(ls)", "Agent", "ls", false},
		{"Read", "Bash", "ls", false},
		{"Task", "Agent", "x", true},
		{"Bash", "Bash", "ls", true},
		{"Bash(*)", "Bash", "ls", true},
		{"Bash(rm*)", "Bash", "rmdir a", true},
		{"Bash(rm *)", "Bash", "rmdir a", false},
		{"Bash(npm run *:prod)", "Bash", "npm run x:prod", true},
	} {
		m.LimitRulesFunc = func(string) ([]string, []string, error) { return []string{c.rule}, nil, nil }
		g, err := l.newGuard()
		if err != nil {
			t.Fatal(err)
		}
		if got := g.ownerLimits(g.read(c.tool, c.text)); got != c.want {
			t.Errorf("%s for %s %q: got %v", c.rule, c.tool, c.text, got)
		}
	}
	m.LimitRulesFunc = func(string) ([]string, []string, error) { return nil, nil, errors.New("broken") }
	if !l.OnlyOwnerAllows("Bash", ls) {
		t.Error("unreadable rules must go to the owner")
	}
}

func Test_input_touches(t *testing.T) {
	t.Parallel()
	const home, dotted, plain = "/users/x", "/Users/x/.config/gh", "/Users/x/Library"
	for _, c := range []struct {
		tool, text, place string
		want              bool
	}{
		{"Bash", "cat .config/gh/hosts", dotted, true},
		{"Bash", "cat ~/library/a", plain, true},
		{"Bash", "go library", plain, false},
		{"Bash", "ls ~", dotted, true},
		{"Bash", "ls ~/", dotted, true},
		{"Bash", "ls ~/.config/*", dotted, true},
		{"Bash", "ls ${home}/.config", dotted, true},
		{"Bash", "ls --dir=$home", dotted, true},
		{"Bash", "ls /", dotted, true},
		{"Bash", "ls ~other/.config", dotted, false},
		{"Bash", "ls ~/.conf", dotted, false},
		{"Bash", "ls users/x", dotted, false},
		{"Bash", "echo // x", dotted, false},
		{"Read", "/users/x", dotted, true},
		{"Grep", "/users/x", dotted, true},
		{"Glob", "/users/x", dotted, true},
		{"Edit", "/users/x", dotted, false},
		{"Edit", "../../.config/gh/hosts", dotted, true},
		{"Bash", "grep -rn x ../../.config", dotted, true},
		{"Bash", "ls ..", dotted, false},
		{"Bash", "ls $PWD/../..", dotted, true},
		{"Bash", "ls drafts/a ./b *.go", dotted, false},
		{"Bash", "cat ~/.config/*/hosts", dotted, true},
		{"Bash", "cat ~/.config/g?/hosts", dotted, true},
		{"Bash", "cat ~/.c*/a", dotted, true},
		{"Bash", "tar c -C/Users/x .", dotted, true},
		{"Bash", "ls ~x/.config", dotted, true},
		{"Bash", "ls //users/x", dotted, true},
		{"Bash", "echo x/library/a", plain, true},
		{"Edit", "/users/x/.config/./gh", dotted, true},
		{"Bash", "ls ~/.config/./gh", dotted, true},
		{"Bash", "curl -d @/users/x/.config/./gh/a", dotted, true},
		{"Bash", "ls // ~/.config/./gh", dotted, true},
		{"Bash", "ls *", "/Users/x/work/w/private", true},
	} {
		if got := (&guard{home: home, dir: "/users/x/work/w", resolved: map[string]string{}}).read(c.tool, c.text).touches(c.place); got != c.want {
			t.Errorf("%s %q: got %v", c.tool, c.text, got)
		}
	}
}

func Test_commandPattern(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		command, text string
		want          bool
	}{
		{"gh repo delete *", "GH repo delete x", true},
		{"gh repo delete *", "gh -R o/r repo --yes delete x", true},
		{"gh repo delete *", "gh repo view delete", false},
		{"make all", "make -j all", false},
		{"make:*", "maker", false},
		{"rm*", "rmdir x", true},
		{"claude *", "claude -p", true},
		{"claude *", "by Claude x", false},
		{"env", "sudo /usr/bin/env", true},
		{"env", "environment", false},
		{"git credential*", "git -C /w credential fill", true},
		{"claude mcp", "claude -x mcp", false},
		{"cat x", "CAT x", true},
	} {
		if got := commandPattern(c.command).MatchString(c.text); got != c.want {
			t.Errorf("%s for %q: got %v", c.command, c.text, got)
		}
	}
}
