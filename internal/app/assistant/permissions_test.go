package assistant

//go:generate go tool mimic gen -o asker_mock_test.go -pkg assistant github.com/gopherconjp/assie/internal/app/assistant/approval Asker

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"

	"github.com/gopherconjp/assie/internal/app/assistant/ai"
	"github.com/gopherconjp/assie/internal/app/assistant/approval"
	"github.com/gopherconjp/assie/internal/app/assistant/board"
	"github.com/gopherconjp/assie/internal/app/assistant/query"
	"github.com/gopherconjp/assie/internal/app/assistant/talk"
	"github.com/gopherconjp/assie/internal/app/assistant/workload"
	"github.com/gopherconjp/assie/internal/app/store"
)

func askWith(answer func(approval.Request) approval.Decision) *AskerMock {
	return &AskerMock{AskPermissionFunc: func(_ context.Context, req approval.Request) (approval.Decision, error) { return answer(req), nil }}
}

func TestAssistant_AskFromTurns(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		llm, press := &RunnerMock{}, make(chan struct{})
		a, _, chat := newAgent(t, llm)
		a.cfg.Claude.Parallel = 1
		a, st := restart(t, a, chat)
		asker := a.AskFromTurns(askWith(func(req approval.Request) approval.Decision {
			if want := "承認した項目の実行（#1 `${HOME} 'x' **y**`）"; req.From != want {
				t.Errorf("from=%q", req.From)
			}
			<-press
			return approval.Decision{Allow: true}
		}))
		llm.RunFunc = func(ctx context.Context, req ai.Request) (ai.Result, error) {
			if !strings.Contains(req.Prompt, "尋ねる作業") {
				return ai.Result{Text: "済みました"}, nil
			}
			if !strings.Contains(req.MCPConfig, `"`+query.TurnEnv+`":"`+from(req, query.Query{}).Turn+`"`) {
				t.Errorf("the permission tool must know the turn: %s", req.MCPConfig)
			}
			if strings.Contains(req.MCPConfig, "HOME") {
				t.Errorf("claude expands variables in the arguments: %s", req.MCPConfig)
			}
			if !strings.Contains(req.MCPConfig, `"--socket","`+a.cfg.PermissionSocket()+`"`) {
				t.Errorf("the permission tool must reach the daemon: %s", req.MCPConfig)
			}
			d, err := asker.AskPermission(ctx, approval.Request{Turn: from(req, query.Query{}).Turn})
			if !d.Allow {
				t.Errorf("decision=%+v", d)
			}
			return ai.Result{Text: "許可をもらいました"}, err
		}
		defer running(t.Context(), a)()
		var ids []int
		for _, action := range []string{"尋ねる作業", "ほかの作業"} {
			ids = append(ids, addOpenItem(t, st, store.Item{Kind: store.KindTask, Title: "${HOME}\n`x` **y**", Action: action}))
			if err := a.Decide(t.Context(), ids[len(ids)-1], board.Approve, ""); err != nil {
				t.Fatal(err)
			}
		}
		synctest.Wait()
		if asking, other := itemOf(st, ids[0]).Status, itemOf(st, ids[1]).Status; asking != store.StatusRunning || other != store.StatusDone {
			t.Errorf("asking=%s other=%s", asking, other)
		}
		if h := a.health(); h.Running != 1 || h.Waiting != 0 || h.Permissions != 1 || !h.Works[0].Asking || h.Works[0].Item != ids[0] {
			t.Errorf("health=%+v", h)
		}
		close(press)
		synctest.Wait()
		if got := itemOf(st, ids[0]).Status; got != store.StatusDone {
			t.Errorf("status=%s", got)
		}
		if len(a.talks.turns.running) != 0 {
			t.Error("a finished execution must lose its key")
		}
	})
}

func Test_turnAsker_AskPermission(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	a, _, _ := newAgent(t, &RunnerMock{})
	a.process.accountEmail = func() (string, error) { return "me@example.com", nil }
	a.agent.limits.Config.Workdir = filepath.Join(home, "work")
	a.agent.limits.Config.Path = filepath.Join(home, ".config/assie/config.yaml")
	requester := workload.Lane{Place: talk.Member("c9", "21")}
	a.work.Begin(requester)
	turn := a.talks.turns.hear(Msg{Place: requester.Place, ID: "m1"}).key
	for _, c := range []struct {
		name, turn, tool string
		asking           bool
		permissions      int
	}{
		{"the requester answers", turn, "Bash", false, 0},
		{"the owner answers for the member", turn, "mcp__x__y", true, 1},
		{"unknown work", "unknown", "Bash", false, 1},
	} {
		owner := askWith(func(approval.Request) approval.Decision {
			if h := a.health(); h.Permissions != c.permissions || h.Works[0].Asking != c.asking {
				t.Errorf("%s: health=%+v", c.name, h)
			}
			return approval.Decision{}
		})
		if _, err := a.AskFromTurns(owner).AskPermission(t.Context(), approval.Request{Turn: c.turn, ToolName: c.tool, Input: ls}); err != nil || len(owner.AskPermissionCalls()) != 1 {
			t.Errorf("%s: asked=%v err=%v", c.name, owner.AskPermissionCalls(), err)
		}
		if h := a.health(); h.Permissions != 0 || h.Works[0].Asking {
			t.Errorf("%s: health=%+v after the answer", c.name, h)
		}
	}
}

var ls = []byte(`{"command":"ls"}`)

func TestAssistant_PermissionPlace(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	a, _, _ := newAgent(t, &RunnerMock{})
	a.process.accountEmail = func() (string, error) { return "me@example.com", nil }
	a.agent.limits.Config.Workdir = "/w"
	hear := func(p talk.Place, id string) string { return a.talks.turns.hear(Msg{Place: p, ID: id}).key }
	asker := talk.Member("c9", "21")
	member := hear(asker, "m1")
	for _, c := range []struct {
		name, turn, command string
		toMember            bool
	}{
		{"harmless command", member, "ls", true},
		{"what only the owner may allow", member, "sudo ls", false},
		{"the owner's account", member, "echo me@example.com", false},
		{"no key", "", "ls", false},
		{"unknown key", "x", "ls", false},
		{"handoff without a request", hear(asker, ""), "ls", false},
		{"removed from the list", hear(talk.Member("c9", "23"), "m1"), "ls", false},
		{"guest", hear(talk.Guest("c9", "21"), "m1"), "ls", false},
		{"owner in a channel", hear(talk.Channel("c9"), "m1"), "ls", false},
	} {
		to, id := a.PermissionPlace(c.turn, "Bash", []byte(`{"command":"`+c.command+`"}`))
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
		changeMember(t, a, c.userID, c.member)
		requester := talk.Member("c9", c.userID)
		want, wantID := talk.OwnerDM, ""
		if c.member {
			want, wantID = requester, "m1"
		}
		if to, id := a.PermissionPlace(hear(requester, "m1"), "Bash", ls); to != want || id != wantID {
			t.Errorf("%s: to=%+v id=%q", c.name, to, id)
		}
	}
}
