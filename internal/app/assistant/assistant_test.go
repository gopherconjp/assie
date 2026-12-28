package assistant

//go:generate go tool mimic gen -o chat_mock_test.go -pkg assistant -skip-ensure . Chat
//go:generate go tool mimic gen -o runner_mock_test.go -pkg assistant github.com/gopherconjp/assie/internal/app/assistant/ai Runner
//go:generate go tool mimic gen -o machine_mock_test.go -pkg assistant -skip-ensure . Machine

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gopherconjp/assie/internal/app/assistant/ai"
	"github.com/gopherconjp/assie/internal/app/assistant/member"
	"github.com/gopherconjp/assie/internal/app/assistant/setting"
	"github.com/gopherconjp/assie/internal/app/assistant/talk"
	"github.com/gopherconjp/assie/internal/app/config"
	"github.com/gopherconjp/assie/internal/app/store"
)

func TestMain(m *testing.M) {
	time.Local = time.FixedZone("JST", 9*60*60)
	m.Run()
}

func pluck[C, T any](calls []C, f func(C) T) []T {
	out := make([]T, len(calls))
	for i, c := range calls {
		out[i] = f(c)
	}
	return out
}

func reqs(m *RunnerMock) []ai.Request {
	return pluck(m.RunCalls(), func(c RunnerMockRunCall) ai.Request { return c.Req })
}

func lastReq(m *RunnerMock) ai.Request {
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
		PostPickerFunc:      func(context.Context, setting.Picker) error { return nil },
		UpdatePickerFunc:    func(context.Context, string, setting.Picker) error { return nil },
		PostProposalFunc:    func(context.Context, member.Proposal) error { return nil },
		UpdateProposalFunc:  func(context.Context, string, member.Proposal) error { return nil },
		LookUpPersonFunc: func(_ context.Context, id string) (member.Person, error) {
			return member.Person{ID: id, Name: "name" + id}, nil
		},
		FindPeopleFunc: func(context.Context, string) ([]member.Person, error) { return nil, nil },
		SendFunc:       func(context.Context, talk.Place, string, string) error { return nil },
		AckFunc:        func(context.Context, talk.Place, string) error { return nil },
		ShowTypingFunc: func(context.Context, talk.Place) error { return nil },
		BeforeFunc:     func(context.Context, string, string, int) ([]store.Event, error) { return nil, nil },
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

func structured(t *testing.T, v any) ai.Result {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return ai.Result{Structured: b}
}

func newMachine() *MachineMock {
	return &MachineMock{
		ConfigDirFunc:  func() (string, error) { return "/claude", nil },
		LimitsOnlyFunc: func(string) (string, error) { return "", nil },
		LimitRulesFunc: func(string) ([]string, []string, error) { return nil, nil, nil },
		WriteHideAccountFunc: func(dir string) (string, error) {
			plugin := filepath.Join(dir, "hide")
			return plugin, os.Mkdir(plugin, 0o700)
		},
		AccountEmailFunc:  func() (string, error) { return "", nil },
		KeepCheckoutsFunc: func(context.Context, string) ([]string, error) { return nil, nil },
	}
}

func newAgent(t *testing.T, llm ai.Runner) (*Assistant, *store.Store, *ChatMock) {
	t.Helper()
	dir := t.TempDir()
	cfg := &config.Config{StateDir: dir, Discord: config.Discord{OwnerID: "owner", MemberIDs: []string{"21", "22"}, Guests: config.Guests{PerPerson: 10, Total: 30}}, Claude: config.Claude{ReaderModel: "haiku", ReflectorModel: "sonnet", AgentModel: "opus", Workdir: dir, Timeout: time.Minute, AskPermission: new(true), RotateAt: 0.5, Parallel: 3}, Reflect: config.Reflect{Quiet: 15 * time.Second, MaxWait: 5 * time.Minute}, Board: config.Board{ExpireAfter: 72 * time.Hour}}
	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	chat := newChat()
	a := New(cfg, st, llm, newMachine(), chat, "/bin/assie", slog.New(slog.DiscardHandler))
	return a, st, chat
}

func replies(res ai.Result, err error) *RunnerMock {
	return &RunnerMock{RunFunc: func(context.Context, ai.Request) (ai.Result, error) { return res, err }}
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
		run, ok := a.work.Take()
		if !ok {
			return
		}
		run(context.Background())
	}
}

func waitingJobs(a *Assistant) int {
	return a.work.View().Waiting
}

func runTurn(t *testing.T, a *Assistant, text, resume string) {
	t.Helper()
	turn := a.talks.turns.beginItem(store.Item{ID: 1, Title: "x"})
	defer a.talks.turns.end(turn)
	if _, err := a.agent.runTurn(t.Context(), turn, nil, text, resume); err != nil {
		t.Fatal(err)
	}
}

func changeMember(t *testing.T, a *Assistant, userID string, isMember bool) {
	t.Helper()
	update(t, a.st, func(s *store.State) {
		s.MemberChanges = maps.Clone(s.MemberChanges)
		if s.MemberChanges == nil {
			s.MemberChanges = map[string]bool{}
		}
		s.MemberChanges[userID] = isMember
	})
}

func event(id, content string) store.Event {
	return store.Event{ID: id, ChannelID: "c1", ChannelName: "core", AuthorName: "alice", Content: content, Link: "https://discord.com/channels/g/c1/" + id}
}

func stoppedByPosts(t *testing.T, llm ai.Runner) (context.Context, *Assistant, *store.Store, *ChatMock) {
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

func logOf(a *Assistant) *bytes.Buffer {
	var out bytes.Buffer
	a.log = slog.New(slog.NewTextHandler(&out, nil))
	a.process.log, a.agent.log, a.agent.limits.Log, a.digest.Log, a.cards.Log, a.routines.Log, a.settings.Log, a.settings.roster.Log, a.talks.log = a.log, a.log, a.log, a.log, a.log, a.log, a.log, a.log, a.log
	return &out
}

func hasLog(t *testing.T, out *bytes.Buffer, lines ...string) {
	t.Helper()
	for _, line := range lines {
		if !strings.Contains(out.String(), line) {
			t.Errorf("missing %q in %s", line, out)
		}
	}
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
		b.cards.Sync(context.Background())
		b.cards.Sync(context.Background())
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
		if n := waitingJobs(a); n != 0 {
			t.Errorf("jobs=%d", n)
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
	b := New(a.cfg, st, a.agent.llm, newMachine(), chat, "/bin/assie", a.log)
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("state.json was written: %v", err)
	}
	if got := itemOf(st, id).Status; got != store.StatusRunning {
		t.Errorf("status=%s", got)
	}
	if waitingJobs(b) != 0 || len(b.talks.queue.waiting) != 0 {
		t.Errorf("jobs=%d waiting=%v", waitingJobs(b), b.talks.queue.waiting)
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

func wallClock(t *testing.T, at time.Time) {
	t.Helper()
	if at.IsZero() || at != at.Round(0) {
		t.Errorf("at=%v", at)
	}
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
		return New(&config.Config{StateDir: dir}, st, nil, newMachine(), nil, "", slog.New(slog.DiscardHandler))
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

func as[T any](t *testing.T, v any) T {
	t.Helper()
	got, ok := v.(T)
	if !ok {
		t.Fatalf("%T is not %s", v, reflect.TypeFor[T]())
	}
	return got
}

func restart(t *testing.T, a *Assistant, chat *ChatMock) (*Assistant, *store.Store) {
	t.Helper()
	st, err := store.Open(a.cfg.StateDir)
	if err != nil {
		t.Fatal(err)
	}
	b := New(a.cfg, st, a.agent.llm, newMachine(), chat, "/bin/assie", slog.New(slog.DiscardHandler))
	b.routines.Fixed = a.routines.Fixed
	b.process.keepCheckouts, b.process.accountEmail = a.process.keepCheckouts, a.process.accountEmail
	if err := b.Recover(t.Context()); err != nil {
		t.Fatal(err)
	}
	return b, st
}
