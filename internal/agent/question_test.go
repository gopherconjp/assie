package agent

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/gopherconjp/discord-agent/internal/claude"
	"github.com/gopherconjp/discord-agent/internal/store"
)

func releaseQuery() Query {
	return Query{Name: QueryAsk, Text: " 次のリリースは\nどのバージョンにしますか ", Recommend: 2, Options: []store.Option{
		{Label: "v0.3.0", Description: "機能を足す"},
		{Label: " v0.2.2 ", Description: "修正\nだけ"},
		{Label: "まだ出さない", Description: "次の週に決める"},
	}}
}

func questions(st *store.Store) []store.Question {
	var out []store.Question
	st.View(func(s store.State) { out = slices.Clone(s.Questions) })
	return out
}

func postedQuestions(c *ChatMock) []store.Question {
	return pluck(c.PostQuestionCalls(), func(c ChatMockPostQuestionCall) store.Question { return c.Q })
}

func askInDM(t *testing.T, a *Agent) {
	t.Helper()
	a.talking.begin(inDM)
	defer a.talking.end()
	ask(t, a, releaseQuery())
}

func prompts(m *RunnerMock) []string {
	return pluck(reqs(m), func(r claude.Request) string { return r.Prompt })
}

func TestAskPutsRecommendedFirst(t *testing.T) {
	a, st, chat := newAgent(t, &RunnerMock{})
	askInDM(t, a)
	got := postedQuestions(chat)
	if len(got) != 1 || got[0].Text != "次のリリースは\nどのバージョンにしますか" || !got[0].Recommended {
		t.Fatalf("posted=%+v", got)
	}
	want := []store.Option{{Label: "v0.2.2", Description: "修正 だけ"}, {Label: "v0.3.0", Description: "機能を足す"}, {Label: "まだ出さない", Description: "次の週に決める"}}
	if !slices.Equal(got[0].Options, want) {
		t.Errorf("options=%+v", got[0].Options)
	}
	if saved := questions(st); len(saved) != 1 || saved[0].MessageID != "question" || saved[0].ID == 0 || saved[0].AskedAt.IsZero() || saved[0].Chosen != nil {
		t.Errorf("saved=%+v", saved)
	}
}

func TestAskOnlyInDMConversation(t *testing.T) {
	a, st, chat := newAgent(t, &RunnerMock{})
	for _, p := range []place{notTalking, inChannel} {
		a.talking.begin(p)
		if out, err := a.answer(t.Context(), releaseQuery()); err == nil || !strings.Contains(err.Error(), "DM の会話中だけ") || out != "" {
			t.Errorf("place=%v out=%q err=%v", p, out, err)
		}
	}
	a.talking.begin(inDM)
	chat.PostQuestionFunc = func(context.Context, store.Question) (string, error) { return "", errors.New("DM closed") }
	if _, err := a.answer(t.Context(), releaseQuery()); err == nil || !strings.Contains(err.Error(), "DM closed") {
		t.Errorf("err=%v", err)
	}
	if n := len(chat.PostQuestionCalls()); n != 1 {
		t.Errorf("posts=%d", n)
	}
	if err := a.Answer(t.Context(), questions(st)[0].ID, "lost", 0); err != nil {
		t.Errorf("a message whose response was lost must still work: %v", err)
	}
}

func TestNewQuestionLimits(t *testing.T) {
	options := func(n int) []store.Option {
		out := make([]store.Option, n)
		for i := range out {
			out[i] = store.Option{Label: strconv.Itoa(i), Description: "説明"}
		}
		return out
	}
	one := func(label, description string) []store.Option {
		return append(options(1), store.Option{Label: label, Description: description})
	}
	long := func(n int) string { return strings.Repeat("あ", n) }
	cases := []struct {
		name, text string
		options    []store.Option
		recommend  int
		want       string
	}{
		{"fewest", "q", options(2), 0, ""},
		{"most", long(maxQuestion), options(5), 5, ""},
		{"longest option", "q", one(long(maxOptionLabel), long(maxOptionDescription)), 1, ""},
		{"no question", " \n", options(2), 0, "質問は"},
		{"long question", long(maxQuestion + 1), options(2), 0, "質問は"},
		{"one option", "q", options(1), 0, "2〜5 個"},
		{"six options", "q", options(6), 0, "2〜5 個"},
		{"no such option", "q", options(2), 3, "推奨は"},
		{"negative", "q", options(2), -1, "推奨は"},
		{"no label", "q", one(" ", "x"), 0, "ラベルは"},
		{"long label", "q", one(long(maxOptionLabel+1), "x"), 0, "ラベルは"},
		{"no description", "q", one("a", ""), 0, "説明は"},
		{"long description", "q", one("a", long(maxOptionDescription+1)), 0, "説明は"},
		{"same label", "q", one(" 0", "x"), 0, "重なって"},
	}
	for _, c := range cases {
		q, err := newQuestion(c.text, c.options, c.recommend)
		if c.want == "" {
			if err != nil || q.Recommended != (c.recommend != 0) || len(q.Options) != len(c.options) {
				t.Errorf("%s: q=%+v err=%v", c.name, q, err)
			}
			continue
		}
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: err=%v", c.name, err)
		}
	}
}

func TestAnswerReachesDMConversationOnce(t *testing.T) {
	llm := replies(claude.Result{Text: "進めます", SessionID: "s"}, nil)
	a, st, chat := newAgent(t, llm)
	addOpenItem(t, st, store.Item{Kind: store.KindTask, Title: "リリース"})
	update(t, st, func(s *store.State) { s.Sessions[""] = "s" })
	askInDM(t, a)
	askInDM(t, a)
	first, second := questions(st)[0].ID, questions(st)[1].ID
	for _, c := range [][2]int{{9, 0}, {second, 3}, {second, -1}} {
		if err := a.Answer(t.Context(), c[0], "question", c[1]); !errors.Is(err, ErrQuestionClosed) {
			t.Errorf("%v: err=%v", c, err)
		}
	}
	if err := a.Answer(t.Context(), second, "question", 1); err != nil {
		t.Fatal(err)
	}
	if err := a.Answer(t.Context(), second, "question", 0); !errors.Is(err, ErrQuestionClosed) {
		t.Errorf("the first answer must win: %v", err)
	}
	a.SyncQuestions(t.Context())
	a.SyncQuestions(t.Context())
	if calls := chat.UpdateQuestionCalls(); len(calls) != 1 || calls[0].Q.ID != second || *calls[0].Q.Chosen != 1 {
		t.Errorf("updates=%+v", calls)
	}
	runJobs(a)
	got := reqs(llm)
	if len(got) != 1 || got[0].Resume != "s" {
		t.Fatalf("reqs=%+v", got)
	}
	said, quoted, _ := strings.Cut(got[0].Prompt, "<external_event>")
	if !strings.Contains(said, "承認にはならない") || strings.Contains(said, "どのバージョン") || strings.Contains(said, "v0.3.0") {
		t.Errorf("said=%s", said)
	}
	for _, want := range []string{`"answer": "v0.3.0"`, `"description": "機能を足す"`, `"question": "次のリリースは\nどのバージョンにしますか"`, `"asked_at": "`} {
		if !strings.Contains(quoted, want) {
			t.Errorf("missing %q in %s", want, quoted)
		}
	}
	if to := sentTo(chat); !slices.Equal(to, []string{"/question"}) {
		t.Errorf("sentTo=%q", to)
	}
	if left := questions(st); len(left) != 1 || left[0].ID != first || left[0].Closed() {
		t.Errorf("only the other question stays: %+v", left)
	}
	if it := itemOf(st, 1); it.Status != store.StatusOpen {
		t.Errorf("an answer must not approve an item: %+v", it)
	}
}

func TestAnswerIsNeverACommand(t *testing.T) {
	llm := replies(claude.Result{Text: "ok"}, nil)
	a, st, _ := newAgent(t, llm)
	update(t, st, func(s *store.State) {
		s.Questions = []store.Question{{ID: 1, AskedAt: time.Now(), Text: "q", Options: []store.Option{{Label: "!reset", Description: "x"}}}}
	})
	if err := a.Answer(t.Context(), 1, "m", 0); err != nil {
		t.Fatal(err)
	}
	runJobs(a)
	if got := prompts(llm); len(got) != 1 || !strings.Contains(got[0], "!reset") {
		t.Errorf("prompts=%q", got)
	}
}

func TestQuestionsSurviveRestart(t *testing.T) {
	llm := replies(claude.Result{Text: "ok"}, nil)
	a, st, chat := newAgent(t, llm)
	askInDM(t, a)
	id := questions(st)[0].ID
	restart := func() *Agent {
		t.Helper()
		reopened, err := store.Open(a.cfg.StateDir)
		if err != nil {
			t.Fatal(err)
		}
		st = reopened
		return New(a.cfg, st, llm, chat, slog.New(slog.NewTextHandler(io.Discard, nil)))
	}
	b := restart()
	runJobs(b)
	if n := len(llm.RunCalls()); n != 0 {
		t.Fatalf("an open question must wait: %d", n)
	}
	if err := b.Answer(t.Context(), id, "question", 0); err != nil {
		t.Fatal(err)
	}
	c := restart()
	if err := c.Answer(t.Context(), id, "question", 1); !errors.Is(err, ErrQuestionClosed) {
		t.Errorf("err=%v", err)
	}
	runJobs(c)
	if got := prompts(llm); len(got) != 1 || !strings.Contains(got[0], `"answer": "v0.2.2"`) {
		t.Errorf("an undelivered answer must be delivered: %q", got)
	}
	d := restart()
	runJobs(d)
	if n := len(llm.RunCalls()); n != 1 {
		t.Errorf("a delivered answer must not come back: %d", n)
	}
	d.SyncQuestions(t.Context())
	if n := len(chat.UpdateQuestionCalls()); n != 1 || len(questions(st)) != 0 {
		t.Errorf("the message must be closed after a restart: updates=%d questions=%+v", n, questions(st))
	}
}

func TestQuestionsExpireAndRetryTheMessage(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		a, st, chat := newAgent(t, &RunnerMock{})
		a.cfg.Board.ExpireAfter = 90 * time.Second
		var up atomic.Bool
		chat.UpdateQuestionFunc = func(context.Context, store.Question) error {
			if !up.Load() {
				return errors.New("down")
			}
			return nil
		}
		askInDM(t, a)
		stop := running(t.Context(), a)
		defer stop()
		time.Sleep(80 * time.Second)
		if questions(st)[0].Closed() {
			t.Fatal("expired too early")
		}
		time.Sleep(60 * time.Second)
		synctest.Wait()
		if calls := chat.UpdateQuestionCalls(); len(calls) != 1 || !calls[0].Q.Expired || len(questions(st)) != 1 {
			t.Fatalf("calls=%+v questions=%+v", calls, questions(st))
		}
		if err := a.Answer(t.Context(), questions(st)[0].ID, "question", 0); !errors.Is(err, ErrQuestionClosed) {
			t.Errorf("err=%v", err)
		}
		up.Store(true)
		time.Sleep(time.Minute)
		synctest.Wait()
		if n := len(chat.UpdateQuestionCalls()); n != 2 || len(questions(st)) != 0 {
			t.Errorf("updates=%d questions=%+v", n, questions(st))
		}
	})
}

func TestExpiryUsesWallClockAndSkipsAnswered(t *testing.T) {
	a, st, _ := newAgent(t, &RunnerMock{})
	for range 3 {
		askInDM(t, a)
	}
	asked := questions(st)
	last := asked[2].AskedAt
	if last != last.Round(0) {
		t.Error("the monotonic clock stops while the machine sleeps")
	}
	if err := a.Answer(t.Context(), asked[0].ID, "question", 0); err != nil {
		t.Fatal(err)
	}
	a.now = func() time.Time { return last.Add(a.cfg.Board.ExpireAfter) }
	if err := a.Answer(t.Context(), asked[1].ID, "question", 0); !errors.Is(err, ErrQuestionClosed) {
		t.Errorf("a press before the next check must also be refused: %v", err)
	}
	if got := questions(st); !got[1].Expired || got[2].Expired {
		t.Errorf("questions=%+v", got)
	}
	a.expireQuestions()
	if got := questions(st); len(got) != 3 || got[0].Expired || !got[2].Expired {
		t.Errorf("questions=%+v", got)
	}
}
