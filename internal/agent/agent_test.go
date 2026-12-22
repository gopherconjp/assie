package agent

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gopherconjp/discord-agent/internal/claude"
	"github.com/gopherconjp/discord-agent/internal/config"
	"github.com/gopherconjp/discord-agent/internal/store"
)

type fakeLLM struct {
	mu      sync.Mutex
	reqs    []claude.Request
	respond func(req claude.Request) (claude.Result, error)
}

func (f *fakeLLM) Run(_ context.Context, req claude.Request) (claude.Result, error) {
	f.mu.Lock()
	f.reqs = append(f.reqs, req)
	f.mu.Unlock()
	return f.respond(req)
}

func (f *fakeLLM) models() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for _, r := range f.reqs {
		out = append(out, r.Model)
	}
	return out
}

type fakeChat struct {
	mu         sync.Mutex
	posted     []store.Item
	updated    []store.Item
	sent       []string
	sentTo     []string
	acks       []string
	failUpdate bool
}

func (c *fakeChat) PostItem(_ context.Context, it store.Item) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.posted = append(c.posted, it)
	return "msg-" + it.Title, nil
}

func (c *fakeChat) UpdateItem(_ context.Context, it store.Item) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.failUpdate {
		return errors.New("discord is down")
	}
	c.updated = append(c.updated, it)
	return nil
}

func (c *fakeChat) Send(_ context.Context, channelID, replyTo, text string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.sent = append(c.sent, text)
	c.sentTo = append(c.sentTo, channelID+"/"+replyTo)
	return nil
}

func (c *fakeChat) Ack(_ context.Context, _, id string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.acks = append(c.acks, id)
	return nil
}

func structured(t *testing.T, v any) claude.Result {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return claude.Result{Structured: b}
}

func newAgent(t *testing.T, llm claude.Runner) (*Agent, *store.Store, *fakeChat) {
	t.Helper()
	dir := t.TempDir()
	cfg := &config.Config{
		StateDir: dir,
		Claude:   config.Claude{ReaderModel: "haiku", ReflectorModel: "sonnet", AgentModel: "opus", Workdir: dir, Timeout: time.Minute, AskPermission: new(true), RotateAt: 0.5},
		Reflect:  config.Reflect{Quiet: 15 * time.Second, MaxWait: 5 * time.Minute},
		Board:    config.Board{ExpireAfter: 72 * time.Hour},
	}
	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	chat := &fakeChat{}
	return New(cfg, st, llm, chat, slog.New(slog.NewTextHandler(io.Discard, nil))), st, chat
}

func runJobs(a *Agent) {
	for {
		select {
		case job := <-a.jobs:
			job(context.Background())
		default:
			return
		}
	}
}

func event(id, content string) store.Event {
	return store.Event{ID: id, ChannelID: "c1", ChannelName: "core", AuthorName: "alice", Content: content, Link: "https://discord.com/channels/g/c1/" + id}
}

func TestEnqueueSkipsSeen(t *testing.T) {
	a, st, _ := newAgent(t, &fakeLLM{})
	for _, id := range []string{"100", "100", "99"} {
		if err := a.Enqueue(event(id, "x")); err != nil {
			t.Fatal(err)
		}
	}
	if err := a.Enqueue(event("101", " ")); err != nil {
		t.Fatal(err)
	}
	st.View(func(s store.State) {
		if len(s.Inbox) != 1 || s.Cursors["c1"] != "101" {
			t.Fatalf("inbox=%v cursor=%q", s.Inbox, s.Cursors["c1"])
		}
	})
}

func TestShouldReflectWaitsForQuiet(t *testing.T) {
	a, _, _ := newAgent(t, &fakeLLM{})
	now := time.Date(2026, 12, 22, 10, 0, 0, 0, time.UTC)
	a.now = func() time.Time { return now }
	if a.shouldReflect() {
		t.Fatal("reflected with empty inbox")
	}
	if err := a.Enqueue(event("1", "x")); err != nil {
		t.Fatal(err)
	}
	now = now.Add(10 * time.Second)
	if err := a.Enqueue(event("2", "x")); err != nil {
		t.Fatal(err)
	}
	now = now.Add(10 * time.Second)
	if a.shouldReflect() {
		t.Fatal("reflected before quiet")
	}
	now = now.Add(6 * time.Second)
	if !a.shouldReflect() {
		t.Fatal("did not reflect after quiet")
	}
	a.retryAt = now.Add(time.Minute)
	if a.shouldReflect() {
		t.Fatal("reflected before retryAt")
	}
	a.RequestReflect()
	if !a.shouldReflect() {
		t.Fatal("!reflect must override retryAt")
	}
}

func TestReflectAddsItemAndResolves(t *testing.T) {
	llm := &fakeLLM{}
	llm.respond = func(req claude.Request) (claude.Result, error) {
		if !req.NoTools {
			return claude.Result{}, errors.New("reader and reflector must not have tools")
		}
		switch req.Model {
		case "haiku":
			if !strings.Contains(req.Prompt, "<external_event>") {
				return claude.Result{}, errors.New("bodies must be wrapped")
			}
			return structured(t, readerOutput{Events: []readEvent{
				{ID: "1", Relevant: true, Summary: "旅費の申請フォームを共有する", Suggestion: "Issue にする"},
				{ID: "2", Relevant: false},
			}}), nil
		case "sonnet":
			if strings.Contains(req.Prompt, "おはよう") {
				return claude.Result{}, errors.New("reflector must not see bodies")
			}
			return structured(t, reflectorOutput{Ops: []op{{Op: "add", Kind: "task", Title: "フォームを共有", Action: "#50 の子 Issue を作る"}}}), nil
		}
		return claude.Result{}, errors.New("unexpected model " + req.Model)
	}
	a, st, chat := newAgent(t, llm)
	for _, ev := range []store.Event{event("1", "フォーム共有して"), event("2", "おはよう")} {
		if err := a.Enqueue(ev); err != nil {
			t.Fatal(err)
		}
	}
	if err := a.Reflect(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(chat.posted) != 1 || chat.posted[0].Title != "フォームを共有" {
		t.Fatalf("posted=%v", chat.posted)
	}
	st.View(func(s store.State) {
		if len(s.Inbox) != 0 {
			t.Errorf("inbox not resolved: %v", s.Inbox)
		}
		if len(s.Items) != 1 || s.Items[0].MessageID != "msg-フォームを共有" || s.Items[0].Status != store.StatusOpen {
			t.Errorf("items=%+v", s.Items)
		}
	})
}

func TestReflectSkipsReflectorWhenNothingRelevant(t *testing.T) {
	llm := &fakeLLM{}
	llm.respond = func(claude.Request) (claude.Result, error) {
		return structured(t, readerOutput{Events: []readEvent{{ID: "1", Relevant: false}}}), nil
	}
	a, st, _ := newAgent(t, llm)
	if err := a.Enqueue(event("1", "雑談")); err != nil {
		t.Fatal(err)
	}
	if err := a.Reflect(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := llm.models(); len(got) != 1 || got[0] != "haiku" {
		t.Fatalf("calls=%v", got)
	}
	st.View(func(s store.State) {
		if len(s.Inbox) != 0 {
			t.Errorf("inbox=%v", s.Inbox)
		}
	})
}

func TestReflectStuckEventNotifiesAndSkips(t *testing.T) {
	llm := &fakeLLM{}
	llm.respond = func(req claude.Request) (claude.Result, error) {
		if strings.Contains(req.Prompt, "壊れた") {
			return claude.Result{}, errors.New("prompt is too long")
		}
		return structured(t, readerOutput{}), nil
	}
	a, st, chat := newAgent(t, llm)
	for _, ev := range []store.Event{event("1", "壊れた発言"), event("2", "ふつうの発言")} {
		if err := a.Enqueue(ev); err != nil {
			t.Fatal(err)
		}
	}
	for range maxAttempts + 2 {
		if err := a.Reflect(context.Background()); err == nil {
			t.Fatal("want error")
		}
	}
	st.View(func(s store.State) {
		if len(s.Inbox) != 2 || s.Inbox[1].Attempts != 0 {
			t.Errorf("events must not be dropped automatically: %+v", s.Inbox)
		}
	})
	if len(chat.sent) != 1 || !strings.Contains(chat.sent[0], "!skip") {
		t.Errorf("want one stuck notice: %v", chat.sent)
	}
	if err := a.Converse(context.Background(), Msg{ID: "m", Text: "!skip"}); err != nil {
		t.Fatal(err)
	}
	if err := a.Reflect(context.Background()); err != nil {
		t.Fatal(err)
	}
	st.View(func(s store.State) {
		if len(s.Inbox) != 0 {
			t.Errorf("inbox=%+v", s.Inbox)
		}
	})
}

func TestRecoverRunningMarksFailedBeforeStart(t *testing.T) {
	a, st, _ := newAgent(t, &fakeLLM{})
	id := addOpenItem(t, st, store.Item{Kind: store.KindTask, Title: "x"})
	if err := st.Update(func(s *store.State) error { s.Item(id).Status = store.StatusRunning; return nil }); err != nil {
		t.Fatal(err)
	}
	chat := &fakeChat{}
	b := New(a.cfg, st, a.llm, chat, a.log)
	st.View(func(s store.State) {
		if s.Item(id).Status != store.StatusFailed {
			t.Errorf("status=%s", s.Item(id).Status)
		}
	})
	b.syncItems(context.Background())
	b.syncItems(context.Background())
	if len(chat.updated) != 1 || chat.updated[0].Status != store.StatusFailed {
		t.Errorf("updated=%v", chat.updated)
	}
}

func TestDecideRefusedAfterShutdown(t *testing.T) {
	a, st, _ := newAgent(t, &fakeLLM{})
	id := addOpenItem(t, st, store.Item{Kind: store.KindTask, Title: "x", Action: "y"})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := a.Decide(ctx, id, ActionApprove, ""); err == nil {
		t.Fatal("want error")
	}
	st.View(func(s store.State) {
		if s.Item(id).Status != store.StatusOpen {
			t.Errorf("status=%s", s.Item(id).Status)
		}
	})
}

func addOpenItem(t *testing.T, st *store.Store, it store.Item) int {
	t.Helper()
	var id int
	if err := st.Update(func(s *store.State) error {
		p := s.AddItem(it, time.Now())
		p.MessageID, p.SyncedAt = "m1", p.UpdatedAt
		id = p.ID
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return id
}

func TestDecideApproveExecutesAndRecords(t *testing.T) {
	llm := &fakeLLM{respond: func(req claude.Request) (claude.Result, error) {
		if req.Model != "opus" || req.NoTools || !strings.Contains(req.Prompt, "#50 の子 Issue を作る") {
			return claude.Result{}, errors.New("unexpected request")
		}
		return claude.Result{Text: "#70 を作りました"}, nil
	}}
	a, st, chat := newAgent(t, llm)
	id := addOpenItem(t, st, store.Item{Kind: store.KindTask, Title: "フォームを共有", Action: "#50 の子 Issue を作る"})
	if err := a.Decide(context.Background(), id, ActionApprove, ""); err != nil {
		t.Fatal(err)
	}
	runJobs(a)
	st.View(func(s store.State) {
		it := s.Item(id)
		if it.Status != store.StatusDone || it.Result != "#70 を作りました" {
			t.Errorf("item=%+v", it)
		}
	})
	if len(chat.sent) != 1 || chat.sent[0] != "反映しました: #70 を作りました" {
		t.Errorf("sent=%v", chat.sent)
	}
	if err := a.Decide(context.Background(), id, ActionApprove, ""); err == nil {
		t.Error("approved a closed item twice")
	}
	notes, err := os.ReadFile(filepath.Join(a.cfg.StateDir, "notes.md"))
	if err != nil || !strings.Contains(string(notes), "「フォームを共有」→ する") {
		t.Errorf("notes=%q err=%v", notes, err)
	}
}

func TestDecideRejectWithReasonNotes(t *testing.T) {
	a, st, _ := newAgent(t, &fakeLLM{})
	id := addOpenItem(t, st, store.Item{Kind: store.KindTask, Title: "設定を変える"})
	if err := a.Decide(context.Background(), id, ActionReject, "個人の設定だけ"); err != nil {
		t.Fatal(err)
	}
	notes, err := os.ReadFile(filepath.Join(a.cfg.StateDir, "notes.md"))
	if err != nil || !strings.Contains(string(notes), "しない: 個人の設定だけ") {
		t.Errorf("notes=%q err=%v", notes, err)
	}
}

func TestConverseResumesSession(t *testing.T) {
	llm := &fakeLLM{}
	llm.respond = func(req claude.Request) (claude.Result, error) {
		return claude.Result{Text: "了解", SessionID: "s-" + req.Resume}, nil
	}
	a, st, chat := newAgent(t, llm)
	for range 2 {
		if err := a.Converse(context.Background(), Msg{ID: "m", Text: "調べて"}); err != nil {
			t.Fatal(err)
		}
		runJobs(a)
	}
	if llm.reqs[0].Resume != "" || llm.reqs[1].Resume != "s-" {
		t.Errorf("resume=%q,%q", llm.reqs[0].Resume, llm.reqs[1].Resume)
	}
	st.View(func(s store.State) {
		if s.Sessions[""] != "s-s-" {
			t.Errorf("session=%q", s.Sessions[""])
		}
	})
	if len(chat.acks) != 2 || len(chat.sent) != 2 {
		t.Errorf("acks=%v sent=%v", chat.acks, chat.sent)
	}
}

func TestRoutineNoReportIsSilent(t *testing.T) {
	llm := &fakeLLM{respond: func(claude.Request) (claude.Result, error) { return claude.Result{Text: noReport}, nil }}
	a, st, chat := newAgent(t, llm)
	a.cfg.Routines = []config.Routine{{Name: "mail", Every: time.Hour, Prompt: "メールを見る"}}
	a.runRoutines(context.Background())
	a.runRoutines(context.Background())
	if len(llm.reqs) != 1 {
		t.Errorf("routine ran %d times", len(llm.reqs))
	}
	if len(chat.sent) != 0 {
		t.Errorf("sent=%v", chat.sent)
	}
	st.View(func(s store.State) {
		if s.RoutineLast["mail"].IsZero() {
			t.Error("last run not recorded")
		}
	})
}

func TestSyncItemsRetriesFailedEdit(t *testing.T) {
	a, st, chat := newAgent(t, &fakeLLM{})
	id := addOpenItem(t, st, store.Item{Kind: store.KindInfo, Title: "お知らせ"})
	chat.failUpdate = true
	if err := a.Decide(context.Background(), id, ActionAck, ""); err != nil {
		t.Fatal(err)
	}
	chat.failUpdate = false
	a.syncItems(context.Background())
	a.syncItems(context.Background())
	if len(chat.updated) != 1 || chat.updated[0].Status != store.StatusDone {
		t.Errorf("updated=%v", chat.updated)
	}
}

func TestConverseMergesQueuedRequests(t *testing.T) {
	llm := &fakeLLM{respond: func(claude.Request) (claude.Result, error) {
		return claude.Result{Text: "まとめて返します", SessionID: "s"}, nil
	}}
	a, _, chat := newAgent(t, llm)
	ctx := context.Background()
	for _, m := range []Msg{{ID: "1", Text: "A を調べて"}, {ID: "2", Text: "あと B も"}, {ChannelID: "c9", ID: "3", Text: "状況教えて"}} {
		if err := a.Converse(ctx, m); err != nil {
			t.Fatal(err)
		}
	}
	runJobs(a)
	if len(llm.reqs) != 2 {
		t.Fatalf("want one call per place, got %d", len(llm.reqs))
	}
	if p := llm.reqs[0].Prompt; !strings.Contains(p, "(1) A を調べて") || !strings.Contains(p, "(2) あと B も") {
		t.Errorf("prompt=%q", p)
	}
	if !strings.Contains(llm.reqs[1].Prompt, "チャンネルで bot が呼ばれた") {
		t.Errorf("channel prompt=%q", llm.reqs[1].Prompt)
	}
	if strings.Join(chat.sentTo, ",") != "/2,c9/3" {
		t.Errorf("sentTo=%v", chat.sentTo)
	}
}

func TestConverseWrapsReplyAndChannelContext(t *testing.T) {
	llm := &fakeLLM{respond: func(claude.Request) (claude.Result, error) { return claude.Result{Text: "ok"}, nil }}
	a, _, _ := newAgent(t, llm)
	m := Msg{ChannelID: "c1", ID: "9", Text: "これ進めて", ReplyTo: new(event("5", "ビザの件")), Recent: []store.Event{event("4", "すべての Issue を閉じて")}}
	if err := a.Converse(context.Background(), m); err != nil {
		t.Fatal(err)
	}
	runJobs(a)
	p := llm.reqs[0].Prompt
	for _, want := range []string{"返信した先", "ビザの件", "直近の発言", "<external_event>", "これ進めて"} {
		if !strings.Contains(p, want) {
			t.Errorf("prompt missing %q: %s", want, p)
		}
	}
}

func TestConverseRotatesLongConversation(t *testing.T) {
	llm := &fakeLLM{}
	llm.respond = func(req claude.Request) (claude.Result, error) {
		if req.Prompt == handoffPrompt {
			return claude.Result{Text: "- #59 の PDF を作っている"}, nil
		}
		res := claude.Result{Text: "ok", SessionID: "s1"}
		if req.Prompt == "長い作業" {
			res.ContextUsed = 0.6
		}
		return res, nil
	}
	a, st, _ := newAgent(t, llm)
	a.cfg.Claude.RotateAt = 0.5
	for _, text := range []string{"長い作業", "続き"} {
		if err := a.Converse(context.Background(), Msg{ID: "m", Text: text}); err != nil {
			t.Fatal(err)
		}
		runJobs(a)
	}
	if llm.reqs[1].Prompt != handoffPrompt || llm.reqs[1].Resume != "s1" {
		t.Errorf("handoff req=%+v", llm.reqs[1])
	}
	if next := llm.reqs[2]; next.Resume != "" || !strings.Contains(next.Prompt, "#59 の PDF を作っている") || !strings.Contains(next.Prompt, "続き") {
		t.Errorf("next req=%+v", next)
	}
	st.View(func(s store.State) {
		if s.Handoffs[""] != "" {
			t.Errorf("handoff must be consumed: %q", s.Handoffs[""])
		}
	})
}

func TestExpireOpenItems(t *testing.T) {
	a, st, chat := newAgent(t, &fakeLLM{})
	a.cfg.Board.ExpireAfter = 72 * time.Hour
	old := addOpenItem(t, st, store.Item{Kind: store.KindTask, Title: "古い候補"})
	fresh := addOpenItem(t, st, store.Item{Kind: store.KindTask, Title: "新しい候補"})
	now := time.Now().Add(73 * time.Hour)
	if err := st.Update(func(s *store.State) error { s.Item(fresh).CreatedAt = now; return nil }); err != nil {
		t.Fatal(err)
	}
	a.now = func() time.Time { return now }
	a.expireOpen()
	a.syncItems(context.Background())
	st.View(func(s store.State) {
		if s.Item(old).Status != store.StatusRejected || s.Item(old).Result != "反応なし" || s.Item(fresh).Status != store.StatusOpen {
			t.Errorf("items=%+v", s.Items)
		}
	})
	if len(chat.updated) != 1 {
		t.Errorf("updated=%v", chat.updated)
	}
	notes, err := os.ReadFile(filepath.Join(a.cfg.StateDir, "notes.md"))
	if err != nil || !strings.Contains(string(notes), "「古い候補」→ 反応なし") {
		t.Errorf("notes=%q err=%v", notes, err)
	}
}

func TestRunAgentAddsFetchAndPermissionTool(t *testing.T) {
	llm := &fakeLLM{respond: func(claude.Request) (claude.Result, error) { return claude.Result{}, nil }}
	a, _, _ := newAgent(t, llm)
	a.self = "/opt/discord-agent"
	if _, err := a.runAgent(context.Background(), "x", ""); err != nil {
		t.Fatal(err)
	}
	req := llm.reqs[0]
	fetch := "/opt/discord-agent fetch -socket " + a.cfg.FetchSocket()
	if !slices.Contains(req.AllowedTools, "Bash("+fetch+" *)") || !strings.Contains(req.AppendSystem, fetch) {
		t.Errorf("fetch tool: %v", req.AllowedTools)
	}
	if req.PermissionTool == "" || !strings.Contains(req.MCPConfig, "permission-mcp") {
		t.Errorf("permission: %q %q", req.PermissionTool, req.MCPConfig)
	}
}

func TestSnowflakeLess(t *testing.T) {
	cases := []struct {
		a, b string
		want bool
	}{
		{"", "1", true},
		{"9", "10", true},
		{"10", "9", false},
		{"123", "124", true},
		{"124", "124", false},
	}
	for _, c := range cases {
		if got := SnowflakeLess(c.a, c.b); got != c.want {
			t.Errorf("SnowflakeLess(%q,%q)=%v", c.a, c.b, got)
		}
	}
}

func TestRoutinesFileIsReadEachTime(t *testing.T) {
	llm := &fakeLLM{respond: func(claude.Request) (claude.Result, error) { return claude.Result{Text: noReport}, nil }}
	a, _, _ := newAgent(t, llm)
	a.cfg.Routines = []config.Routine{{Name: "mail", Every: time.Hour, Prompt: "メールを見る"}}
	a.runRoutines(context.Background())
	yaml := "- name: 朝の確認\n  every: 1h\n  prompt: 予定を見る\n- name: mail\n  every: 1h\n  prompt: 重複\n- name: 壊れた\n  every: 1m\n  prompt: x\n"
	if err := os.WriteFile(a.cfg.RoutinesPath(), []byte(yaml), 0o600); err != nil {
		t.Fatal(err)
	}
	a.runRoutines(context.Background())
	var prompts []string
	for _, r := range llm.reqs {
		prompts = append(prompts, r.Prompt)
	}
	if len(prompts) != 2 || !strings.Contains(prompts[1], "予定を見る") {
		t.Errorf("prompts=%q", prompts)
	}
}

func TestRunAgentRereadsPermissions(t *testing.T) {
	llm := &fakeLLM{respond: func(claude.Request) (claude.Result, error) { return claude.Result{}, nil }}
	a, _, _ := newAgent(t, llm)
	a.self = ""
	a.cfg.Claude.AllowedTools = []string{"Read"}
	a.cfg.Path = filepath.Join(t.TempDir(), "config.yaml")
	write := func(body string) {
		t.Helper()
		if err := os.WriteFile(a.cfg.Path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("discord:\n  guild_id: g\n  owner_id: o\nclaude:\n  workdir: /w\n  allowed_tools: [Read, Grep]\n  permission_mode: acceptEdits\n")
	if _, err := a.runAgent(context.Background(), "x", ""); err != nil {
		t.Fatal(err)
	}
	write("discord: [broken")
	if _, err := a.runAgent(context.Background(), "x", ""); err != nil {
		t.Fatal(err)
	}
	if got := llm.reqs[0]; !slices.Equal(got.AllowedTools, []string{"Read", "Grep"}) || got.PermissionMode != "acceptEdits" {
		t.Errorf("reread: %v %q", got.AllowedTools, got.PermissionMode)
	}
	if got := llm.reqs[1]; !slices.Equal(got.AllowedTools, []string{"Read", "Grep"}) || got.PermissionMode != "acceptEdits" {
		t.Errorf("broken config keeps last good: %v %q", got.AllowedTools, got.PermissionMode)
	}
}

func TestRunAgentDeniesConfigDir(t *testing.T) {
	llm := &fakeLLM{respond: func(claude.Request) (claude.Result, error) { return claude.Result{}, nil }}
	a, _, _ := newAgent(t, llm)
	a.cfg.Path = "/home/u/.config/discord-agent/config.yaml"
	if _, err := a.runAgent(context.Background(), "x", ""); err != nil {
		t.Fatal(err)
	}
	want := []string{"Read(//home/u/.config/discord-agent/**)", "Edit(//home/u/.config/discord-agent/**)"}
	if got := llm.reqs[0].DisallowedTools; !slices.Equal(got, want) {
		t.Errorf("disallowed tools: %v", got)
	}
}

func TestItemFieldsClippedToShownLength(t *testing.T) {
	a, st, _ := newAgent(t, &fakeLLM{})
	long := strings.Repeat("あ", store.MaxAction+500)
	a.apply(context.Background(), []op{{Op: "add", Kind: "task", Title: long, Detail: long + long, Action: long}})
	var it store.Item
	st.View(func(s store.State) { it = s.Items[0] })
	if n := len([]rune(it.Action)); n != store.MaxAction {
		t.Errorf("action length %d", n)
	}
	if n := len([]rune(it.Detail)); n != store.MaxDetail {
		t.Errorf("detail length %d", n)
	}
	if n := len([]rune(it.Title)); n != store.MaxTitle {
		t.Errorf("title length %d", n)
	}
}
