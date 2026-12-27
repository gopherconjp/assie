package assistant

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"runtime/debug"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/gopherconjp/assie/internal/adapter/claude"
	"github.com/gopherconjp/assie/internal/app/assistant/query"
	"github.com/gopherconjp/assie/internal/app/assistant/talk"
	"github.com/gopherconjp/assie/internal/app/config"
	"github.com/gopherconjp/assie/internal/app/handover"
	"github.com/gopherconjp/assie/internal/app/store"
	"github.com/gopherconjp/assie/internal/pkg/socket"
)

func queryOf(name string, args any) query.Query {
	q, err := query.New(name, "", args)
	if err != nil {
		panic(err)
	}
	return q
}

func in(r *turn, q query.Query) query.Query {
	q.Turn = r.key
	return q
}

func from(req claude.Request, q query.Query) query.Query {
	for _, e := range req.Env {
		if key, ok := strings.CutPrefix(e, query.TurnEnv+"="); ok {
			q.Turn = key
		}
	}
	return q
}

func ask(t *testing.T, a *Assistant, q query.Query) string {
	t.Helper()
	b, err := json.Marshal(q)
	if err != nil {
		t.Fatal(err)
	}
	var received query.Query
	if err = json.Unmarshal(b, &received); err != nil {
		t.Fatal(err)
	}
	out, err := a.answer(t.Context(), received)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

//nolint:paralleltest
func TestAssistant_routineList(t *testing.T) {
	old := time.Local
	time.Local = time.FixedZone("JST", 9*60*60)
	t.Cleanup(func() { time.Local = old })
	a, st, _ := newAgent(t, &RunnerMock{})
	if got := ask(t, a, query.Query{Name: query.Routines}); got != "{\n \"routines\": []\n}" {
		t.Errorf("empty list: %s", got)
	}
	a.cfg.Routines = []config.Routine{{Name: "mail", Every: 4 * time.Hour, Prompt: "メールを見る"}}
	yaml := "- name: 朝の確認\n  at: \"09:00\"\n  days: [1, 5]\n  prompt: 予定を見る\n- name: mail\n  every: 4h\n  prompt: x\n- name: 復帰\n  after_gap: 30m\n  prompt: x\n"
	if err := os.WriteFile(a.cfg.RoutinesPath(), []byte(yaml), 0o600); err != nil {
		t.Fatal(err)
	}
	last := time.Date(2026, 12, 22, 20, 0, 0, 5, time.UTC)
	if err := st.Update(func(s *store.State) bool { s.RoutineLast["every=4h0m0s mail"] = last; return true }); err != nil {
		t.Fatal(err)
	}
	var got struct {
		Routines []map[string]any
		Skipped  []string
	}
	if err := json.Unmarshal([]byte(ask(t, a, query.Query{Name: query.Routines})), &got); err != nil {
		t.Fatal(err)
	}
	want := []map[string]any{{"name": "mail", "every": "4h0m0s", "last": "2026-12-23T05:00:00+09:00", "source": "config.yaml"}, {"name": "朝の確認", "at": "09:00", "days": []any{1.0, 5.0}, "source": "routines.yaml"}, {"name": "復帰", "after_gap": "30m0s", "source": "routines.yaml"}}
	if diff := cmp.Diff(want, got.Routines); diff != "" {
		t.Errorf("(-want +got):\n%s", diff)
	}
	if len(got.Skipped) != 1 || !strings.Contains(got.Skipped[0], "duplicate") {
		t.Errorf("skipped=%q", got.Skipped)
	}
	if err := os.WriteFile(a.cfg.RoutinesPath(), []byte("- name: a: b\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if out := ask(t, a, query.Query{Name: query.Routines}); !strings.Contains(out, `"mail"`) || !strings.Contains(out, "skipped") {
		t.Errorf("broken file must be reported: %s", out)
	}
}

func TestAssistant_status(t *testing.T) {
	t.Parallel()
	t.Run("shows only listed fields", func(t *testing.T) {
		t.Parallel()
		a, _, _ := newAgent(t, &RunnerMock{})
		a.self = "/bin/assie"
		a.permissions.allowed, a.permissions.mode = []string{"Read"}, "default"
		a.cfg.Discord = config.Discord{TokenEnv: "SECRET_ENV", GuildID: "g1", OwnerID: "owner1", Channels: []string{"c1"}}
		a.cfg.Purpose = "secret purpose"
		a.cfg.ContextCommands = []config.ContextCommand{{Name: "issues", Run: []string{"gh", "secret-arg"}}}
		out := ask(t, a, query.Query{Name: query.Status})
		var got map[string]any
		if err := json.Unmarshal([]byte(out), &got); err != nil {
			t.Fatal(err)
		}
		want := []string{"agent_model", "agent_model_switched", "allowed_tools", "context_commands", "permission_mode", "permission_mode_switched", "started_at", "supervisor_version", "version", "watch"}
		if keys := slices.Sorted(maps.Keys(got)); !slices.Equal(keys, want) {
			t.Errorf("keys=%q", keys)
		}
		for _, s := range []string{`"Read"`, `"Bash(/bin/assie fetch`, `"issues"`, `"g1"`, `"c1"`} {
			if !strings.Contains(out, s) {
				t.Errorf("missing %s: %s", s, out)
			}
		}
		for _, s := range []string{"SECRET_ENV", "owner1", "secret"} {
			if strings.Contains(out, s) {
				t.Errorf("must not show %q: %s", s, out)
			}
		}
	})

	t.Run("shows the version of the supervisor", func(t *testing.T) {
		t.Parallel()
		for said, want := range map[string]string{
			`{"type":"start","version":"v0.0.1"}`: "v0.0.1",
			`{"type":"start"}`:                    "",
		} {
			a, _, _ := newAgent(t, &RunnerMock{})
			link, _ := handover.Connect(t.Context(), strings.NewReader(said+"\n"), io.Discard)
			<-link.Orphaned()
			a.RunUnder(link, "/copy/assie")
			var got map[string]any
			if err := json.Unmarshal([]byte(ask(t, a, query.Query{Name: query.Status})), &got); err != nil {
				t.Fatal(err)
			}
			if got["supervisor_version"] != want || got["version"] != Version() {
				t.Errorf("%s: supervisor_version=%q version=%q", said, got["supervisor_version"], got["version"])
			}
		}
	})
}

func TestAssistant_ServeQueries(t *testing.T) {
	t.Parallel()
	a, _, _ := newAgent(t, &RunnerMock{})
	dir, err := os.MkdirTemp("", "query")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	path := filepath.Join(dir, "q.sock")
	ln, err := socket.Listen(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = a.ServeQueries(t.Context(), ln) }()
	var out bytes.Buffer
	if err := query.Send(t.Context(), path, query.Query{Name: query.Routines}, &out); err != nil || !strings.Contains(out.String(), `"routines"`) {
		t.Fatalf("out=%q err=%v", out.String(), err)
	}
	for _, name := range []string{"x", ""} {
		if err := query.Send(t.Context(), path, query.Query{Name: name}, &out); err == nil || err.Error() != fmt.Sprintf("常駐プロセスが知らない問い合わせです: %q", name) {
			t.Errorf("%q must be an unknown query: %v", name, err)
		}
	}
}

func TestAssistant_answer(t *testing.T) {
	t.Parallel()
	a, st, _ := newAgent(t, &RunnerMock{})
	addOpenItem(t, st, store.Item{Kind: store.KindTask, Title: "x"})
	dm := a.turns.begin(inDM, "")
	v := versionIn(t, ask(t, a, in(dm, query.Query{Name: query.Notes})))
	for _, q := range []query.Query{
		queryOf(query.Board, query.CloseArgs{ItemID: 1}),
		queryOf(query.Close, map[string]any{"item_id": 1, "reason": "送った", "all": true}),
		queryOf(query.EditNotes, map[string]any{"version": v, "new": "x", "number": 1}),
	} {
		if _, err := a.answer(t.Context(), in(dm, q)); err == nil || !strings.Contains(err.Error(), q.Name+" の引数を読めません") {
			t.Errorf("%s: err=%v", q.Name, err)
		}
	}
	if len(a.openItems()) != 1 || versionIn(t, ask(t, a, in(dm, query.Query{Name: query.Notes}))) != v {
		t.Error("a refused query changed something")
	}
}

func Test_buildVersion(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]string{"v0.6.0": "v0.6.0", "v0.6.0+dirty": "v0.6.0+dirty", "(devel)": "(devel)", "": "unknown"} {
		if got := buildVersion(&debug.BuildInfo{Main: debug.Module{Version: in}}); got != want {
			t.Errorf("%q: got %q, want %q", in, got, want)
		}
	}
}

func TestAssistant_requestDeploy(t *testing.T) {
	t.Parallel()
	a, _, _ := newAgent(t, replies(claude.Result{}, nil))
	if _, err := a.answer(t.Context(), query.Query{Name: query.Deploy}); err == nil {
		t.Error("without a supervisor the request must fail")
	}
	in, parent := io.Pipe()
	var out bytes.Buffer
	link, _ := handover.Connect(t.Context(), in, &out)
	a.RunUnder(link, "/copy/assie")
	if got := ask(t, a, query.Query{Name: query.Deploy}); got != deployAccepted || out.String() != "{\"type\":\"deploy\"}\n" {
		t.Errorf("answered %q, said %q", got, out.String())
	}
	member := a.turns.talk(talk.Member("c9", "21"))
	if _, err := a.answer(t.Context(), query.Query{Name: query.Deploy, Turn: member.key}); err == nil {
		t.Error("a member's request must not replace the daemon")
	}
	if got := ask(t, a, query.Query{Name: query.Status}); strings.Contains(got, `"deploy"`) {
		t.Errorf("status=%s", got)
	}
	if _, err := io.WriteString(parent, `{"type":"deploy","deploy":{"state":"waiting","version":"v2","at":"2026-12-23T00:00:00.5Z"}}`+"\n"); err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(5 * time.Second); link.Deploy() == nil && time.Now().Before(deadline); {
		time.Sleep(time.Millisecond)
	}
	var status struct{ Deploy handover.Status }
	if err := json.Unmarshal([]byte(ask(t, a, query.Query{Name: query.Status})), &status); err != nil {
		t.Fatal(err)
	}
	if d := status.Deploy; d.State != handover.Waiting || d.Version != "v2" || d.At.Nanosecond() != 0 {
		t.Errorf("deploy=%+v", d)
	}
	_ = parent.Close()
	if _, err := a.runAgent(t.Context(), "p", ""); err != nil {
		t.Fatal(err)
	}
	req := reqs(a.llm.(*RunnerMock))[0]
	if !strings.Contains(req.MCPConfig, "/copy/assie") || strings.Contains(req.AppendSystem, "/copy/assie") {
		t.Errorf("the permission prompt runs from the copy, and the commands do not: %s", req.MCPConfig)
	}
}
