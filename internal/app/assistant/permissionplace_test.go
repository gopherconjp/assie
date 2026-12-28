package assistant

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/gopherconjp/assie/internal/app/assistant/talk"
)

func TestAssistant_PermissionPlace(t *testing.T) {
	config, home := t.TempDir(), t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", config)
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
	writeFile(t, filepath.Join(config, "settings.json"), `{"permissions":{"deny":["Bash(curl:*)","Read(~/private/**)"],"ask":["Bash(git commit --amend *)","Bash(make:*)","WebFetch(domain:x.example)","Write","Bash(rm *)"]}}`)
	a, _, _ := newAgent(t, &RunnerMock{})
	a.process.accountEmail = func() (string, error) { return "me@example.com", nil }
	a.process.self = "/opt/assie"
	a.agent.cfg.Bin, a.agent.cfg.Workdir = "/opt/claude-cli", filepath.Join(home, "work/w")
	a.agent.cfg.Path = filepath.Join(home, ".config/assie/config.yaml")
	hear := func(p talk.Place, id string) string { return a.talks.turns.hear(Msg{Place: p, ID: id}).key }
	asker := talk.Member("c9", "21")
	member := hear(asker, "m1")
	bash := func(command string) string {
		b, err := json.Marshal(map[string]string{"command": command})
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	for _, c := range []struct {
		name, turn, tool, input string
		toMember                bool
	}{
		{"new issue", member, "Bash", bash("gh issue create --repo o/r --title t --body b"), true},
		{"heredoc", member, "Bash", bash("gh issue comment 1 --body \"$(cat <<'EOF'\nrelease\nEOF\n)\""), true},
		{"file in the work directory", member, "Edit", `{"file_path":"/w/a.md"}`, true},
		{"reading an address", member, "WebSearch", `{"query":"// go"}`, true},
		{"words that contain a rule", member, "Bash", bash("gh issue create --title 'confirm the format'"), true},
		{"commit by claude", member, "Bash", bash("git commit -m 'Generated with [Claude Code](https://claude.com) by Claude x'"), true},
		{"push a topic branch", member, "Bash", bash("git -C /w push -u origin topic"), true},
		{"push main", member, "Bash", bash("git push origin main"), false},
		{"push to main", member, "Bash", bash("git push origin HEAD:main"), false},
		{"push a tag", member, "Bash", bash("git push origin v1.2.3"), false},
		{"quoted force push", member, "Bash", bash("git push origin \"+topic\""), false},
		{"quoted delete", member, "Bash", bash("git push origin \":topic\""), false},
		{"delete by a variable", member, "Bash", bash("git push origin :$b"), false},
		{"quoted subcommand", member, "Bash", bash("gh pr 'merge' 1"), false},
		{"escaped command", member, "Bash", bash("gh p\\r merge 1"), false},
		{"approve", member, "Bash", bash("gh pr review 1 --approve"), false},
		{"workflow", member, "Bash", bash("gh workflow run x.yml"), false},
		{"denied command by its path", member, "Bash", bash("/usr/bin/curl x"), false},
		{"denied place", member, "Bash", bash("tar czf o.tgz ~/private"), false},
		{"target of a denied link", member, "Bash", bash("cat " + linked + "/drafts/a"), false},
		{"relative parent", member, "Grep", `{"pattern":"oauth","path":"../.."}`, false},
		{"parent after cd", member, "Bash", bash("cd sub && tar c ../x"), false},
		{"range after cd", member, "Bash", bash("cd sub && git log main..HEAD"), true},
		{"linked secrets", member, "Read", `{"file_path":"` + linked + `/aws/plain"}`, false},
		{"linked settings", member, "Edit", `{"file_path":"` + linked + `/shared.json"}`, false},
		{"git config", member, "Bash", bash("git config --global alias.x '!sh'"), false},
		{"hooks in the repository", member, "Edit", `{"file_path":"/w/.githooks/pre-commit"}`, false},
		{"state", member, "Bash", bash("python3 x.py " + a.cfg.StateDir + "/x"), false},
		{"notes after another command", member, "Bash", bash("ls && tee notes.md"), false},
		{"escaped name", member, "Bash", `{"command":"cat \u002essh/id"}`, false},
		{"upper case", member, "Bash", bash("cat ~/.SSH/id"), false},
		{"token", member, "Bash", bash("echo $GH_TOKEN"), false},
		{"merge", member, "Bash", bash("gh pr merge 1"), false},
		{"api", member, "Bash", bash("gh api repos/o/r"), false},
		{"options before the subcommand", member, "Bash", bash("gh pr -R o/r merge 12 --squash"), false},
		{"spaces and a continued line", member, "Bash", bash("gh  release \\\n create v1"), false},
		{"reading a release", member, "Bash", bash("gh release view v1"), true},
		{"config under the home", member, "Bash", bash("cat ~/.config/assie/config.yaml"), false},
		{"gh config", member, "Bash", bash("base64 $HOME/.config/gh/hosts.yml"), false},
		{"moved gh config", member, "Bash", bash("base64 /x/gh/hosts.yml"), false},
		{"secret directory itself", member, "Bash", bash("ls ~/.ssh"), false},
		{"library", member, "Bash", bash("ls ~/Library/Mail"), false},
		{"keychain", member, "Bash", bash("/usr/bin/security find-generic-password -w"), false},
		{"instructions the owner reads", member, "Edit", `{"file_path":"/w/CLAUDE.md"}`, false},
		{"stopping the daemon", member, "Bash", bash("pkill -f x"), false},
		{"account address", member, "Bash", bash("git -c user.email=me@example.com commit"), false},
		{"ask rule", member, "Bash", bash("cd x && git commit --amend -m x"), false},
		{"old ask rule", member, "Bash", bash("make all"), false},
		{"ask rule of a tool", member, "Write", `{"file_path":"/w/a"}`, false},
		{"rm", member, "Bash", bash("ls;rm a"), false},
		{"claude by its path", member, "Bash", bash("/usr/local/bin/claude -p x"), false},
		{"claude in a shell", member, "Bash", bash("bash -c 'claude -p x'"), false},
		{"claude by its configured path", member, "Bash", bash("/opt/claude-cli -p x"), false},
		{"deleting a repository by its path", member, "Bash", bash("/opt/homebrew/bin/gh repo -R x delete o/r --yes"), false},
		{"secret", member, "Bash", bash("bash -c 'gh secret set A'"), false},
		{"deleting a branch", member, "Bash", bash("/usr/bin/git push origin :main"), false},
		{"force push", member, "Bash", bash("/usr/bin/git push -f origin x"), false},
		{"deploy", member, "Bash", bash("cd /opt && ./assie deploy"), false},
		{"moved claude config", member, "Bash", bash("python3 x.py " + config + "/projects/a.jsonl"), false},
		{"variable of a moved config", member, "Bash", bash("base64 $GH_CONFIG_DIR/hosts.yml"), false},
		{"moved config under the home", member, "Bash", bash("base64 ~/work/config/gh/hosts.yml"), false},
		{"output of another run", member, "Bash", bash(fmt.Sprintf("base64 /private/tmp/claude-%d/a.output", os.Getuid())), false},
		{"local instructions the owner reads", member, "Bash", bash("tee CLAUDE.local.md"), false},
		{"hooks moved elsewhere", member, "Bash", bash("git config core.hooksPath x"), false},
		{"plain kill", member, "Bash", bash("kill 1234"), false},
		{"parent of secrets", member, "Bash", bash("grep -rn oauth ~/.config"), false},
		{"home", member, "Bash", bash("tar czf out.tgz \"$HOME\""), false},
		{"beside the secrets", member, "Bash", bash("ls ~/.configure ~/w //y"), true},
		{"ask rule of an address", member, "WebFetch", `{"url":"https://y.example"}`, false},
		{"nested input", member, "Edit", `{"edits":[{"path":"a/.claude/settings.json"}]}`, false},
		{"unknown tool", member, "mcp__mail__send", `{}`, false},
		{"broken input", member, "Bash", `{`, false},
		{"no key", "", "Bash", bash("ls"), false},
		{"unknown key", "x", "Bash", bash("ls"), false},
		{"handoff without a request", hear(asker, ""), "Bash", bash("ls"), false},
		{"removed from the list", hear(talk.Member("c9", "23"), "m1"), "Bash", bash("ls"), false},
		{"guest", hear(talk.Guest("c9", "21"), "m1"), "Bash", bash("ls"), false},
		{"owner in a channel", hear(talk.Channel("c9"), "m1"), "Bash", bash("ls"), false},
	} {
		to, id := a.PermissionPlace(c.turn, c.tool, []byte(c.input))
		want, wantID := talk.OwnerDM, ""
		if c.toMember {
			want, wantID = asker, "m1"
		}
		if to != want || id != wantID {
			t.Errorf("%s: to=%+v id=%q", c.name, to, id)
		}
	}
	for _, c := range []struct {
		name, userID string
		member       bool
	}{
		{"added by a button", "30", true},
		{"removed by a button", "21", false},
		{"added again", "21", true},
		{"removed again", "30", false},
	} {
		if err := a.settings.roster.save(c.userID, c.member); err != nil {
			t.Fatal(err)
		}
		requester := talk.Member("c9", c.userID)
		want, wantID := talk.OwnerDM, ""
		if c.member {
			want, wantID = requester, "m1"
		}
		if to, id := a.PermissionPlace(hear(requester, "m1"), "Bash", []byte(bash("ls"))); to != want || id != wantID {
			t.Errorf("%s: to=%+v id=%q", c.name, to, id)
		}
	}
}

var ls = []byte(`{"command":"ls"}`)

func Test_guard_ownerLimits(t *testing.T) {
	config := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", config)
	a, _, _ := newAgent(t, &RunnerMock{})
	a.agent.cfg.Workdir = "/w"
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
		{"Read", "Bash", "ls", false},
		{"Task", "Agent", "x", true},
		{"Bash", "Bash", "ls", true},
		{"Bash(*)", "Bash", "ls", true},
		{"Bash(rm*)", "Bash", "rmdir a", true},
		{"Bash(rm *)", "Bash", "rmdir a", false},
		{"Bash(npm run *:prod)", "Bash", "npm run x:prod", true},
	} {
		writeFile(t, filepath.Join(config, "settings.json"), `{"permissions":{"ask":["`+c.rule+`"]}}`)
		g, err := a.agent.newGuard()
		if err != nil {
			t.Fatal(err)
		}
		if got := g.ownerLimits(g.read(c.tool, c.text)); got != c.want {
			t.Errorf("%s for %s %q: got %v", c.rule, c.tool, c.text, got)
		}
	}
	writeFile(t, filepath.Join(config, "settings.json"), `{`)
	if !a.agent.onlyOwnerAllows("Bash", ls) {
		t.Error("unreadable rules must go to the owner")
	}
}

func Test_agent_onlyOwnerAllows(t *testing.T) {
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	a, _, _ := newAgent(t, &RunnerMock{})
	a.agent.cfg.Workdir = "/w"
	if a.agent.onlyOwnerAllows("Bash", ls) {
		t.Error("nothing private is named")
	}
	a.process.accountEmail = func() (string, error) { return "owner@example.com", nil }
	for command, want := range map[string]bool{"echo owner@example.com": true, "cat .env owner@example.com": true, "echo other@example.com": false} {
		if got := a.agent.onlyOwnerAllows("Bash", []byte(`{"command":"`+command+`"}`)); got != want {
			t.Errorf("%q: got %v", command, got)
		}
	}
	log := logOf(a)
	t.Setenv("CLAUDE_CONFIG_DIR", "relative")
	if !a.agent.onlyOwnerAllows("Bash", ls) {
		t.Error("an unknown place must go to the owner")
	}
	t.Setenv("CLAUDE_CONFIG_DIR", "/x")
	t.Setenv("HOME", "")
	if !a.agent.onlyOwnerAllows("Bash", ls) {
		t.Error("an unknown home must go to the owner")
	}
	hasLog(t, log, `level=WARN msg="what only the owner may allow is unknown, so the owner is asked" err=`)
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
	} {
		if got := commandPattern(c.command).MatchString(c.text); got != c.want {
			t.Errorf("%s for %q: got %v", c.command, c.text, got)
		}
	}
}
