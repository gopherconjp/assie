package assistant

//go:generate go tool mimic gen -o chat_mock_test.go -pkg assistant -skip-ensure . Chat
//go:generate go tool mimic gen -o runner_mock_test.go -pkg assistant github.com/gopherconjp/assie/internal/adapter/claude Runner

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/gopherconjp/assie/internal/adapter/claude"
	"github.com/gopherconjp/assie/internal/adapter/claude/prompt"
	"github.com/gopherconjp/assie/internal/app/assistant/talk"
	"github.com/gopherconjp/assie/internal/app/config"
	"github.com/gopherconjp/assie/internal/app/store"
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
		DeleteMessageFunc:   func(context.Context, talk.Place, string) error { return nil },
		PostQuestionFunc:    func(context.Context, store.Question) (string, error) { return "question", nil },
		UpdateQuestionFunc:  func(context.Context, store.Question) error { return nil },
		PostMenuFunc:        func(context.Context, string) error { return nil },
		PostPickerFunc:      func(context.Context, Picker) error { return nil },
		UpdatePickerFunc:    func(context.Context, string, Picker) error { return nil },
		PostProposalFunc:    func(context.Context, Proposal) error { return nil },
		UpdateProposalFunc:  func(context.Context, string, Proposal) error { return nil },
		LookUpPersonFunc:    func(_ context.Context, id string) (Person, error) { return Person{ID: id, Name: "name" + id}, nil },
		FindPeopleFunc:      func(context.Context, string) ([]Person, error) { return nil, nil },
		SendFunc:            func(context.Context, talk.Place, string, string) error { return nil },
		AckFunc:             func(context.Context, talk.Place, string) error { return nil },
		ShowTypingFunc:      func(context.Context, talk.Place) error { return nil },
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

func newAgent(t *testing.T, llm claude.Runner) (*Assistant, *store.Store, *ChatMock) {
	t.Helper()
	dir := t.TempDir()
	cfg := &config.Config{StateDir: dir, Discord: config.Discord{OwnerID: "owner", MemberIDs: []string{"21", "22"}, Guests: config.Guests{PerPerson: 10, Total: 30}}, Claude: config.Claude{ReaderModel: "haiku", ReflectorModel: "sonnet", AgentModel: "opus", Workdir: dir, Timeout: time.Minute, AskPermission: new(true), RotateAt: 0.5}, Reflect: config.Reflect{Quiet: 15 * time.Second, MaxWait: 5 * time.Minute}, Board: config.Board{ExpireAfter: 72 * time.Hour}}
	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	chat := newChat()
	a := New(cfg, st, llm, chat, "/bin/assie", slog.New(slog.DiscardHandler))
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

func runJobs(a *Assistant) {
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

func stoppedByPosts(t *testing.T, llm claude.Runner) (context.Context, *Assistant, *store.Store, *ChatMock) {
	t.Helper()
	a, st, chat := newAgent(t, llm)
	ctx, stop := context.WithCancel(t.Context())
	post := func(ctx context.Context) error { stop(); return ctx.Err() }
	chat.PostItemFunc = func(ctx context.Context, it store.Item) (string, error) { return "msg-" + it.Title, post(ctx) }
	chat.UpdateItemFunc = func(ctx context.Context, _ store.Item) error { return post(ctx) }
	chat.PostQuestionFunc = func(ctx context.Context, _ store.Question) (string, error) { return "question", post(ctx) }
	chat.SendFunc = func(ctx context.Context, _ talk.Place, _, _ string) error { return post(ctx) }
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

func blockSaves(t *testing.T, a *Assistant) (unblock func()) {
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

func savedState(t *testing.T, a *Assistant) store.State {
	t.Helper()
	st, err := store.Open(a.cfg.StateDir)
	if err != nil {
		t.Fatal(err)
	}
	var saved store.State
	st.View(func(s store.State) { saved = s })
	return saved
}

func TestAssistant_Enqueue(t *testing.T) {
	t.Parallel()
	t.Run("skips seen", func(t *testing.T) {
		t.Parallel()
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
	})

	t.Run("continues past seen events", func(t *testing.T) {
		t.Parallel()
		a, st, _ := newAgent(t, &RunnerMock{})
		enqueue(t, a, event("1", "x"))
		enqueue(t, a, event("1", "x"), event("2", " "), event("3", "y"))
		if got := pluck(inbox(st), func(e store.Event) string { return e.ID }); !slices.Equal(got, []string{"1", "3"}) {
			t.Errorf("inbox=%v", got)
		}
	})

	t.Run("saves the wall clock", func(t *testing.T) {
		t.Parallel()
		a, st, _ := newAgent(t, &RunnerMock{})
		enqueue(t, a, store.Event{ID: "1", ChannelID: "c", Content: "x"})
		st.View(func(s store.State) { wallClock(t, s.Inbox[0].EnqueuedAt) })
	})
}

func TestAssistant_Recover(t *testing.T) {
	t.Parallel()
	t.Run("recover running marks failed before start", func(t *testing.T) {
		t.Parallel()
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
	})

	t.Run("recover hands over nothing when it cannot save", func(t *testing.T) {
		t.Parallel()
		a, st, _ := newAgent(t, &RunnerMock{})
		stopMidway(t, st)
		blockSaves(t, a)
		if err := a.Recover(t.Context()); err == nil {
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
	})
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

func TestNew(t *testing.T) {
	t.Parallel()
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

func TestAssistant_runAgent(t *testing.T) {
	t.Parallel()
	t.Run("request", func(t *testing.T) {
		t.Parallel()
		var deadline time.Time
		llm := &RunnerMock{RunFunc: func(ctx context.Context, _ claude.Request) (claude.Result, error) {
			deadline, _ = ctx.Deadline()
			return claude.Result{}, nil
		}}
		a, _, _ := newAgent(t, llm)
		a.self = "/opt/assie"
		a.cfg.Claude.AskPermission = new(false)
		a.permissions.mode = "plan"
		if _, err := a.runAgent(t.Context(), "依頼", "s1"); err != nil {
			t.Fatal(err)
		}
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
		a.self, a.cfg.Claude.AskPermission = "", new(true)
		if _, err := a.runAgent(t.Context(), "依頼", ""); err != nil {
			t.Fatal(err)
		}
		if req := reqs(llm)[1]; req.PermissionTool != "" || req.AllowedTools != nil {
			t.Errorf("cannot ask without the binary: %+v", req)
		}
	})

	t.Run("adds fetch and permission tool", func(t *testing.T) {
		t.Parallel()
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
	})

	t.Run("rereads permissions", func(t *testing.T) {
		t.Parallel()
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
	})

	t.Run("denies config dir", func(t *testing.T) {
		t.Parallel()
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
	})

	t.Run("system prompt does not change with routines", func(t *testing.T) {
		t.Parallel()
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
	})
}

func wallClock(t *testing.T, at time.Time) {
	t.Helper()
	if at.IsZero() || at != at.Round(0) {
		t.Errorf("at=%v", at)
	}
}

func TestAssistant_submit(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		a, _, _ := newAgent(t, &RunnerMock{})
		job := func(context.Context) {}
		for range cap(a.jobs) {
			if !a.submit(t.Context(), a.jobs, job) {
				t.Fatal("refused while there was room")
			}
		}
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		if a.submit(ctx, a.jobs, job) {
			t.Error("accepted into a full queue")
		}
		if h := a.health(); h.Waiting != cap(a.jobs) {
			t.Errorf("waiting=%d", h.Waiting)
		}
	})
}

func TestAssistant_SetCursor(t *testing.T) {
	t.Parallel()
	a, _, _ := newAgent(t, &RunnerMock{})
	if a.LastSeen() != "" || a.Cursor("c") != "" {
		t.Error("want empty cursors")
	}
	for _, m := range []struct{ ch, id string }{{"a", "100"}, {"a", "99"}, {"b", "200"}, {"c", "150"}} {
		if err := a.SetCursor(m.ch, m.id); err != nil {
			t.Fatal(err)
		}
	}
	if a.Cursor("a") != "100" || a.Cursor("b") != "200" || a.LastSeen() != "200" {
		t.Errorf("a=%s b=%s last=%s", a.Cursor("a"), a.Cursor("b"), a.LastSeen())
	}
}

func TestAssistant_TakeDM(t *testing.T) {
	t.Parallel()
	t.Run("each DM is taken once", func(t *testing.T) {
		t.Parallel()
		a, _, _ := newAgent(t, &RunnerMock{})
		for _, latest := range []string{"100", "300"} {
			if err := a.StartDMs("dm", latest); err != nil {
				t.Fatal(err)
			}
		}
		for _, c := range []struct {
			id   string
			want bool
		}{{"99", false}, {"100", false}, {"200", true}, {"200", false}, {"1000", true}} {
			if got := a.TakeDM(c.id); got != c.want {
				t.Errorf("TakeDM(%s)=%v", c.id, got)
			}
		}
		if got := savedState(t, a).DMCursor; got != "1000" {
			t.Errorf("cursor=%s", got)
		}
		if a.LastSeen() != "" {
			t.Error("the DM cursor must not move the start of channels")
		}
	})

	t.Run("another DM starts from its latest", func(t *testing.T) {
		t.Parallel()
		a, _, _ := newAgent(t, &RunnerMock{})
		for _, start := range [][2]string{{"old", "100"}, {"new", "200"}} {
			if err := a.StartDMs(start[0], start[1]); err != nil {
				t.Fatal(err)
			}
		}
		if a.TakeDM("150") {
			t.Error("a DM sent before the owner changed must not run")
		}
	})
}

func TestAssistant_Take(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	open := func() *Assistant {
		t.Helper()
		st, err := store.Open(dir)
		if err != nil {
			t.Fatal(err)
		}
		return New(&config.Config{StateDir: dir}, st, nil, nil, "", slog.New(slog.DiscardHandler))
	}
	a := open()
	for i := range keepTaken + 1 {
		if id := strconv.Itoa(i); !a.Take(id) || a.Take(id) {
			t.Fatalf("%s must be taken once", id)
		}
	}
	next := open()
	if next.Take(strconv.Itoa(keepTaken)) || next.Take("1") || !next.Take("0") {
		t.Error("the next version must know the latest ones")
	}
}

func TestAssistant_purpose(t *testing.T) {
	t.Parallel()
	a, _, _ := newAgent(t, &RunnerMock{})
	for _, c := range []struct{ given, want string }{{"", prompt.DefaultPurpose}, {" \n", prompt.DefaultPurpose}, {"目的", "目的"}} {
		a.cfg.Purpose = c.given
		if got := a.purpose(); got != c.want {
			t.Errorf("%q: purpose=%q", c.given, got)
		}
	}
}

func TestAssistant_principles(t *testing.T) {
	t.Parallel()
	a, _, _ := newAgent(t, &RunnerMock{})
	if got := a.principles(); got != prompt.DefaultPrinciples {
		t.Errorf("no file: principles=%q", got)
	}
	for _, c := range []struct{ given, want string }{{" \n", prompt.DefaultPrinciples}, {"原則", "原則"}} {
		writeFile(t, a.principlesPath, c.given)
		if got := a.principles(); got != c.want {
			t.Errorf("%q: principles=%q", c.given, got)
		}
	}
}

func TestAssistant_runTurn(t *testing.T) {
	t.Parallel()
	llm := replies(claude.Result{Text: prompt.NoReport}, nil)
	a, _, _ := newAgent(t, llm)
	var dirs []string
	var failure error
	a.keepCheckouts = func(_ context.Context, dir string) ([]string, error) {
		dirs = append(dirs, dir)
		if failure != nil {
			return nil, failure
		}
		return []string{"wrap"}, nil
	}
	a.runRoutine(t.Context(), config.Routine{Name: "monitor", Prompt: "p"})
	if _, err := a.runAgent(t.Context(), "承認した項目", ""); err != nil {
		t.Fatal(err)
	}
	for _, p := range []kind{inDM, inChannel} {
		running := a.turns.begin(p, "")
		if _, err := a.runTurn(t.Context(), running, nil, "依頼", ""); err != nil {
			t.Fatal(err)
		}
		a.turns.end(running)
	}
	failure = errors.New("使えない")
	a.runRoutine(t.Context(), config.Routine{Name: "monitor", Prompt: "p"})
	got := reqs(llm)
	wraps := pluck(got, func(r claude.Request) string { return strings.Join(r.Wrap, " ") })
	if !slices.Equal(wraps, []string{"wrap", "", "", "", ""}) {
		t.Fatalf("wraps=%q", wraps)
	}
	if !slices.Equal(dirs, []string{a.cfg.Claude.Workdir, a.cfg.Claude.Workdir}) {
		t.Errorf("dirs=%q", dirs)
	}
	if !strings.Contains(got[0].Prompt, "Operation not permitted") || strings.Contains(got[2].Prompt, "Operation not permitted") {
		t.Errorf("routine=%q talk=%q", got[0].Prompt, got[2].Prompt)
	}
}
