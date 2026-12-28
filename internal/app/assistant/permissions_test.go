package assistant

import (
	"bytes"
	"context"
	"log/slog"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/synctest"

	"github.com/gopherconjp/assie/internal/adapter/claude"
	"github.com/gopherconjp/assie/internal/adapter/claude/permission"
	"github.com/gopherconjp/assie/internal/app/assistant/query"
	"github.com/gopherconjp/assie/internal/app/assistant/talk"
	"github.com/gopherconjp/assie/internal/app/assistant/workload"
	"github.com/gopherconjp/assie/internal/app/store"
)

func Test_permissionFile_reload(t *testing.T) {
	t.Parallel()
	t.Run("keeps last read values", func(t *testing.T) {
		t.Parallel()
		var log bytes.Buffer
		p := permissionFile{path: filepath.Join(t.TempDir(), "config.yaml"), log: slog.New(slog.NewTextHandler(&log, nil)), allowed: []string{"Glob"}, mode: "plan"}
		check := func(name string, read func() ([]string, string), wantAllowed []string, wantMode string) {
			t.Helper()
			if allowed, mode := read(); !slices.Equal(allowed, wantAllowed) || mode != wantMode {
				t.Errorf("%s: %q %q", name, allowed, mode)
			}
		}
		check("no file", p.reload, []string{"Glob"}, "plan")
		if n := strings.Count(log.String(), "reload config"); n != 1 {
			t.Errorf("a failed read must be logged once: %s", log.String())
		}
		writeFile(t, p.path, "discord:\n  guild_id: g\n  owner_id: o\nclaude:\n  workdir: /w\n  allowed_tools: [Read, Grep]\n  permission_mode: acceptEdits\n")
		check("last does not read the file", p.last, []string{"Glob"}, "plan")
		check("reload", p.reload, []string{"Read", "Grep"}, "acceptEdits")
		check("last after reload", p.last, []string{"Read", "Grep"}, "acceptEdits")
		writeFile(t, p.path, "discord: [broken")
		check("broken file", p.reload, []string{"Read", "Grep"}, "acceptEdits")
		if n := strings.Count(log.String(), "reload config"); n != 2 {
			t.Errorf("a broken file must be logged: %s", log.String())
		}
	})

	t.Run("without path is not read", func(t *testing.T) {
		t.Parallel()
		var log bytes.Buffer
		p := permissionFile{log: slog.New(slog.NewTextHandler(&log, nil)), allowed: []string{"Read"}, mode: "plan"}
		if allowed, mode := p.reload(); !slices.Equal(allowed, []string{"Read"}) || mode != "plan" || log.Len() != 0 {
			t.Errorf("%q %q log=%s", allowed, mode, log.String())
		}
	})
}

type askFunc func(permission.Request) permission.Decision

func (f askFunc) AskPermission(_ context.Context, req permission.Request) (permission.Decision, error) {
	return f(req), nil
}

func TestAssistant_AskFromTurns(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		llm, press := &RunnerMock{}, make(chan struct{})
		a, _, chat := newAgent(t, llm)
		a.cfg.Claude.Parallel = 1
		a, st := restart(t, a, chat)
		asker := a.AskFromTurns(askFunc(func(req permission.Request) permission.Decision {
			if want := "承認した項目の実行（#1 `${HOME} 'x' **y**`）"; req.From != want {
				t.Errorf("from=%q", req.From)
			}
			<-press
			return permission.Decision{Allow: true}
		}))
		llm.RunFunc = func(ctx context.Context, req claude.Request) (claude.Result, error) {
			if !strings.Contains(req.Prompt, "尋ねる作業") {
				return claude.Result{Text: "済みました"}, nil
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
			d, err := asker.AskPermission(ctx, permission.Request{Turn: from(req, query.Query{}).Turn})
			if !d.Allow {
				t.Errorf("decision=%+v", d)
			}
			return claude.Result{Text: "許可をもらいました"}, err
		}
		defer running(t.Context(), a)()
		var ids []int
		for _, action := range []string{"尋ねる作業", "ほかの作業"} {
			ids = append(ids, addOpenItem(t, st, store.Item{Kind: store.KindTask, Title: "${HOME}\n`x` **y**", Action: action}))
			if err := a.Decide(t.Context(), ids[len(ids)-1], ActionApprove, ""); err != nil {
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
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
	t.Setenv("HOME", home)
	a, _, _ := newAgent(t, &RunnerMock{})
	a.process.accountEmail = func() (string, error) { return "me@example.com", nil }
	a.process.self = "/opt/assie"
	a.agent.cfg.Bin, a.agent.cfg.Workdir = "/opt/claude-cli", filepath.Join(home, "work")
	a.agent.cfg.Path = filepath.Join(home, ".config/assie/config.yaml")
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
		asked := false
		asker := a.AskFromTurns(askFunc(func(permission.Request) permission.Decision {
			asked = true
			if h := a.health(); h.Permissions != c.permissions || h.Works[0].Asking != c.asking {
				t.Errorf("%s: health=%+v", c.name, h)
			}
			return permission.Decision{}
		}))
		if _, err := asker.AskPermission(t.Context(), permission.Request{Turn: c.turn, ToolName: c.tool, Input: ls}); err != nil || !asked {
			t.Errorf("%s: asked=%v err=%v", c.name, asked, err)
		}
		if h := a.health(); h.Permissions != 0 || h.Works[0].Asking {
			t.Errorf("%s: health=%+v after the answer", c.name, h)
		}
	}
}
