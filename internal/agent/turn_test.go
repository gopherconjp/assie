package agent

import (
	"context"
	"errors"
	"os"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/gopherconjp/assie/internal/claude"
	"github.com/gopherconjp/assie/internal/config"
	"github.com/gopherconjp/assie/internal/prompt"
	"github.com/gopherconjp/assie/internal/store"
)

func writeRoutines(t *testing.T, a *Agent, body string, edited time.Time) {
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

func TestConversationDoesNotWaitForARoutine(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		a, _, chat := newAgent(t, slowRoutine(10*time.Minute))
		a.cfg.Claude.Timeout = 20 * time.Minute
		a.cfg.Routines = []config.Routine{{Name: "monitor", Every: time.Hour, Prompt: "p"}}
		stop := running(t.Context(), a)
		time.Sleep(routineCheckEvery + time.Second)
		if err := a.Converse(t.Context(), Msg{Dest: OwnerDM, ID: "m", Text: "調べて"}); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		if got := sent(chat); !slices.Equal(got, []string{"返事"}) {
			t.Errorf("sent=%q", got)
		}
		stop()
		if got := sent(chat); !slices.Equal(got, []string{"返事", "【monitor】\n見ました"}) {
			t.Errorf("a running routine must finish before the daemon stops: %q", got)
		}
	})
}

func TestRoutinesRunOneAtATime(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		llm := slowRoutine(10 * time.Minute)
		a, _, _ := newAgent(t, llm)
		a.cfg.Routines = []config.Routine{{Name: "a", Every: time.Hour, Prompt: "p"}, {Name: "b", Every: time.Hour, Prompt: "p"}}
		stop := running(t.Context(), a)
		defer stop()
		time.Sleep(routineCheckEvery + 9*time.Minute)
		if n := len(llm.RunCalls()); n != 1 {
			t.Errorf("runs=%d", n)
		}
		time.Sleep(2 * time.Minute)
		if n := len(llm.RunCalls()); n != 2 {
			t.Errorf("runs=%d", n)
		}
	})
}

func TestTurnsKeepTheirOwnRights(t *testing.T) {
	a, st, chat := newAgent(t, &RunnerMock{})
	addOpenItem(t, st, store.Item{Kind: store.KindTask, Title: "x"})
	dm, routine := a.turns.begin(inDM, ""), a.turns.begin(notTalking, "monitor")
	closeItem := query(QueryClose, CloseArgs{ItemID: 1, Reason: "済んだ"})
	for name, q := range map[string]Query{"ルーティン": in(routine, closeItem), "鍵なし": closeItem, "知らない鍵": in(&turn{key: "x"}, closeItem)} {
		if _, err := a.answer(t.Context(), q); err == nil {
			t.Errorf("%s closed an item while the owner was talking", name)
		}
	}
	ask(t, a, in(routine, mergeQuery("x")))
	ask(t, a, in(dm, releaseQuery()))
	if got := postedQuestions(chat); len(got) != 2 || got[0].Routine != "monitor" || got[1].Routine != "" {
		t.Errorf("posted=%+v", got)
	}
	a.turns.end(routine)
	ask(t, a, in(dm, closeItem))
	if closed := a.turns.end(dm); len(closed) != 1 {
		t.Errorf("closed=%+v", closed)
	}
}

func TestChannelCannotReadTheBoardWhileARoutineRuns(t *testing.T) {
	a, _, _ := newAgent(t, &RunnerMock{})
	channel, routine := a.turns.begin(inChannel, ""), a.turns.begin(notTalking, "monitor")
	board := Query{Name: QueryBoard}
	ask(t, a, in(routine, board))
	for name, q := range map[string]Query{"チャンネル": in(channel, board), "鍵なし": board} {
		if _, err := a.answer(t.Context(), q); err == nil {
			t.Errorf("%s read the board", name)
		}
	}
	a.turns.end(channel)
	ask(t, a, board)
}

func TestRoutineCannotRepeatAQuestionAnsweredWhileItRuns(t *testing.T) {
	llm := replies(claude.Result{Text: "ok", SessionID: "s"}, nil)
	a, st, _ := newAgent(t, llm)
	refused := func(q Query) bool {
		_, err := a.answer(t.Context(), q)
		return err != nil && strings.Contains(err.Error(), "同じ質問")
	}
	runMonitor(t, a, llm, func(from func(Query) Query) {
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
	runMonitor(t, a, llm, func(from func(Query) Query) {
		if refused(from(mergeQuery("x"))) {
			t.Error("a later run saw the answer and may ask again")
		}
	})
}

func TestRemovedRoutineDoesNotRunFromTheOldList(t *testing.T) {
	llm := &RunnerMock{}
	a, _, _ := newAgent(t, llm)
	write := func(body string) { writeRoutines(t, a, body, time.Now().Add(-time.Hour)) }
	const first = "- {name: a, every: 1h, prompt: 一}\n"
	write(first + "- {name: b, every: 1h, prompt: 二}\n- {name: c, every: 1h, prompt: 三}\n")
	llm.RunFunc = func(context.Context, claude.Request) (claude.Result, error) {
		write(first + "- {name: c, every: 1h, prompt: 直した}\n")
		return claude.Result{Text: prompt.NoReport}, nil
	}
	a.runRoutines(t.Context(), t.Context())
	if got := prompts(llm); len(got) != 2 || !strings.Contains(got[0], "一") || !strings.Contains(got[1], "直した") {
		t.Errorf("prompts=%q", got)
	}
}

func TestRoutinesWaitUntilTheFileSettles(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		llm := replies(claude.Result{Text: prompt.NoReport}, nil)
		a, _, _ := newAgent(t, llm)
		writeRoutines(t, a, "- {name: a, every: 1h, prompt: p}\n", time.Now().Add(routineCheckEvery/2))
		stop := running(t.Context(), a)
		defer stop()
		time.Sleep(routineCheckEvery + time.Second)
		if n := len(llm.RunCalls()); n != 0 {
			t.Errorf("ran %d times from a file that was just edited", n)
		}
		time.Sleep(routineCheckEvery)
		if n := len(llm.RunCalls()); n != 1 {
			t.Errorf("runs=%d", n)
		}
	})
}

func TestChannelHandoffCannotReadTheBoard(t *testing.T) {
	var errs []error
	llm := &RunnerMock{}
	a, _, _ := newAgent(t, llm)
	llm.RunFunc = func(ctx context.Context, req claude.Request) (claude.Result, error) {
		if req.Prompt == handoffPrompt {
			_, err := a.answer(ctx, from(req, Query{Name: QueryBoard}))
			errs = append(errs, err)
		}
		return claude.Result{Text: "ok", SessionID: "s", ContextUsed: 0.9}, nil
	}
	talk(t, a, Msg{Dest: ChannelDest("c9"), ID: "1", Text: "状況は"})
	talk(t, a, Msg{Dest: OwnerDM, ID: "2", Text: "状況は"})
	if len(errs) != 2 || errs[0] == nil || errs[1] != nil {
		t.Errorf("errs=%v", errs)
	}
}

func TestRoutineCannotRepeatAQuestionWithdrawnByTheOwnersTalk(t *testing.T) {
	llm := &RunnerMock{}
	a, st, _ := newAgent(t, llm)
	runMonitor(t, a, llm, func(from func(Query) Query) {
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
		ask(t, a, from(query(QueryWithdraw, WithdrawArgs{QuestionIDs: []int{questions(st)[1].ID}})))
		ask(t, a, q)
	})
}

func TestPermissionPromptNamesTheWork(t *testing.T) {
	a, _, _ := newAgent(t, replies(claude.Result{Text: prompt.NoReport, SessionID: "s"}, nil))
	llm := a.llm.(*RunnerMock)
	talk(t, a, Msg{Dest: OwnerDM, ID: "1", Text: "x"})
	talk(t, a, Msg{Dest: ChannelDest("c9"), ID: "2", Text: "x"})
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

func TestLaterRoutinesWaitWhenTheFileChangesMeanwhile(t *testing.T) {
	llm := &RunnerMock{}
	a, _, _ := newAgent(t, llm)
	const both = "- {name: a, every: 1h, prompt: 一}\n- {name: b, every: 1h, prompt: 二}\n"
	writeRoutines(t, a, both, time.Now().Add(-time.Hour))
	llm.RunFunc = func(context.Context, claude.Request) (claude.Result, error) {
		writeRoutines(t, a, both, time.Now())
		return claude.Result{Text: prompt.NoReport}, nil
	}
	a.runRoutines(t.Context(), t.Context())
	if got := prompts(llm); len(got) != 1 {
		t.Errorf("ran while the file was being edited: %q", got)
	}
	a.runRoutines(t.Context(), t.Context())
	if got := prompts(llm); len(got) != 2 || !strings.Contains(got[1], "二") {
		t.Errorf("the rest must run later: %q", got)
	}
}

func TestRoutinesChangingBoundaries(t *testing.T) {
	a, _, _ := newAgent(t, &RunnerMock{})
	if a.routinesChanging() {
		t.Error("no file must not hold routines back")
	}
	edited := time.Date(2026, 12, 23, 20, 0, 0, 0, time.UTC)
	writeRoutines(t, a, "", edited)
	for age, want := range map[time.Duration]bool{-time.Second: false, 0: true, routineSettle - time.Second: true, routineSettle: false} {
		a.now = func() time.Time { return edited.Add(age) }
		if got := a.routinesChanging(); got != want {
			t.Errorf("age=%v got=%v", age, got)
		}
	}
}

func TestRoutineMayAskAgainAfterReplacingItsOwnQuestion(t *testing.T) {
	llm := &RunnerMock{}
	a, st, _ := newAgent(t, llm)
	runMonitor(t, a, llm, func(from func(Query) Query) {
		ask(t, a, from(mergeQuery("x")))
		replace := from(replacing(mergeArgs("y"), questions(st)[0].ID))
		ask(t, a, replace)
		ask(t, a, from(mergeQuery("x")))
	})
	runMonitor(t, a, llm, func(from func(Query) Query) {
		if _, err := a.answer(t.Context(), from(mergeQuery("y"))); err == nil {
			t.Error("a question still waiting from an earlier run must block the same one")
		}
	})
}

func TestOnlyRoutinesKeepCheckouts(t *testing.T) {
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
	for _, p := range []place{inDM, inChannel} {
		talk := a.turns.begin(p, "")
		if _, err := a.runTurn(t.Context(), talk, nil, "依頼", ""); err != nil {
			t.Fatal(err)
		}
		a.turns.end(talk)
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
