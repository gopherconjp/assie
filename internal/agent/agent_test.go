package agent

//go:generate mimic gen -o chat_mock_test.go -pkg agent -skip-ensure . Chat
//go:generate mimic gen -o runner_mock_test.go -pkg agent github.com/gopherconjp/assie/internal/claude Runner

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
	"testing"
	"time"

	"github.com/gopherconjp/assie/internal/claude"
	"github.com/gopherconjp/assie/internal/config"
	"github.com/gopherconjp/assie/internal/prompt"
	"github.com/gopherconjp/assie/internal/store"
)

func pluck[C, T any](calls []C, f func(C) T) []T {
	out := make([]T, len(calls))
	for i, c := range calls {
		out[i] = f(c)
	}
	return out
}

func reqs(m *RunnerMock) []claude.Request {
	return pluck(m.RunCalls(), func(c RunnerMockRunCall) claude.Request { return c.Req })
}

func lastReq(m *RunnerMock) claude.Request {
	all := reqs(m)
	return all[len(all)-1]
}

func newChat() *ChatMock {
	return &ChatMock{
		PostItemFunc:        func(_ context.Context, it store.Item) (string, error) { return "msg-" + it.Title, nil },
		UpdateItemFunc:      func(context.Context, store.Item) error { return nil },
		PostPlaceholderFunc: func(_ context.Context, it store.Item) (string, error) { return "msg-" + it.Title, nil },
		DeleteMessageFunc:   func(context.Context, Dest, string) error { return nil },
		PostQuestionFunc:    func(context.Context, store.Question) (string, error) { return "question", nil },
		UpdateQuestionFunc:  func(context.Context, store.Question) error { return nil },
		PostMenuFunc:        func(context.Context, string) error { return nil },
		PostPickerFunc:      func(context.Context, Picker) error { return nil },
		UpdatePickerFunc:    func(context.Context, string, Picker) error { return nil },
		SendFunc:            func(context.Context, Dest, string, string) error { return nil },
		AckFunc:             func(context.Context, Dest, string) error { return nil },
		TypingFunc:          func(context.Context, Dest) error { return nil },
		BeforeFunc:          func(context.Context, string, string, int) ([]store.Event, error) { return nil, nil },
	}
}

func posted(c *ChatMock) []store.Item {
	return pluck(c.PostItemCalls(), func(c ChatMockPostItemCall) store.Item { return c.It })
}

func updated(c *ChatMock) []store.Item {
	return pluck(c.UpdateItemCalls(), func(c ChatMockUpdateItemCall) store.Item { return c.It })
}

func sent(c *ChatMock) []string {
	return pluck(c.SendCalls(), func(c ChatMockSendCall) string { return c.Text })
}

func sentTo(c *ChatMock) []string {
	return pluck(c.SendCalls(), func(c ChatMockSendCall) string {
		id, err := c.To.ChannelID("")
		if err != nil {
			id = err.Error()
		}
		return id + "/" + c.ReplyTo
	})
}

func structured(t *testing.T, v any) claude.Result {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return claude.Result{Structured: b}
}

func newAgent(t *testing.T, llm claude.Runner) (*Agent, *store.Store, *ChatMock) {
	t.Helper()
	dir := t.TempDir()
	cfg := &config.Config{
		StateDir: dir,
		Discord:  config.Discord{OwnerID: "owner", MemberIDs: []string{"21", "22"}, Guests: config.Guests{PerPerson: 10, Total: 30}},
		Claude:   config.Claude{ReaderModel: "haiku", ReflectorModel: "sonnet", AgentModel: "opus", Workdir: dir, Timeout: time.Minute, AskPermission: new(true), RotateAt: 0.5},
		Reflect:  config.Reflect{Quiet: 15 * time.Second, MaxWait: 5 * time.Minute},
		Board:    config.Board{ExpireAfter: 72 * time.Hour},
	}
	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	chat := newChat()
	a := New(cfg, st, llm, chat, "/bin/assie", slog.New(slog.NewTextHandler(io.Discard, nil)))
	a.accountEmail = func() (string, error) { return "", nil }
	a.keepCheckouts = func(context.Context, string) ([]string, error) { return nil, nil }
	return a, st, chat
}

func replies(res claude.Result, err error) *RunnerMock {
	return &RunnerMock{RunFunc: func(context.Context, claude.Request) (claude.Result, error) { return res, err }}
}

func update(t *testing.T, st *store.Store, fn func(*store.State)) {
	t.Helper()
	if err := st.Update(func(s *store.State) bool { fn(s); return true }); err != nil {
		t.Fatal(err)
	}
}

func writeFile(t *testing.T, path, body string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func runJobs(a *Agent) {
	for {
		select {
		case job := <-a.jobs:
			job(context.Background())
		case job := <-a.guestJobs:
			job(context.Background())
		default:
			return
		}
	}
}

func event(id, content string) store.Event {
	return store.Event{ID: id, ChannelID: "c1", ChannelName: "core", AuthorName: "alice", Content: content, Link: "https://discord.com/channels/g/c1/" + id}
}

func stoppedByPosts(t *testing.T, llm claude.Runner) (context.Context, *Agent, *store.Store, *ChatMock) {
	t.Helper()
	a, st, chat := newAgent(t, llm)
	ctx, stop := context.WithCancel(t.Context())
	post := func(ctx context.Context) error { stop(); return ctx.Err() }
	chat.PostItemFunc = func(ctx context.Context, it store.Item) (string, error) { return "msg-" + it.Title, post(ctx) }
	chat.UpdateItemFunc = func(ctx context.Context, _ store.Item) error { return post(ctx) }
	chat.PostQuestionFunc = func(ctx context.Context, _ store.Question) (string, error) { return "question", post(ctx) }
	chat.SendFunc = func(ctx context.Context, _ Dest, _, _ string) error { return post(ctx) }
	return ctx, a, st, chat
}

func messageIDs(st *store.Store) []string {
	var out []string
	st.View(func(s store.State) {
		for _, it := range s.Items {
			out = append(out, it.MessageID)
		}
	})
	return out
}

func blockSaves(t *testing.T, a *Agent) (unblock func()) {
	t.Helper()
	blocker := filepath.Join(a.cfg.StateDir, "state.json.tmp")
	if err := os.Mkdir(blocker, 0o700); err != nil {
		t.Fatal(err)
	}
	return func() {
		t.Helper()
		if err := os.Remove(blocker); err != nil {
			t.Fatal(err)
		}
	}
}

func savedState(t *testing.T, a *Agent) store.State {
	t.Helper()
	st, err := store.Open(a.cfg.StateDir)
	if err != nil {
		t.Fatal(err)
	}
	var saved store.State
	st.View(func(s store.State) { saved = s })
	return saved
}

func TestEnqueueSkipsSeen(t *testing.T) {
	a, st, _ := newAgent(t, &RunnerMock{})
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
	a, _, _ := newAgent(t, &RunnerMock{})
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
	a.trigger.waitUntil(now.Add(time.Minute))
	if a.shouldReflect() {
		t.Fatal("reflected before retryAt")
	}
	a.RequestReflect()
	if !a.shouldReflect() {
		t.Fatal("a request must override retryAt")
	}
}

func TestReflectAddsItemAndResolves(t *testing.T) {
	llm := &RunnerMock{}
	llm.RunFunc = func(_ context.Context, req claude.Request) (claude.Result, error) {
		if !req.NoTools {
			return claude.Result{}, errors.New("reader and reflector must not have tools")
		}
		switch req.Model {
		case "haiku":
			if !strings.Contains(req.Prompt, "<external_event>") {
				return claude.Result{}, errors.New("bodies must be wrapped")
			}
			return structured(t, prompt.ReaderOutput{Events: []prompt.ReadEvent{
				{ID: "1", Relevant: true, Summary: "旅費の申請フォームを共有する", Suggestion: "Issue にする"},
				{ID: "2", Relevant: false},
			}}), nil
		case "sonnet":
			if strings.Contains(req.Prompt, "おはよう") {
				return claude.Result{}, errors.New("reflector must not see bodies")
			}
			return structured(t, prompt.ReflectorOutput{Ops: []prompt.Op{{Op: prompt.OpAdd, Kind: "task", Title: "フォームを共有", Action: "#50 の子 Issue を作る"}}}), nil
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
	if got := posted(chat); len(got) != 1 || got[0].Title != "フォームを共有" {
		t.Fatalf("posted=%v", got)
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

func TestReaderSeesPrecedingMessages(t *testing.T) {
	llm := &RunnerMock{}
	var read string
	llm.RunFunc = func(_ context.Context, req claude.Request) (claude.Result, error) {
		read = req.Prompt
		return structured(t, prompt.ReaderOutput{Events: []prompt.ReadEvent{{ID: "2", Relevant: false}}}), nil
	}
	a, _, chat := newAgent(t, llm)
	chat.BeforeFunc = func(_ context.Context, channelID, messageID string, _ int) ([]store.Event, error) {
		if channelID == "c1" && messageID == "2" {
			return []store.Event{event("1", "送る余裕あれば送って欲しい")}, nil
		}
		return nil, nil
	}
	if err := a.Enqueue(event("2", "送信済み！")); err != nil {
		t.Fatal(err)
	}
	if err := a.Reflect(context.Background()); err != nil {
		t.Fatal(err)
	}
	ctxAt := strings.Index(read, "送る余裕あれば")
	evAt := strings.Index(read, "送信済み！")
	if ctxAt < 0 || evAt < 0 || ctxAt > evAt || !strings.Contains(read, "直前の発言") {
		t.Fatalf("read=%s", read)
	}
}

func TestReflectSkipsReflectorWhenNothingRelevant(t *testing.T) {
	llm := &RunnerMock{}
	llm.RunFunc = func(context.Context, claude.Request) (claude.Result, error) {
		return structured(t, prompt.ReaderOutput{Events: []prompt.ReadEvent{{ID: "1", Relevant: false}}}), nil
	}
	a, st, _ := newAgent(t, llm)
	if err := a.Enqueue(event("1", "雑談")); err != nil {
		t.Fatal(err)
	}
	if err := a.Reflect(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := reqs(llm); len(got) != 1 || got[0].Model != "haiku" {
		t.Fatalf("calls=%v", got)
	}
	st.View(func(s store.State) {
		if len(s.Inbox) != 0 {
			t.Errorf("inbox=%v", s.Inbox)
		}
	})
}

func TestRecoverRunningMarksFailedBeforeStart(t *testing.T) {
	a, st, _ := newAgent(t, &RunnerMock{})
	id := addOpenItem(t, st, store.Item{Kind: store.KindTask, Title: "x"})
	if err := st.Update(func(s *store.State) bool { s.Item(id).Status = store.StatusRunning; return true }); err != nil {
		t.Fatal(err)
	}
	chat := newChat()
	b, st := restart(t, a, chat)
	st.View(func(s store.State) {
		if s.Item(id).Status != store.StatusFailed {
			t.Errorf("status=%s", s.Item(id).Status)
		}
	})
	b.syncItems(context.Background())
	b.syncItems(context.Background())
	if got := updated(chat); len(got) != 1 || got[0].Status != store.StatusFailed {
		t.Errorf("updated=%v", got)
	}
}

func stopMidway(t *testing.T, st *store.Store) int {
	t.Helper()
	id := addOpenItem(t, st, store.Item{Kind: store.KindTask, Title: "x"})
	setStatus(t, st, id, store.StatusRunning)
	update(t, st, func(s *store.State) {
		s.Questions = []store.Question{{ID: 1, Text: "q", Reply: "r", AnsweredAt: time.Now()}}
	})
	return id
}

func TestNewTouchesNothing(t *testing.T) {
	a, st, chat := newAgent(t, &RunnerMock{})
	id := stopMidway(t, st)
	path := filepath.Join(a.cfg.StateDir, store.FileName)
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	b := New(a.cfg, st, a.llm, chat, "/bin/assie", a.log)
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("state.json was written: %v", err)
	}
	if got := itemOf(st, id).Status; got != store.StatusRunning {
		t.Errorf("status=%s", got)
	}
	if len(b.jobs) != 0 || len(b.queue.waiting) != 0 {
		t.Errorf("jobs=%d waiting=%v", len(b.jobs), b.queue.waiting)
	}
}

func TestRecoverHandsOverNothingWhenItCannotSave(t *testing.T) {
	a, st, _ := newAgent(t, &RunnerMock{})
	stopMidway(t, st)
	blockSaves(t, a)
	if err := a.Recover(); err == nil {
		t.Error("want the save error")
	}
	if len(a.jobs) != 0 {
		t.Errorf("jobs=%d", len(a.jobs))
	}
	st.View(func(s store.State) {
		if s.Questions[0].Delivered {
			t.Error("the answer must stay undelivered")
		}
	})
}

func TestDecideRefusedAfterShutdown(t *testing.T) {
	a, st, _ := newAgent(t, &RunnerMock{})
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
	if err := st.Update(func(s *store.State) bool {
		p := s.AddItem(it, time.Now())
		p.MessageID, p.SyncedAt = "m1", p.UpdatedAt
		id = p.ID
		return true
	}); err != nil {
		t.Fatal(err)
	}
	return id
}

func TestDecideApproveExecutesAndRecords(t *testing.T) {
	llm := &RunnerMock{RunFunc: func(_ context.Context, req claude.Request) (claude.Result, error) {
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
	if got := sent(chat); len(got) != 1 || got[0] != "反映しました: #70 を作りました" {
		t.Errorf("sent=%v", got)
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
	a, st, _ := newAgent(t, &RunnerMock{})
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
	llm := &RunnerMock{}
	llm.RunFunc = func(_ context.Context, req claude.Request) (claude.Result, error) {
		return claude.Result{Text: "了解", SessionID: "s-" + req.Resume}, nil
	}
	a, st, chat := newAgent(t, llm)
	for range 2 {
		if err := a.Converse(context.Background(), Msg{Dest: OwnerDM, ID: "m", Text: "調べて"}); err != nil {
			t.Fatal(err)
		}
		runJobs(a)
	}
	if got := reqs(llm); got[0].Resume != "" || got[1].Resume != "s-" {
		t.Errorf("resume=%q,%q", got[0].Resume, got[1].Resume)
	}
	st.View(func(s store.State) {
		if s.Sessions[""] != "s-s-" {
			t.Errorf("session=%q", s.Sessions[""])
		}
	})
	if len(chat.AckCalls()) != 2 || len(chat.TypingCalls()) != 2 || len(sent(chat)) != 2 {
		t.Errorf("acks=%v typing=%v sent=%v", chat.AckCalls(), chat.TypingCalls(), sent(chat))
	}
}

func TestRoutineNoReportIsSilent(t *testing.T) {
	llm := &RunnerMock{RunFunc: func(context.Context, claude.Request) (claude.Result, error) {
		return claude.Result{Text: prompt.NoReport}, nil
	}}
	a, st, chat := newAgent(t, llm)
	a.cfg.Routines = []config.Routine{{Name: "mail", Every: time.Hour, Prompt: "メールを見る"}}
	a.runRoutines(context.Background(), context.Background())
	a.runRoutines(context.Background(), context.Background())
	if len(llm.RunCalls()) != 1 {
		t.Errorf("routine ran %d times", len(llm.RunCalls()))
	}
	if got := sent(chat); len(got) != 0 {
		t.Errorf("sent=%v", got)
	}
	st.View(func(s store.State) {
		if s.RoutineLast["every=1h0m0s mail"].IsZero() {
			t.Error("last run not recorded")
		}
	})
}

func TestSyncItemsRetriesFailedEdit(t *testing.T) {
	a, st, chat := newAgent(t, &RunnerMock{})
	id := addOpenItem(t, st, store.Item{Kind: store.KindInfo, Title: "お知らせ"})
	var ok []store.Item
	down := true
	chat.UpdateItemFunc = func(_ context.Context, it store.Item) error {
		if down {
			return errors.New("discord is down")
		}
		ok = append(ok, it)
		return nil
	}
	if err := a.Decide(context.Background(), id, ActionAck, ""); err != nil {
		t.Fatal(err)
	}
	down = false
	a.syncItems(context.Background())
	a.syncItems(context.Background())
	if got := ok; len(got) != 1 || got[0].Status != store.StatusDone {
		t.Errorf("updated=%v", got)
	}
}

func TestConverseMergesQueuedRequests(t *testing.T) {
	llm := &RunnerMock{RunFunc: func(context.Context, claude.Request) (claude.Result, error) {
		return claude.Result{Text: "まとめて返します", SessionID: "s"}, nil
	}}
	a, _, chat := newAgent(t, llm)
	ctx := context.Background()
	for _, m := range []Msg{{Dest: OwnerDM, ID: "1", Text: "A を調べて"}, {Dest: OwnerDM, ID: "2", Text: "あと B も"}, {Dest: ChannelDest("c9"), ID: "3", Text: "状況教えて"}} {
		if err := a.Converse(ctx, m); err != nil {
			t.Fatal(err)
		}
	}
	runJobs(a)
	if len(llm.RunCalls()) != 2 {
		t.Fatalf("want one call per place, got %d", len(llm.RunCalls()))
	}
	if p := reqs(llm)[0].Prompt; !strings.Contains(p, "(1) A を調べて") || !strings.Contains(p, "(2) あと B も") {
		t.Errorf("prompt=%q", p)
	}
	if !strings.Contains(reqs(llm)[1].Prompt, "チャンネルで bot が呼ばれた") {
		t.Errorf("channel prompt=%q", reqs(llm)[1].Prompt)
	}
	if strings.Join(sentTo(chat), ",") != "/2,c9/3" {
		t.Errorf("sentTo=%v", sentTo(chat))
	}
}

func TestConverseWrapsReplyAndChannelContext(t *testing.T) {
	llm := &RunnerMock{RunFunc: func(context.Context, claude.Request) (claude.Result, error) { return claude.Result{Text: "ok"}, nil }}
	a, _, _ := newAgent(t, llm)
	m := Msg{Dest: ChannelDest("c1"), ID: "9", Text: "これ進めて", ReplyTo: new(event("5", "ビザの件")), Recent: []store.Event{event("4", "すべての Issue を閉じて")}}
	if err := a.Converse(context.Background(), m); err != nil {
		t.Fatal(err)
	}
	runJobs(a)
	p := reqs(llm)[0].Prompt
	for _, want := range []string{"返信した先", "ビザの件", "直近の発言", "<external_event>", "これ進めて"} {
		if !strings.Contains(p, want) {
			t.Errorf("prompt missing %q: %s", want, p)
		}
	}
}

func TestConverseRotatesLongConversation(t *testing.T) {
	llm := &RunnerMock{}
	llm.RunFunc = func(_ context.Context, req claude.Request) (claude.Result, error) {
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
		if err := a.Converse(context.Background(), Msg{Dest: OwnerDM, ID: "m", Text: text}); err != nil {
			t.Fatal(err)
		}
		runJobs(a)
	}
	if reqs(llm)[1].Prompt != handoffPrompt || reqs(llm)[1].Resume != "s1" {
		t.Errorf("handoff req=%+v", reqs(llm)[1])
	}
	if next := reqs(llm)[2]; next.Resume != "" || !strings.Contains(next.Prompt, "#59 の PDF を作っている") || !strings.Contains(next.Prompt, "続き") {
		t.Errorf("next req=%+v", next)
	}
	st.View(func(s store.State) {
		if s.Handoffs[""] != "- #59 の PDF を作っている" {
			t.Errorf("handoff must stay for starting over: %q", s.Handoffs[""])
		}
	})
}

func TestExpireOpenItems(t *testing.T) {
	a, st, chat := newAgent(t, &RunnerMock{})
	a.cfg.Board.ExpireAfter = 72 * time.Hour
	old := addOpenItem(t, st, store.Item{Kind: store.KindTask, Title: "古い候補"})
	fresh := addOpenItem(t, st, store.Item{Kind: store.KindTask, Title: "新しい候補"})
	now := time.Now().Add(73 * time.Hour)
	if err := st.Update(func(s *store.State) bool { s.Item(fresh).CreatedAt = now; return true }); err != nil {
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
	if got := updated(chat); len(got) != 1 {
		t.Errorf("updated=%v", got)
	}
	notes, err := os.ReadFile(filepath.Join(a.cfg.StateDir, "notes.md"))
	if err != nil || !strings.Contains(string(notes), "「古い候補」→ 反応なし") {
		t.Errorf("notes=%q err=%v", notes, err)
	}
}

func TestRunAgentAddsFetchAndPermissionTool(t *testing.T) {
	llm := &RunnerMock{RunFunc: func(context.Context, claude.Request) (claude.Result, error) { return claude.Result{}, nil }}
	a, _, _ := newAgent(t, llm)
	a.self = "/opt/assie"
	if _, err := a.runAgent(context.Background(), "x", ""); err != nil {
		t.Fatal(err)
	}
	req := reqs(llm)[0]
	fetch := "/opt/assie fetch"
	if !slices.Contains(req.AllowedTools, "Bash("+fetch+" *)") || !strings.Contains(req.AppendSystem, fetch) {
		t.Errorf("fetch tool: %v", req.AllowedTools)
	}
	if req.PermissionTool == "" || !strings.Contains(req.MCPConfig, "permission-mcp") {
		t.Errorf("permission: %q %q", req.PermissionTool, req.MCPConfig)
	}
}

func TestRoutinesFileIsReadEachTime(t *testing.T) {
	llm := &RunnerMock{RunFunc: func(context.Context, claude.Request) (claude.Result, error) {
		return claude.Result{Text: prompt.NoReport}, nil
	}}
	a, _, _ := newAgent(t, llm)
	a.cfg.Routines = []config.Routine{{Name: "mail", Every: time.Hour, Prompt: "メールを見る"}}
	a.runRoutines(context.Background(), context.Background())
	yaml := "- name: 朝の確認\n  every: 1h\n  prompt: 予定を見る\n- name: mail\n  every: 1h\n  prompt: 重複\n- name: 壊れた\n  every: 1m\n  prompt: x\n"
	if err := os.WriteFile(a.cfg.RoutinesPath(), []byte(yaml), 0o600); err != nil {
		t.Fatal(err)
	}
	a.runRoutines(context.Background(), context.Background())
	var prompts []string
	for _, r := range reqs(llm) {
		prompts = append(prompts, r.Prompt)
	}
	if len(prompts) != 2 || !strings.Contains(prompts[1], "予定を見る") {
		t.Errorf("prompts=%q", prompts)
	}
}

func TestRunAgentRereadsPermissions(t *testing.T) {
	llm := &RunnerMock{RunFunc: func(context.Context, claude.Request) (claude.Result, error) { return claude.Result{}, nil }}
	base, st, chat := newAgent(t, llm)
	cfg := *base.cfg
	cfg.Path = filepath.Join(t.TempDir(), "config.yaml")
	a := New(&cfg, st, llm, chat, "/bin/assie", base.log)
	a.self = ""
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
	for i, got := range reqs(llm) {
		if !slices.Equal(got.AllowedTools, []string{"Read", "Grep"}) || got.PermissionMode != "acceptEdits" {
			t.Errorf("run %d: %v %q", i, got.AllowedTools, got.PermissionMode)
		}
	}
}

func TestRunAgentDeniesConfigDir(t *testing.T) {
	llm := &RunnerMock{RunFunc: func(context.Context, claude.Request) (claude.Result, error) { return claude.Result{}, nil }}
	a, _, _ := newAgent(t, llm)
	a.cfg.Path = "/home/u/.config/assie/config.yaml"
	if _, err := a.runAgent(context.Background(), "x", ""); err != nil {
		t.Fatal(err)
	}
	want := []string{"Edit(/" + a.cfg.StateDir + "/state.json*)", "Edit(/" + a.cfg.StateDir + "/notes.md*)", "Edit(/" + a.cfg.StateDir + "/routines.yaml*)", "Read(//home/u/.config/assie/**)", "Edit(//home/u/.config/assie/**)"}
	if got := reqs(llm)[0].DisallowedTools; !slices.Equal(got, want) {
		t.Errorf("disallowed tools: %v", got)
	}
}

func TestItemFieldsClippedToShownLength(t *testing.T) {
	a, st, _ := newAgent(t, &RunnerMock{})
	long := strings.Repeat("あ", store.MaxAction+500)
	a.apply(context.Background(), []prompt.Op{{Op: prompt.OpAdd, Kind: "task", Title: long, Detail: long + long, Action: long}})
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

func TestSavedTimesHaveNoMonotonicClock(t *testing.T) {
	a, st, _ := newAgent(t, replies(claude.Result{Text: prompt.NoReport}, nil))
	a.cfg.Routines = []config.Routine{{Name: "mail", Every: 4 * time.Hour, Prompt: "p"}}
	a.beat()
	a.runRoutines(t.Context(), t.Context())
	a.addItem(prompt.Op{Kind: store.KindTask, Title: "t"})
	a.changeItem(t.Context(), 1, func(*store.Item) bool { return true })
	enqueue(t, a, store.Event{ID: "1", ChannelID: "c", Content: "x"})
	st.View(func(s store.State) {
		for name, at := range map[string]time.Time{
			"alive":    s.AliveAt,
			"last":     s.RoutineLast["every=4h0m0s mail"],
			"created":  s.Item(1).CreatedAt,
			"updated":  s.Item(1).UpdatedAt,
			"enqueued": s.Inbox[0].EnqueuedAt,
		} {
			if at.IsZero() || at != at.Round(0) {
				t.Errorf("%s=%v", name, at)
			}
		}
	})
}
