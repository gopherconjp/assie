package assistant

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/gopherconjp/assie/internal/adapter/claude"
	"github.com/gopherconjp/assie/internal/app/assistant/query"
	"github.com/gopherconjp/assie/internal/app/assistant/talk"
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
				if err := a.Decide(t.Context(), id, ActionApprove, ""); err != nil {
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
