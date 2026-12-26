package assistant

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/gopherconjp/assie/internal/adapter/claude"
	"github.com/gopherconjp/assie/internal/adapter/claude/prompt"
	"github.com/gopherconjp/assie/internal/app/assistant/query"
	"github.com/gopherconjp/assie/internal/app/assistant/talk"
	"github.com/gopherconjp/assie/internal/app/config"
	"github.com/gopherconjp/assie/internal/app/store"
)

func writeRoutines(t *testing.T, a *Assistant, body string, edited time.Time) {
	t.Helper()
	writeFile(t, a.cfg.RoutinesPath(), body)
	if err := os.Chtimes(a.cfg.RoutinesPath(), edited, edited); err != nil {
		t.Fatal(err)
	}
}

func slowRoutine(took time.Duration) *RunnerMock {
	return &RunnerMock{RunFunc: func(_ context.Context, req claude.Request) (claude.Result, error) {
		if strings.Contains(req.Prompt, "定期のルーティン") {
			time.Sleep(took)
			return claude.Result{Text: "見ました"}, nil
		}
		return claude.Result{Text: "返事", SessionID: "s"}, nil
	}}
}

func Test_turns_of(t *testing.T) {
	t.Parallel()
	a, st, chat := newAgent(t, &RunnerMock{})
	addOpenItem(t, st, store.Item{Kind: store.KindTask, Title: "x"})
	dm, routine := a.talks.turns.begin(inDM, ""), a.talks.turns.begin(notTalking, "monitor")
	closeItem := queryOf(query.Close, query.CloseArgs{ItemID: 1, Reason: "済んだ"})
	for name, q := range map[string]query.Query{"ルーティン": in(routine, closeItem), "鍵なし": closeItem, "知らない鍵": in(&turn{key: "x"}, closeItem)} {
		if _, err := a.answer(t.Context(), q); err == nil {
			t.Errorf("%s closed an item while the owner was talking", name)
		}
	}
	ask(t, a, in(routine, mergeQuery("x")))
	ask(t, a, in(dm, releaseQuery()))
	if got := postedQuestions(chat); len(got) != 2 || got[0].Routine != "monitor" || got[1].Routine != "" {
		t.Errorf("posted=%+v", got)
	}
	a.talks.turns.end(routine)
	ask(t, a, in(dm, closeItem))
	if closed := a.talks.turns.end(dm); len(closed) != 1 {
		t.Errorf("closed=%+v", closed)
	}
}

func Test_turn_readByOthers(t *testing.T) {
	t.Parallel()
	t.Run("channel cannot read the board while a routine runs", func(t *testing.T) {
		t.Parallel()
		a, _, _ := newAgent(t, &RunnerMock{})
		channel, routine := a.talks.turns.begin(inChannel, ""), a.talks.turns.begin(notTalking, "monitor")
		board := query.Query{Name: query.Board}
		ask(t, a, in(routine, board))
		for name, q := range map[string]query.Query{"チャンネル": in(channel, board), "鍵なし": board} {
			if _, err := a.answer(t.Context(), q); err == nil {
				t.Errorf("%s read the board", name)
			}
		}
		a.talks.turns.end(channel)
		ask(t, a, board)
	})

	t.Run("channel handoff cannot read the board", func(t *testing.T) {
		t.Parallel()
		var errs []error
		llm := &RunnerMock{}
		a, _, _ := newAgent(t, llm)
		llm.RunFunc = func(ctx context.Context, req claude.Request) (claude.Result, error) {
			if req.Prompt == handoffPrompt {
				_, err := a.answer(ctx, from(req, query.Query{Name: query.Board}))
				errs = append(errs, err)
			}
			return claude.Result{Text: "ok", SessionID: "s", ContextUsed: 0.9}, nil
		}
		converse(t, a, Msg{Place: talk.Channel("c9"), ID: "1", Text: "状況は"})
		converse(t, a, Msg{Place: talk.OwnerDM, ID: "2", Text: "状況は"})
		if len(errs) != 2 || errs[0] == nil || errs[1] != nil {
			t.Errorf("errs=%v", errs)
		}
	})
}

func Test_turn_knowsDone(t *testing.T) {
	t.Parallel()
	t.Run("routine cannot repeat a question answered while it runs", func(t *testing.T) {
		t.Parallel()
		llm := replies(claude.Result{Text: "ok", SessionID: "s"}, nil)
		a, st, _ := newAgent(t, llm)
		refused := func(q query.Query) bool {
			_, err := a.answer(t.Context(), q)
			return err != nil && strings.Contains(err.Error(), "同じ質問")
		}
		runMonitor(t, a, llm, func(from func(query.Query) query.Query) {
			ask(t, a, from(mergeQuery("x")))
			llm.RunFunc = replies(claude.Result{Text: "ok", SessionID: "s"}, nil).RunFunc
			if err := a.Answer(t.Context(), "owner", questions(st)[0].ID, "question", 0); err != nil {
				t.Fatal(err)
			}
			runJobs(a)
			if !questions(st)[0].Delivered || !refused(from(mergeQuery("x"))) {
				t.Error("asked again while its prompt still showed the question as waiting")
			}
		})
		runMonitor(t, a, llm, func(from func(query.Query) query.Query) {
			if refused(from(mergeQuery("x"))) {
				t.Error("a later run saw the answer and may ask again")
			}
		})
	})

	t.Run("routine cannot repeat a question withdrawn by the owners talk", func(t *testing.T) {
		t.Parallel()
		llm := &RunnerMock{}
		a, st, _ := newAgent(t, llm)
		runMonitor(t, a, llm, func(from func(query.Query) query.Query) {
			q := from(mergeQuery("x"))
			ask(t, a, q)
			if _, err := withdraw(a, questions(st)[0].ID); err != nil {
				t.Fatal(err)
			}
			if _, err := a.answer(t.Context(), q); err == nil || !strings.Contains(err.Error(), "同じ質問") {
				t.Errorf("err=%v", err)
			}
			q = from(mergeQuery("y"))
			ask(t, a, q)
			ask(t, a, from(queryOf(query.Withdraw, query.WithdrawArgs{QuestionIDs: []int{questions(st)[1].ID}})))
			ask(t, a, q)
		})
	})

	t.Run("routine may ask again after replacing its own question", func(t *testing.T) {
		t.Parallel()
		llm := &RunnerMock{}
		a, st, _ := newAgent(t, llm)
		runMonitor(t, a, llm, func(from func(query.Query) query.Query) {
			ask(t, a, from(mergeQuery("x")))
			replace := from(replacing(mergeArgs("y"), questions(st)[0].ID))
			ask(t, a, replace)
			ask(t, a, from(mergeQuery("x")))
		})
		runMonitor(t, a, llm, func(from func(query.Query) query.Query) {
			if _, err := a.answer(t.Context(), from(mergeQuery("y"))); err == nil {
				t.Error("a question still waiting from an earlier run must block the same one")
			}
		})
	})
}

func Test_turn_name(t *testing.T) {
	t.Parallel()
	a, _, _ := newAgent(t, replies(claude.Result{Text: prompt.NoReport, SessionID: "s"}, nil))
	llm := a.llm.Runner.(*RunnerMock)
	converse(t, a, Msg{Place: talk.OwnerDM, ID: "1", Text: "x"})
	converse(t, a, Msg{Place: talk.Channel("c9"), ID: "2", Text: "x"})
	a.runRoutine(t.Context(), config.Routine{Name: "monitor", Prompt: "p"})
	if _, err := a.runAgent(t.Context(), "x", ""); err != nil {
		t.Fatal(err)
	}
	for i, want := range []string{"DM の会話", "チャンネルの会話", "ルーティン「monitor」", "承認した項目の実行"} {
		if got := reqs(llm)[i].MCPConfig; !strings.Contains(got, `"--from","`+want) {
			t.Errorf("want %q in %s", want, got)
		}
	}
}
