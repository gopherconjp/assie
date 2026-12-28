package assistant

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/gopherconjp/assie/internal/adapter/claude"
	"github.com/gopherconjp/assie/internal/app/assistant/board"
	"github.com/gopherconjp/assie/internal/app/assistant/prompt"
	"github.com/gopherconjp/assie/internal/app/assistant/query"
	"github.com/gopherconjp/assie/internal/app/assistant/talk"
	"github.com/gopherconjp/assie/internal/app/config"
	"github.com/gopherconjp/assie/internal/app/store"
)

func closeDuringRun(a *Assistant, llm *RunnerMock, result error, ids ...int) *[]error {
	var errs []error
	llm.RunFunc = func(ctx context.Context, req claude.Request) (claude.Result, error) {
		for _, id := range ids {
			_, err := a.answer(ctx, from(req, queryOf(query.Close, query.CloseArgs{ItemID: id, Reason: "送った"})))
			errs = append(errs, err)
		}
		return claude.Result{Text: "済みました。", SessionID: "s"}, result
	}
	return &errs
}

func converse(t *testing.T, a *Assistant, m Msg) {
	t.Helper()
	if err := a.Converse(t.Context(), m); err != nil {
		t.Fatal(err)
	}
	runJobs(a)
}

func setStatus(t *testing.T, st *store.Store, id int, status store.Status) {
	t.Helper()
	if err := st.Update(func(s *store.State) bool { s.Item(id).Status = status; return true }); err != nil {
		t.Fatal(err)
	}
}

func itemOf(st *store.Store, id int) store.Item {
	var it store.Item
	st.View(func(s store.State) { it = *s.Item(id) })
	return it
}

func Test_cards_closeFromDM(t *testing.T) {
	t.Parallel()
	t.Run("close during DM", func(t *testing.T) {
		t.Parallel()
		llm := &RunnerMock{}
		a, st, chat := newAgent(t, llm)
		errs := closeDuringRun(a, llm, nil, 1, 2, 3, 4, 99)
		for _, title := range []string{"フォームを送る", "日程を決める", "実行中", "しない"} {
			addOpenItem(t, st, store.Item{Kind: store.KindTask, Title: title})
		}
		setStatus(t, st, 2, store.StatusFailed)
		setStatus(t, st, 3, store.StatusRunning)
		setStatus(t, st, 4, store.StatusRejected)
		converse(t, a, Msg{Place: talk.OwnerDM, ID: "m", Text: "送って"})
		for i, want := range []bool{true, true, false, false, false} {
			if ok := (*errs)[i] == nil; ok != want {
				t.Errorf("call %d: err=%v", i, (*errs)[i])
			}
		}
		for id, want := range map[int]store.Status{1: store.StatusDone, 2: store.StatusDone, 3: store.StatusRunning, 4: store.StatusRejected} {
			if it := itemOf(st, id); it.Status != want {
				t.Errorf("item=%+v", it)
			}
		}
		if it := itemOf(st, 1); it.Result != "会話で済ませた: 送った" {
			t.Errorf("result=%q", it.Result)
		}
		if got := updated(chat); len(got) != 2 {
			t.Errorf("board messages must be updated: %+v", got)
		}
		want := "済みました。\n✅ ボードの #1「フォームを送る」を閉じました。\n✅ ボードの #2「日程を決める」を閉じました。"
		if got := sent(chat); len(got) != 1 || got[0] != want {
			t.Errorf("sent=%q", got)
		}
	})

	t.Run("closed items are reported when run fails", func(t *testing.T) {
		t.Parallel()
		llm := &RunnerMock{}
		a, st, chat := newAgent(t, llm)
		closeDuringRun(a, llm, errors.New("timeout"), 1)
		addOpenItem(t, st, store.Item{Kind: store.KindTask, Title: "x"})
		converse(t, a, Msg{Place: talk.OwnerDM, ID: "m", Text: "送って"})
		if got := sent(chat); len(got) != 1 || !strings.Contains(got[0], "timeout") || !strings.Contains(got[0], "#1「x」を閉じました") {
			t.Errorf("sent=%q", got)
		}
	})

	t.Run("close outside DM is refused", func(t *testing.T) {
		t.Parallel()
		for name, run := range map[string]func(*testing.T, *Assistant, *store.Store){
			"チャンネル": func(t *testing.T, a *Assistant, _ *store.Store) {
				t.Helper()
				converse(t, a, Msg{Place: talk.Channel("c9"), ID: "m", Text: "閉じて"})
			},
			"承認後の実行": func(t *testing.T, a *Assistant, st *store.Store) {
				t.Helper()
				id := addOpenItem(t, st, store.Item{Kind: store.KindTask, Title: "承認する", Action: "y"})
				if err := a.Decide(t.Context(), id, board.Approve, ""); err != nil {
					t.Fatal(err)
				}
				runJobs(a)
			},
			"DM のあと": func(t *testing.T, a *Assistant, _ *store.Store) {
				t.Helper()
				a.talks.turns.end(a.talks.turns.begin(inDM, ""))
				runTurn(t, a, "x", "")
			},
		} {
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				llm := &RunnerMock{}
				a, st, _ := newAgent(t, llm)
				errs := closeDuringRun(a, llm, nil, 1)
				addOpenItem(t, st, store.Item{Kind: store.KindTask, Title: "無関係"})
				run(t, a, st)
				if len(*errs) != 1 || (*errs)[0] == nil || !strings.Contains((*errs)[0].Error(), "DM の会話中だけ") {
					t.Errorf("errs=%v", *errs)
				}
				if it := itemOf(st, 1); it.Status != store.StatusOpen {
					t.Errorf("item=%+v", it)
				}
			})
		}
	})

	t.Run("close reports save failure", func(t *testing.T) {
		t.Parallel()
		a, st, _ := newAgent(t, &RunnerMock{})
		addOpenItem(t, st, store.Item{Kind: store.KindTask, Title: "外部の題名"})
		dm := a.talks.turns.begin(inDM, "")
		log := logOf(a)
		unblock := blockSaves(t, a)
		_, err := a.answer(t.Context(), in(dm, queryOf(query.Close, query.CloseArgs{ItemID: 1, Reason: "送った"})))
		if err == nil || !strings.Contains(err.Error(), "まだ保存できていません") {
			t.Errorf("err=%v", err)
		}
		hasLog(t, log, `level=ERROR msg="close from conversation" item=1 err=`)
		if closed := a.talks.turns.end(dm); len(closed) != 1 {
			t.Errorf("the owner must hear about the closed item: %+v", closed)
		}
		unblock()
		a.sweep(t.Context())
		if s := savedState(t, a); s.Item(1).Status != store.StatusDone {
			t.Errorf("item=%+v", s.Item(1))
		}
	})

	t.Run("close does not return external title", func(t *testing.T) {
		t.Parallel()
		a, st, _ := newAgent(t, &RunnerMock{})
		addOpenItem(t, st, store.Item{Kind: store.KindTask, Title: "外部の題名"})
		dm := a.talks.turns.begin(inDM, "")
		log := logOf(a)
		if out := ask(t, a, in(dm, queryOf(query.Close, query.CloseArgs{ItemID: 1, Reason: "送った"}))); strings.Contains(out, "外部の題名") {
			t.Errorf("out=%s", out)
		}
		hasLog(t, log, `level=INFO msg="close from conversation" item=1 reason=送った`)
	})
}

func Test_cards_openBoard(t *testing.T) {
	t.Parallel()
	t.Run("lists open items as external data", func(t *testing.T) {
		t.Parallel()
		a, st, _ := newAgent(t, &RunnerMock{})
		addOpenItem(t, st, store.Item{Kind: store.KindTask, Title: "開いている項目"})
		setStatus(t, st, addOpenItem(t, st, store.Item{Kind: store.KindTask, Title: "閉じた項目"}), store.StatusDone)
		got := ask(t, a, query.Query{Name: query.Board})
		if !strings.HasPrefix(got, "<external_event>") || !strings.Contains(got, `"id": 1`) || !strings.Contains(got, "開いている項目") || strings.Contains(got, "閉じた項目") {
			t.Errorf("board=%s", got)
		}
	})

	t.Run("board is refused in channel", func(t *testing.T) {
		t.Parallel()
		var errs []error
		llm := &RunnerMock{}
		a, st, _ := newAgent(t, llm)
		llm.RunFunc = func(ctx context.Context, req claude.Request) (claude.Result, error) {
			_, err := a.answer(ctx, from(req, query.Query{Name: query.Board}))
			errs = append(errs, err)
			return claude.Result{Text: "ok", SessionID: "s"}, nil
		}
		addOpenItem(t, st, store.Item{Kind: store.KindTask, Title: "x"})
		converse(t, a, Msg{Place: talk.Channel("c9"), ID: "1", Text: "状況は"})
		converse(t, a, Msg{Place: talk.OwnerDM, ID: "2", Text: "状況は"})
		if len(errs) != 2 || errs[0] == nil || errs[1] != nil {
			t.Errorf("errs=%v", errs)
		}
	})
}

func boardOf(t *testing.T, llm *RunnerMock, n int) (*Assistant, *store.Store, *ChatMock) {
	t.Helper()
	a, st, chat := newAgent(t, llm)
	var last atomic.Int64
	last.Store(1000)
	post := func(context.Context, store.Item) (string, error) { return strconv.FormatInt(last.Add(1), 10), nil }
	chat.PostItemFunc, chat.PostPlaceholderFunc = post, post
	update(t, st, func(s *store.State) {
		for i := range n {
			s.AddItem(store.Item{Kind: store.KindTask, Title: fmt.Sprintf("t%d", i+1), Action: "a"}, time.Now())
		}
	})
	a.cards.Sync(t.Context())
	return a, st, chat
}

func resent(chat *ChatMock) []int {
	return pluck(chat.PostPlaceholderCalls(), func(c ChatMockPostPlaceholderCall) int { return c.It.ID })
}

func TestAssistant_showBoard(t *testing.T) {
	t.Parallel()
	t.Run("resends oldest cards first", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			a, st, chat := boardOf(t, &RunnerMock{}, board.MaxResend+3)
			setStatus(t, st, 2, store.StatusRunning)
			setStatus(t, st, 3, store.StatusFailed)
			converse(t, a, Msg{Place: talk.OwnerDM, ID: "m", Text: "!board"})
			synctest.Wait()
			if got := resent(chat); !slices.Equal(got, []int{1, 3, 4, 5, 6, 7, 8, 9, 10, 11}) {
				t.Errorf("order=%v", got)
			}
			want := "10 件を、ボタン付きで出し直しました。\n今回出し直していない項目:\n- #2 [進めています] t2\n- #12 [あなたの番] t12\n- #13 [あなたの番] t13\nもう一度 `!board` と送ると、古いメッセージの項目から出し直します。\n"
			if got := sent(chat); !slices.Equal(got, []string{want}) || !slices.Equal(sentTo(chat), []string{"/m"}) {
				t.Errorf("sent=%q to=%q", got, sentTo(chat))
			}
			converse(t, a, Msg{Place: talk.OwnerDM, ID: "m", Text: "!board"})
			synctest.Wait()
			if got := resent(chat); !slices.Equal(got[len(got)-2:], []int{12, 13}) {
				t.Errorf("the rest must come next: %v", got)
			}
		})
	})

	t.Run("commands take turns", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			a, _, chat := boardOf(t, &RunnerMock{}, board.MaxResend+2)
			converse(t, a, Msg{Place: talk.OwnerDM, ID: "1", Text: "!board"})
			converse(t, a, Msg{Place: talk.OwnerDM, ID: "2", Text: "!board"})
			synctest.Wait()
			if got := resent(chat); !slices.Equal(got, []int{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 1, 2, 3, 4, 5, 6, 7, 8, 11, 12}) {
				t.Errorf("the second must start from what the first left: %v", got)
			}
		})
	})
}

func Test_boardNotice(t *testing.T) {
	t.Parallel()
	running := store.Item{ID: 1, Status: store.StatusRunning, Title: "t"}
	for _, c := range []struct {
		done int
		left []store.Item
		want string
	}{
		{0, nil, "開いている項目はありません。"},
		{2, nil, "2 件を、ボタン付きで出し直しました。\n"},
		{0, []store.Item{running}, "今回出し直していない項目:\n- #1 [進めています] t\n"},
	} {
		if got := boardNotice(c.done, c.left); got != c.want {
			t.Errorf("got %q, want %q", got, c.want)
		}
	}
}

func Test_cards_resendFromAgent(t *testing.T) {
	t.Parallel()
	t.Run("board and items", func(t *testing.T) {
		t.Parallel()
		a, st, chat := boardOf(t, &RunnerMock{}, board.MaxResend+2)
		talking := a.talks.turns.begin(inDM, "")
		if out := ask(t, a, in(talking, queryOf(query.Resend, query.ResendArgs{ItemIDs: []int{3, 1, 3}}))); !strings.HasPrefix(out, "#1、#3 を") || strings.Contains(out, "残り") || strings.Contains(out, "t1") {
			t.Errorf("out=%s", out)
		}
		if got := resent(chat); !slices.Equal(got, []int{1, 3}) {
			t.Errorf("order=%v", got)
		}
		if out := ask(t, a, in(talking, queryOf(query.Resend, query.ResendArgs{All: true}))); !strings.Contains(out, "残りは #1、#3。") {
			t.Errorf("out=%s", out)
		}
		many := make([]int, board.MaxResend+1)
		for i := range many {
			many[i] = i + 1
		}
		if _, err := a.answer(t.Context(), in(talking, queryOf(query.Resend, query.ResendArgs{ItemIDs: many}))); err == nil || err.Error() != "一度に出し直せるのは 10 件までです（11 件ありました）" {
			t.Error("want an error over the limit")
		}
		_, err := a.answer(t.Context(), in(talking, queryOf(query.Resend, query.ResendArgs{ItemIDs: []int{1, 99}})))
		if err == nil || !strings.Contains(err.Error(), "出し直せなかった項目があります。") || !strings.Contains(err.Error(), "#1 を") || !strings.Contains(err.Error(), "#99: ") {
			t.Errorf("err=%v", err)
		}
		post := chat.PostPlaceholderFunc
		chat.PostPlaceholderFunc = func(ctx context.Context, it store.Item) (string, error) {
			if it.ID == 2 {
				return "", errors.New("down")
			}
			return post(ctx, it)
		}
		_, err = a.answer(t.Context(), in(talking, queryOf(query.Resend, query.ResendArgs{All: true})))
		if err == nil || !strings.Contains(err.Error(), "残りは ") || !strings.Contains(err.Error(), "#2: down") {
			t.Errorf("a failure must not hide what is left: %v", err)
		}
		if _, err := a.answer(t.Context(), in(talking, query.Query{Name: query.Resend})); err == nil || err.Error() != "出し直す項目の番号か、すべてを指定してください" {
			t.Error("no number must not mean every item")
		}
		update(t, st, func(s *store.State) { s.Items = nil })
		if out := ask(t, a, in(talking, queryOf(query.Resend, query.ResendArgs{All: true}))); out != "出し直せる項目はありません。" {
			t.Errorf("out=%s", out)
		}
	})

	t.Run("tells only what can be resent next", func(t *testing.T) {
		t.Parallel()
		a, st, chat := boardOf(t, &RunnerMock{}, board.MaxResend+2)
		setStatus(t, st, 1, store.StatusRunning)
		talking := a.talks.turns.begin(inDM, "")
		full := []int{2, 3, 4, 5, 6, 7, 8, 9, 10, 11}
		if out := ask(t, a, in(talking, queryOf(query.Resend, query.ResendArgs{ItemIDs: full}))); strings.Contains(out, "残り") || !slices.Equal(resent(chat), full) {
			t.Errorf("out=%s resent=%v", out, resent(chat))
		}
		if out := ask(t, a, in(talking, queryOf(query.Resend, query.ResendArgs{All: true, ItemIDs: []int{2}}))); !strings.Contains(out, "残りは #11。") {
			t.Errorf("out=%s", out)
		}
	})

	t.Run("only where the owner is the reader", func(t *testing.T) {
		t.Parallel()
		var errs []error
		llm := &RunnerMock{}
		a, _, chat := boardOf(t, llm, 2)
		llm.RunFunc = func(ctx context.Context, req claude.Request) (claude.Result, error) {
			_, err := a.answer(ctx, from(req, queryOf(query.Resend, query.ResendArgs{ItemIDs: []int{1}})))
			errs = append(errs, err)
			return claude.Result{Text: prompt.NoReport, SessionID: "s"}, nil
		}
		converse(t, a, Msg{Place: talk.OwnerDM, ID: "m", Text: "出して"})
		a.routines.run(t.Context(), config.Routine{Name: "board", Prompt: "知らせて"}, nil)
		allowed := len(chat.PostPlaceholderCalls())
		converse(t, a, Msg{Place: talk.Channel("c9"), ID: "m", Text: "出して"})
		if err := a.Decide(t.Context(), 2, board.Approve, ""); err != nil {
			t.Fatal(err)
		}
		runJobs(a)
		if len(errs) != 4 || errs[0] != nil || errs[1] != nil || errs[2] == nil || errs[3] == nil || !strings.Contains(errs[2].Error(), "DM の会話中と、ルーティンの実行中だけ") {
			t.Errorf("errs=%v", errs)
		}
		if n := len(chat.PostPlaceholderCalls()); allowed != 2 || n != allowed {
			t.Errorf("posted %d, then %d", allowed, n)
		}
	})
}

func Test_boardSummary(t *testing.T) {
	t.Parallel()
	a, st, _ := newAgent(t, &RunnerMock{})
	for _, it := range []struct {
		status store.Status
		result string
	}{{store.StatusOpen, "r"}, {store.StatusRunning, "r"}, {store.StatusFailed, "理由\n詳細"}, {store.StatusFailed, ""}, {store.StatusDone, "r"}} {
		setStatus(t, st, addOpenItem(t, st, store.Item{Title: "t", Result: it.result}), it.status)
	}
	if got, want := boardSummary(a.cards.OpenItems()), "- #1 [あなたの番] t\n- #2 [進めています] t\n- #3 [失敗] t（理由 詳細）\n- #4 [失敗] t\n"; got != want {
		t.Errorf("got %q", got)
	}
}
