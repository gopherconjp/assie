package assistant

import (
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/gopherconjp/assie/internal/app/assistant/talk"
)

func TestAssistant_PermissionPlace(t *testing.T) {
	config, home := t.TempDir(), t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", config)
	t.Setenv("HOME", home)
	t.Setenv("GH_CONFIG_DIR", "/x/gh")
	writeFile(t, filepath.Join(config, "settings.json"), `{"permissions":{"ask":["Bash(git push *)","Bash(make:*)","WebFetch(domain:x.example)","Write"]}}`)
	a, _, _ := newAgent(t, &RunnerMock{})
	a.process.accountEmail = func() (string, error) { return "me@example.com", nil }
	a.cfg.Path = filepath.Join(home, ".config/assie/config.yaml")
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
		{"ask rule", member, "Bash", bash("cd x && git push origin main"), false},
		{"old ask rule", member, "Bash", bash("make all"), false},
		{"ask rule of a tool", member, "Write", `{"file_path":"/w/a"}`, false},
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
}
