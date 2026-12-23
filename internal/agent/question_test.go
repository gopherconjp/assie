package agent

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"slices"
	"strconv"
	"strings"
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
	if saved := questions(st); len(saved) != 1 || saved[0].MessageID != "question" || saved[0].AskedAt.IsZero() || saved[0].Chosen != nil {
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
	if n := len(chat.PostQuestionCalls()); n != 1 || len(questions(st)) != 0 {
		t.Errorf("posts=%d questions=%+v", n, questions(st))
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
	for _, c := range []struct {
		id     string
		choice int
	}{{"other", 0}, {"question", 3}, {"question", -1}} {
		if _, err := a.Answer(t.Context(), c.id, c.choice); !errors.Is(err, ErrQuestionClosed) {
			t.Errorf("%+v: err=%v", c, err)
		}
	}
	q, err := a.Answer(t.Context(), "question", 1)
	if err != nil || *q.Chosen != 1 {
		t.Fatalf("q=%+v err=%v", q, err)
	}
	if _, err := a.Answer(t.Context(), "question", 0); !errors.Is(err, ErrQuestionClosed) {
		t.Errorf("the first answer must win: %v", err)
	}
	runJobs(a)
	got := reqs(llm)
	if len(got) != 1 || got[0].Resume != "s" {
		t.Fatalf("reqs=%+v", got)
	}
	for _, want := range []string{`"answer":"v0.3.0"`, `"description":"機能を足す"`, `"question":"次のリリースは\nどのバージョンにしますか"`, `"asked_at":"`, "承認にはならない"} {
		if !strings.Contains(got[0].Prompt, want) {
			t.Errorf("missing %q in %s", want, got[0].Prompt)
		}
	}
	if to := sentTo(chat); !slices.Equal(to, []string{"/question"}) {
		t.Errorf("sentTo=%q", to)
	}
	if _, err := a.Answer(t.Context(), "question", 0); !errors.Is(err, ErrQuestionClosed) || len(questions(st)) != 0 {
		t.Errorf("err=%v questions=%+v", err, questions(st))
	}
	if it := itemOf(st, 1); it.Status != store.StatusOpen {
		t.Errorf("an answer must not approve an item: %+v", it)
	}
}

func TestAnswerIsNeverACommand(t *testing.T) {
	llm := replies(claude.Result{Text: "ok"}, nil)
	a, st, _ := newAgent(t, llm)
	update(t, st, func(s *store.State) {
		s.Questions = []store.Question{{MessageID: "m", Text: "q", Options: []store.Option{{Label: "!reset", Description: "x"}}}}
	})
	if _, err := a.Answer(t.Context(), "m", 0); err != nil {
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
	if _, err := b.Answer(t.Context(), "question", 0); err != nil {
		t.Fatal(err)
	}
	c := restart()
	if _, err := c.Answer(t.Context(), "question", 1); !errors.Is(err, ErrQuestionClosed) {
		t.Errorf("err=%v", err)
	}
	runJobs(c)
	if got := prompts(llm); len(got) != 1 || !strings.Contains(got[0], `"answer":"v0.2.2"`) {
		t.Errorf("an undelivered answer must be delivered: %q", got)
	}
	runJobs(restart())
	if n := len(llm.RunCalls()); n != 1 {
		t.Errorf("a delivered answer must not come back: %d", n)
	}
}

func TestQuestionsExpire(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		llm := replies(claude.Result{Text: "ok"}, nil)
		a, st, chat := newAgent(t, llm)
		a.cfg.Board.ExpireAfter = 90 * time.Second
		chat.ExpireQuestionFunc = func(context.Context, store.Question) error { return errors.New("down") }
		askInDM(t, a)
		stop := running(t.Context(), a)
		defer stop()
		time.Sleep(80 * time.Second)
		if n := len(questions(st)); n != 1 {
			t.Fatalf("expired too early: %d", n)
		}
		time.Sleep(60 * time.Second)
		synctest.Wait()
		if calls := chat.ExpireQuestionCalls(); len(calls) != 1 || calls[0].Q.MessageID != "question" || len(questions(st)) != 0 {
			t.Errorf("calls=%+v questions=%+v", calls, questions(st))
		}
		if _, err := a.Answer(t.Context(), "question", 0); !errors.Is(err, ErrQuestionClosed) || len(llm.RunCalls()) != 0 {
			t.Errorf("err=%v", err)
		}
	})
}

func TestAnsweredQuestionsDoNotExpire(t *testing.T) {
	a, st, chat := newAgent(t, &RunnerMock{})
	askInDM(t, a)
	if _, err := a.Answer(t.Context(), "question", 0); err != nil {
		t.Fatal(err)
	}
	a.now = func() time.Time { return time.Now().Add(a.cfg.Board.ExpireAfter) }
	a.expireQuestions(t.Context())
	if len(questions(st)) != 1 || len(chat.ExpireQuestionCalls()) != 0 {
		t.Errorf("questions=%+v", questions(st))
	}
}
