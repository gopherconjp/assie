package assistant

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/gopherconjp/assie/internal/adapter/claude"
	"github.com/gopherconjp/assie/internal/app/assistant/prompt"
	"github.com/gopherconjp/assie/internal/app/assistant/talk"
	"github.com/gopherconjp/assie/internal/app/config"
	"github.com/gopherconjp/assie/internal/app/store"
)

func Test_agent_runTurn(t *testing.T) {
	t.Parallel()
	t.Run("only the talk in the owners DM may change shared checkouts", func(t *testing.T) {
		t.Parallel()
		llm := replies(claude.Result{Text: prompt.NoReport, SessionID: "s"}, nil)
		a, _, _ := newAgent(t, llm)
		logs := logOf(a)
		var failure error
		a.process.keepCheckouts = func(_ context.Context, dir string) ([]string, error) {
			if dir != a.cfg.Claude.Workdir {
				t.Errorf("dir=%q", dir)
			}
			return []string{"wrap"}, failure
		}
		runRoutine := func() { a.routines.run(t.Context(), config.Routine{Name: "monitor", Prompt: "p"}, nil) }
		runRoutine()
		runTurn(t, a, "承認した項目", "")
		converse(t, a, Msg{Place: talk.Channel("c9"), ID: "1", Text: "依頼"})
		converse(t, a, fromMember("2", "依頼"))
		converse(t, a, dm("3", "依頼"))
		if logs.Len() > 0 {
			t.Errorf("nothing failed yet: %s", logs)
		}
		failure = errors.New("使えない")
		runRoutine()
		hasLog(t, logs, `msg="shared checkouts are not protected" from=ルーティン「monitor」 err=使えない`)
		wraps := pluck(reqs(llm), func(r claude.Request) string { return strings.Join(r.Wrap, " ") })
		if !slices.Equal(wraps, []string{"wrap", "wrap", "wrap", "wrap", "", "wrap"}) {
			t.Errorf("wraps=%q", wraps)
		}
	})

	t.Run("request", func(t *testing.T) {
		t.Parallel()
		var deadline time.Time
		llm := &RunnerMock{RunFunc: func(ctx context.Context, _ claude.Request) (claude.Result, error) {
			deadline, _ = ctx.Deadline()
			return claude.Result{}, nil
		}}
		a, _, _ := newAgent(t, llm)
		a.process.self = "/opt/assie"
		a.agent.cfg.AsksPermission = false
		a.settings.Config.PermissionMode = "plan"
		runTurn(t, a, "依頼", "s1")
		req := reqs(llm)[0]
		if req.Prompt != "依頼" || req.Resume != "s1" || !req.Persist || req.Dir != a.cfg.Claude.Workdir || req.PermissionMode != "plan" {
			t.Errorf("req=%+v", req)
		}
		if want := []string{"Edit(/" + a.cfg.StateDir + "/state.json*)", "Edit(/" + a.cfg.StateDir + "/notes.md*)", "Edit(/" + a.cfg.StateDir + "/routines.yaml*)"}; !slices.Equal(req.DisallowedTools, want) {
			t.Errorf("disallowed=%q", req.DisallowedTools)
		}
		if req.MCPConfig != "" || req.PermissionTool != "" {
			t.Errorf("must not ask when ask_permission is off: %+v", req)
		}
		if left := time.Until(deadline); left <= 0 || left > a.cfg.Claude.Timeout {
			t.Errorf("deadline in %v", left)
		}
		a.process.self, a.agent.cfg.AsksPermission = "", true
		runTurn(t, a, "依頼", "")
		if req := reqs(llm)[1]; req.PermissionTool != "" || req.AllowedTools != nil {
			t.Errorf("cannot ask without the binary: %+v", req)
		}
		a.agent.cfg.AsksPermission = false
		runTurn(t, a, "依頼", "")
		if req := reqs(llm)[2]; req.PermissionTool != "" {
			t.Errorf("neither wants to ask nor can: %+v", req)
		}
	})

	t.Run("adds fetch and permission tool", func(t *testing.T) {
		t.Parallel()
		llm := replies(claude.Result{}, nil)
		a, _, _ := newAgent(t, llm)
		a.process.self = "/opt/assie"
		runTurn(t, a, "x", "")
		req := reqs(llm)[0]
		fetch := "/opt/assie fetch"
		if !slices.Contains(req.AllowedTools, "Bash("+fetch+" *)") || !strings.Contains(req.AppendSystem, fetch) {
			t.Errorf("fetch tool: %v", req.AllowedTools)
		}
		if req.PermissionTool != "mcp__assie__approve" || !strings.Contains(req.MCPConfig, "permission-mcp") {
			t.Errorf("permission: %q %q", req.PermissionTool, req.MCPConfig)
		}
	})

	t.Run("rereads permissions", func(t *testing.T) {
		t.Parallel()
		llm := replies(claude.Result{}, nil)
		base, st, chat := newAgent(t, llm)
		cfg := *base.cfg
		cfg.Path = filepath.Join(t.TempDir(), "config.yaml")
		a := New(&cfg, st, llm, chat, "/bin/assie", base.log)
		a.process.self = ""
		write := func(body string) {
			t.Helper()
			if err := os.WriteFile(a.cfg.Path, []byte(body), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		write("discord:\n  guild_id: g\n  owner_id: o\nclaude:\n  workdir: /w\n  allowed_tools: [Read, Grep]\n  permission_mode: acceptEdits\n")
		runTurn(t, a, "x", "")
		write("discord: [broken")
		runTurn(t, a, "x", "")
		for i, got := range reqs(llm) {
			if !slices.Equal(got.AllowedTools, []string{"Read", "Grep"}) || got.PermissionMode != "acceptEdits" {
				t.Errorf("run %d: %v %q", i, got.AllowedTools, got.PermissionMode)
			}
		}
	})

	t.Run("denies config dir", func(t *testing.T) {
		t.Parallel()
		llm := replies(claude.Result{}, nil)
		a, _, _ := newAgent(t, llm)
		a.agent.limits.Config.Path = "/home/u/.config/assie/config.yaml"
		runTurn(t, a, "x", "")
		want := []string{"Edit(/" + a.cfg.StateDir + "/state.json*)", "Edit(/" + a.cfg.StateDir + "/notes.md*)", "Edit(/" + a.cfg.StateDir + "/routines.yaml*)", "Read(//home/u/.config/assie/**)", "Edit(//home/u/.config/assie/**)"}
		if got := reqs(llm)[0].DisallowedTools; !slices.Equal(got, want) {
			t.Errorf("disallowed tools: %v", got)
		}
	})

	t.Run("system prompt does not change with routines", func(t *testing.T) {
		t.Parallel()
		llm := replies(claude.Result{}, nil)
		a, st, _ := newAgent(t, llm)
		for i := range 2 {
			runTurn(t, a, "x", "")
			a.routines.Fixed = []config.Routine{{Name: "mail", Every: 4 * time.Hour, Prompt: "x"}}
			if err := st.Update(func(s *store.State) bool { s.RoutineLast["every=4h0m0s mail"] = time.Unix(int64(i), 0); return true }); err != nil {
				t.Fatal(err)
			}
		}
		got := reqs(llm)
		if got[0].AppendSystem != got[1].AppendSystem {
			t.Error("system prompt must stay the same")
		}
		if !strings.Contains(got[0].AppendSystem, a.process.self+" --help") {
			t.Errorf("system prompt must point to the help: %s", got[0].AppendSystem)
		}
	})

	t.Run("limits the time unless messages can still arrive", func(t *testing.T) {
		t.Parallel()
		for _, tt := range []struct {
			name string
			live *claude.Live
			want bool
		}{
			{"alone", nil, true},
			{"live", &claude.Live{}, false},
		} {
			var left time.Duration
			var limited bool
			a, _, _ := newAgent(t, &RunnerMock{RunFunc: func(ctx context.Context, _ claude.Request) (claude.Result, error) {
				var until time.Time
				until, limited = ctx.Deadline()
				left = time.Until(until)
				return claude.Result{}, nil
			}})
			a.agent.cfg.Timeout = time.Hour
			if _, err := a.agent.runTurn(t.Context(), a.talks.turns.talk(talk.OwnerDM), tt.live, "依頼", ""); err != nil {
				t.Fatal(err)
			}
			if limited != tt.want || (limited && left <= guestTimeout) {
				t.Errorf("%s: limited=%v left=%v", tt.name, limited, left)
			}
		}
	})

	t.Run("guest without limits never runs", func(t *testing.T) {
		t.Parallel()
		llm := replies(claude.Result{Text: "ok"}, nil)
		a, _, _ := newAgent(t, llm)
		a.process.self = ""
		if _, err := a.agent.runTurn(t.Context(), a.talks.turns.hear(fromGuest("m", "調べて")), nil, "調べて", ""); err == nil || len(reqs(llm)) != 0 {
			t.Errorf("err=%v runs=%d", err, len(reqs(llm)))
		}
	})
}
