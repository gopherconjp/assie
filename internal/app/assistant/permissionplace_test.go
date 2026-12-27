package assistant

import (
	"encoding/json"
	"testing"

	"github.com/gopherconjp/assie/internal/app/assistant/talk"
)

func TestAssistant_PermissionPlace(t *testing.T) {
	t.Parallel()
	a, _, _ := newAgent(t, &RunnerMock{})
	hear := func(p talk.Place, id string) string { return a.turns.hear(Msg{Place: p, ID: id}).key }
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
