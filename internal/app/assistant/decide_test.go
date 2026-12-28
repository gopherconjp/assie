package assistant

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/gopherconjp/assie/internal/adapter/claude"
	"github.com/gopherconjp/assie/internal/adapter/claude/prompt"
	"github.com/gopherconjp/assie/internal/app/assistant/board"
	"github.com/gopherconjp/assie/internal/app/assistant/talk"
	"github.com/gopherconjp/assie/internal/app/store"
)

func TestAssistant_Decide(t *testing.T) {
	t.Parallel()
	t.Run("only what runs is queued", func(t *testing.T) {
		t.Parallel()
		for act, want := range map[board.Action]int{board.Approve: 1, board.Reject: 0, board.Ack: 0, board.Dismiss: 0} {
			a, st, _ := newAgent(t, &RunnerMock{})
			if err := a.Decide(t.Context(), addOpenItem(t, st, store.Item{Kind: store.KindTask}), act, ""); err != nil {
				t.Errorf("%s: %v", act, err)
			}
			if got := waitingJobs(a); got != want {
				t.Errorf("%s: queued=%d", act, got)
			}
		}
	})

	t.Run("tells that the approved work will not run when stopped meanwhile", func(t *testing.T) {
		t.Parallel()
		ctx, a, st, _ := stoppedByPosts(t, &RunnerMock{})
		id := addOpenItem(t, st, store.Item{Kind: store.KindTask})
		if err := a.Decide(ctx, id, board.Approve, ""); err == nil || err.Error() != "shutting down" || itemOf(st, id).Status != store.StatusRunning || waitingJobs(a) != 0 {
			t.Errorf("err=%v status=%s queued=%d", err, itemOf(st, id).Status, waitingJobs(a))
		}
	})

	t.Run("refused after shutdown", func(t *testing.T) {
		t.Parallel()
		a, st, _ := newAgent(t, &RunnerMock{})
		id := addOpenItem(t, st, store.Item{Kind: store.KindTask, Title: "x", Action: "y"})
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		if err := a.Decide(ctx, id, board.Approve, ""); err == nil || err.Error() != "shutting down" {
			t.Fatalf("err=%v", err)
		}
		st.View(func(s store.State) {
			if s.Item(id).Status != store.StatusOpen {
				t.Errorf("status=%s", s.Item(id).Status)
			}
		})
	})

	t.Run("what could not be done may be tried again", func(t *testing.T) {
		t.Parallel()
		a, st, chat := newAgent(t, replies(claude.Result{Text: prompt.NotDone + "\n権限がない"}, nil))
		id := addOpenItem(t, st, store.Item{Kind: store.KindTask, Title: "t"})
		if err := a.Decide(t.Context(), id, board.Approve, ""); err != nil {
			t.Fatal(err)
		}
		runJobs(a)
		if it := itemOf(st, id); it.Status != store.StatusFailed || it.Result != "実行できませんでした: 権限がない" {
			t.Errorf("item=%+v", it)
		}
		if got := sent(chat); !slices.Equal(got, []string{"実行できませんでした: 権限がない"}) {
			t.Errorf("sent=%q", got)
		}
	})

	t.Run("approve executes and records", func(t *testing.T) {
		t.Parallel()
		llm := &RunnerMock{RunFunc: func(_ context.Context, req claude.Request) (claude.Result, error) {
			if req.Model != "opus" || req.NoTools || !strings.Contains(req.Prompt, "#50 の子 Issue を作る") {
				return claude.Result{}, errors.New("unexpected request")
			}
			return claude.Result{Text: "#70 を作りました"}, nil
		}}
		a, st, chat := newAgent(t, llm)
		id := addOpenItem(t, st, store.Item{Kind: store.KindTask, Title: "フォームを共有", Action: "#50 の子 Issue を作る"})
		if err := a.Decide(context.Background(), id, board.Approve, ""); err != nil {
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
		if err := a.Decide(context.Background(), id, board.Approve, ""); err == nil {
			t.Error("approved a closed item twice")
		}
		notes, err := os.ReadFile(filepath.Join(a.cfg.StateDir, "notes.md"))
		if err != nil || !strings.Contains(string(notes), "「フォームを共有」→ する") {
			t.Errorf("notes=%q err=%v", notes, err)
		}
	})

	t.Run("approve fills action of older task", func(t *testing.T) {
		t.Parallel()
		llm := &RunnerMock{RunFunc: func(context.Context, claude.Request) (claude.Result, error) { return claude.Result{Text: "済"}, nil }}
		a, st, _ := newAgent(t, llm)
		id := addOpenItem(t, st, store.Item{Kind: store.KindTask, Title: "名札を発注する"})
		if err := a.Decide(t.Context(), id, board.Approve, ""); err != nil {
			t.Fatal(err)
		}
		runJobs(a)
		if it := itemOf(st, id); it.Action != "名札を発注する" {
			t.Errorf("item=%+v", it)
		}
		if req := reqs(llm)[0]; req.Resume != "" {
			t.Errorf("resumed %q", req.Resume)
		}
		if p := reqs(llm)[0].Prompt; !strings.Contains(p, "\n\n\"名札を発注する\"\n\n") {
			t.Errorf("prompt=%s", p)
		}
	})

	t.Run("failed execution can be retried", func(t *testing.T) {
		t.Parallel()
		fail := true
		llm := &RunnerMock{RunFunc: func(context.Context, claude.Request) (claude.Result, error) {
			if fail {
				return claude.Result{Text: "途中"}, errors.New("timeout")
			}
			return claude.Result{Text: " できた\n"}, nil
		}}
		a, st, chat := newAgent(t, llm)
		id := addOpenItem(t, st, store.Item{Kind: store.KindTask})
		for _, want := range []struct {
			status store.Status
			result string
		}{{store.StatusFailed, "実行に失敗しました: timeout"}, {store.StatusDone, "できた"}} {
			if err := a.Decide(t.Context(), id, board.Approve, ""); err != nil {
				t.Fatal(err)
			}
			runJobs(a)
			if it := itemOf(st, id); it.Status != want.status || it.Result != want.result {
				t.Errorf("item=%+v", it)
			}
			fail = false
		}
		if got := sent(chat); !slices.Equal(got, []string{"実行に失敗しました: timeout", "反映しました: できた"}) {
			t.Errorf("sent=%q", got)
		}
		if got := sentTo(chat); !slices.Equal(got, []string{"/m1", "/m1"}) {
			t.Errorf("the result must reply to the board message: %q", got)
		}
	})

	t.Run("result that cannot be sent is logged", func(t *testing.T) {
		t.Parallel()
		a, st, chat := newAgent(t, replies(claude.Result{Text: "済み"}, nil))
		log := logOf(a)
		for _, fail := range []error{nil, errors.New("closed")} {
			chat.SendFunc = func(context.Context, talk.Place, string, string) error { return fail }
			if err := a.Decide(t.Context(), addOpenItem(t, st, store.Item{Kind: store.KindTask, Title: "x"}), board.Approve, ""); err != nil {
				t.Fatal(err)
			}
			runJobs(a)
			if logged := strings.Contains(log.String(), "level=ERROR"); logged != (fail != nil) {
				t.Errorf("log=%s", log)
			}
		}
		hasLog(t, log, `level=ERROR msg="send result" id=2 err=closed`)
	})

	t.Run("decision is shown when stopped", func(t *testing.T) {
		t.Parallel()
		ctx, a, st, _ := stoppedByPosts(t, &RunnerMock{})
		id := addOpenItem(t, st, store.Item{Kind: store.KindInfo, Title: "a"})
		if err := a.Decide(ctx, id, board.Ack, ""); err != nil {
			t.Fatal(err)
		}
		if it := itemOf(st, id); it.SyncedAt.Before(it.UpdatedAt) {
			t.Errorf("item=%+v", it)
		}
	})

	t.Run("approved item runs when state cannot be saved", func(t *testing.T) {
		t.Parallel()
		llm := replies(claude.Result{Text: "済み"}, nil)
		a, st, chat := newAgent(t, llm)
		id := addOpenItem(t, st, store.Item{Kind: store.KindTask, Title: "x"})
		unblock := blockSaves(t, a)
		if err := a.Decide(t.Context(), id, board.Approve, ""); err != nil {
			t.Error(err)
		}
		if err := a.Decide(t.Context(), id, board.Approve, ""); err == nil {
			t.Error("approved twice")
		}
		runJobs(a)
		if it := itemOf(st, id); len(llm.RunCalls()) != 1 || it.Status != store.StatusDone {
			t.Errorf("runs=%d item=%+v", len(llm.RunCalls()), it)
		}
		if got := chat.SendCalls(); len(got) != 1 || got[0].ReplyTo != "m1" {
			t.Errorf("sent=%+v", got)
		}
		unblock()
		a.sweep(t.Context())
		if s := savedState(t, a); s.Item(id).Status != store.StatusDone {
			t.Errorf("item=%+v", s.Item(id))
		}
	})

	t.Run("resent item is approved once", func(t *testing.T) {
		t.Parallel()
		llm := replies(claude.Result{Text: "済"}, nil)
		a, st, _ := boardOf(t, llm, 1)
		var wg sync.WaitGroup
		errs := make([]error, 8)
		for i := range errs {
			wg.Go(func() { errs[i] = a.Decide(t.Context(), 1, board.Approve, "") })
			wg.Go(func() { _, _ = a.cards.Resend(t.Context(), []int{1}) })
		}
		wg.Wait()
		runJobs(a)
		a.cards.Sync(t.Context())
		if n := len(slices.DeleteFunc(errs, func(err error) bool { return err != nil })); n != 1 {
			t.Errorf("approved %d times", n)
		}
		if n := len(llm.RunCalls()); n != 1 || itemOf(st, 1).Status != store.StatusDone {
			t.Errorf("ran %d times: %+v", n, itemOf(st, 1))
		}
	})

	t.Run("saves the wall clock", func(t *testing.T) {
		t.Parallel()
		a, st, _ := newAgent(t, &RunnerMock{})
		a.cards.Apply(t.Context(), []prompt.Op{{Op: prompt.OpAdd, Kind: store.KindInfo, Title: "t"}})
		if err := a.Decide(t.Context(), 1, board.Ack, ""); err != nil {
			t.Fatal(err)
		}
		wallClock(t, itemOf(st, 1).CreatedAt)
		wallClock(t, itemOf(st, 1).UpdatedAt)
	})
}
