package agent

import (
	"bytes"
	"context"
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

	"github.com/gopherconjp/assie/internal/claude"
	"github.com/gopherconjp/assie/internal/config"
	"github.com/gopherconjp/assie/internal/socket"
	"github.com/gopherconjp/assie/internal/store"
	"github.com/gopherconjp/assie/internal/supervisor"
)

func query(name string, args any) Query {
	q, err := NewQuery(name, args)
	if err != nil {
		panic(err)
	}
	return q
}

func in(r *turn, q Query) Query {
	q.Turn = r.key
	return q
}

func from(req claude.Request, q Query) Query {
	for _, e := range req.Env {
		if key, ok := strings.CutPrefix(e, TurnEnv+"="); ok {
			q.Turn = key
		}
	}
	return q
}

func ask(t *testing.T, a *Agent, q Query) string {
	t.Helper()
	b, err := json.Marshal(q)
	if err != nil {
		t.Fatal(err)
	}
	var received Query
	if err := json.Unmarshal(b, &received); err != nil {
		t.Fatal(err)
	}
	out, err := a.answer(t.Context(), received)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestQueryRoutines(t *testing.T) {
	old := time.Local
	time.Local = time.FixedZone("JST", 9*60*60)
	t.Cleanup(func() { time.Local = old })
	a, st, _ := newAgent(t, &RunnerMock{})
	if got := ask(t, a, Query{Name: QueryRoutines}); got != "{\n \"routines\": []\n}" {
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
	if err := json.Unmarshal([]byte(ask(t, a, Query{Name: QueryRoutines})), &got); err != nil {
		t.Fatal(err)
	}
	want := []map[string]any{
		{"name": "mail", "every": "4h0m0s", "last": "2026-12-23T05:00:00+09:00", "source": "config.yaml"},
		{"name": "朝の確認", "at": "09:00", "days": []any{1.0, 5.0}, "source": "routines.yaml"},
		{"name": "復帰", "after_gap": "30m0s", "source": "routines.yaml"},
	}
	g, _ := json.Marshal(got.Routines)
	w, _ := json.Marshal(want)
	if !bytes.Equal(g, w) {
		t.Errorf("got %s\nwant %s", g, w)
	}
	if len(got.Skipped) != 1 || !strings.Contains(got.Skipped[0], "duplicate") {
		t.Errorf("skipped=%q", got.Skipped)
	}
	if err := os.WriteFile(a.cfg.RoutinesPath(), []byte("- name: a: b\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if out := ask(t, a, Query{Name: QueryRoutines}); !strings.Contains(out, `"mail"`) || !strings.Contains(out, "skipped") {
		t.Errorf("broken file must be reported: %s", out)
	}
}

func TestQueryStatusShowsOnlyListedFields(t *testing.T) {
	a, _, _ := newAgent(t, &RunnerMock{})
	a.self = "/bin/assie"
	a.permissions.allowed, a.permissions.mode = []string{"Read"}, "default"
	a.cfg.Discord = config.Discord{TokenEnv: "SECRET_ENV", GuildID: "g1", OwnerID: "owner1", Channels: []string{"c1"}}
	a.cfg.Purpose = "secret purpose"
	a.cfg.ContextCommands = []config.ContextCommand{{Name: "issues", Run: []string{"gh", "secret-arg"}}}
	out := ask(t, a, Query{Name: QueryStatus})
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
}

func TestQueryStatusShowsTheVersionOfTheSupervisor(t *testing.T) {
	for said, want := range map[string]string{
		`{"type":"start","version":"v0.0.1"}`: "v0.0.1",
		`{"type":"start"}`:                    "",
	} {
		a, _, _ := newAgent(t, &RunnerMock{})
		link, _ := supervisor.Connect(t.Context(), strings.NewReader(said+"\n"), io.Discard)
		<-link.Orphaned()
		a.RunUnder(link, "/copy/assie")
		var got map[string]any
		if err := json.Unmarshal([]byte(ask(t, a, Query{Name: QueryStatus})), &got); err != nil {
			t.Fatal(err)
		}
		if got["supervisor_version"] != want || got["version"] != Version() {
			t.Errorf("%s: supervisor_version=%q version=%q", said, got["supervisor_version"], got["version"])
		}
	}
}

func TestQueryGoesThroughSocket(t *testing.T) {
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
	if err := Ask(t.Context(), path, Query{Name: QueryRoutines}, &out); err != nil || !strings.Contains(out.String(), `"routines"`) {
		t.Fatalf("out=%q err=%v", out.String(), err)
	}
	for _, name := range []string{"x", ""} {
		if err := Ask(t.Context(), path, Query{Name: name}, &out); err == nil || err.Error() != fmt.Sprintf("常駐プロセスが知らない問い合わせです: %q", name) {
			t.Errorf("%q must be an unknown query: %v", name, err)
		}
	}
}

func TestArgumentsOfAnotherQueryAreRefused(t *testing.T) {
	a, st, _ := newAgent(t, &RunnerMock{})
	addOpenItem(t, st, store.Item{Kind: store.KindTask, Title: "x"})
	dm := a.turns.begin(inDM, "")
	v := versionIn(t, ask(t, a, in(dm, Query{Name: QueryNotes})))
	for _, q := range []Query{
		query(QueryBoard, CloseArgs{ItemID: 1}),
		query(QueryClose, map[string]any{"item_id": 1, "reason": "送った", "all": true}),
		query(QueryEditNotes, map[string]any{"version": v, "new": "x", "number": 1}),
	} {
		if _, err := a.answer(t.Context(), in(dm, q)); err == nil || !strings.Contains(err.Error(), q.Name+" の引数を読めません") {
			t.Errorf("%s: err=%v", q.Name, err)
		}
	}
	if len(a.openItems()) != 1 || versionIn(t, ask(t, a, in(dm, Query{Name: QueryNotes}))) != v {
		t.Error("a refused query changed something")
	}
}

func TestSystemPromptDoesNotChangeWithRoutines(t *testing.T) {
	llm := &RunnerMock{RunFunc: func(context.Context, claude.Request) (claude.Result, error) { return claude.Result{}, nil }}
	a, st, _ := newAgent(t, llm)
	for i := range 2 {
		if _, err := a.runAgent(t.Context(), "x", ""); err != nil {
			t.Fatal(err)
		}
		a.cfg.Routines = []config.Routine{{Name: "mail", Every: 4 * time.Hour, Prompt: "x"}}
		if err := st.Update(func(s *store.State) bool { s.RoutineLast["every=4h0m0s mail"] = time.Unix(int64(i), 0); return true }); err != nil {
			t.Fatal(err)
		}
	}
	got := reqs(llm)
	if got[0].AppendSystem != got[1].AppendSystem {
		t.Error("system prompt must stay the same")
	}
	if !strings.Contains(got[0].AppendSystem, a.self+" --help") {
		t.Errorf("system prompt must point to the help: %s", got[0].AppendSystem)
	}
}

func TestBuildVersion(t *testing.T) {
	for in, want := range map[string]string{"v0.6.0": "v0.6.0", "v0.6.0+dirty": "v0.6.0+dirty", "(devel)": "(devel)", "": "unknown"} {
		if got := buildVersion(&debug.BuildInfo{Main: debug.Module{Version: in}}); got != want {
			t.Errorf("%q: got %q, want %q", in, got, want)
		}
	}
}
