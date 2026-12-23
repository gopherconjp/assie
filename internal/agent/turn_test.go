package agent

import (
	"context"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/gopherconjp/assie/internal/claude"
	"github.com/gopherconjp/assie/internal/config"
	"github.com/gopherconjp/assie/internal/store"
)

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
		if err := a.Converse(t.Context(), Msg{ID: "m", Text: "調べて"}); err != nil {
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
	closeItem := Query{Name: QueryClose, ItemID: 1, Reason: "済んだ"}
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
