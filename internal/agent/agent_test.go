package agent

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gopherconjp/discord-agent/internal/claude"
	"github.com/gopherconjp/discord-agent/internal/config"
	"github.com/gopherconjp/discord-agent/internal/store"
)

type fakeLLM struct {
	mu   sync.Mutex
	reqs []claude.Request
	// respond は呼び出しごとの返事を作る。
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
	mu      sync.Mutex
	posted  []store.Item
	updated []store.Item
	sent    []string
	acks    []string
	// failUpdate が真なら UpdateItem は失敗する。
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

func (c *fakeChat) Send(_ context.Context, _, text string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.sent = append(c.sent, text)
	return nil
}

func (c *fakeChat) Ack(_ context.Context, id string) error {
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
		Claude:   config.Claude{ReaderModel: "haiku", ReflectorModel: "sonnet", AgentModel: "opus", Workdir: dir, Timeout: time.Minute},
		Reflect:  config.Reflect{Quiet: 15 * time.Second, MaxWait: 5 * time.Minute},
	}
	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	chat := &fakeChat{}
	return New(cfg, st, llm, chat, slog.New(slog.NewTextHandler(io.Discard, nil))), st, chat
}

// runJobs は作業列に積まれた作業を、空になるまで動かす。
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
	// 本文が空の発言はカーソルだけ進める。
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
	if err := a.Converse(context.Background(), "m", "!skip"); err != nil {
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
		p.MessageID = "m1"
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
		if err := a.Converse(context.Background(), "m", "調べて"); err != nil {
			t.Fatal(err)
		}
		runJobs(a)
	}
	if llm.reqs[0].Resume != "" || llm.reqs[1].Resume != "s-" {
		t.Errorf("resume=%q,%q", llm.reqs[0].Resume, llm.reqs[1].Resume)
	}
	st.View(func(s store.State) {
		if s.AgentSession != "s-s-" {
			t.Errorf("session=%q", s.AgentSession)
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
