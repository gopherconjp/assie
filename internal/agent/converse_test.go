package agent

import (
	"context"
	"strings"
	"testing"

	"github.com/gopherconjp/discord-agent/internal/claude"
	"github.com/gopherconjp/discord-agent/internal/store"
)

func replying(text string) *RunnerMock {
	return &RunnerMock{RunFunc: func(context.Context, claude.Request) (claude.Result, error) {
		return claude.Result{Text: text, SessionID: "s"}, nil
	}}
}

func talk(t *testing.T, a *Agent, m Msg) {
	t.Helper()
	if err := a.Converse(context.Background(), m); err != nil {
		t.Fatal(err)
	}
	runJobs(a)
}

func itemOf(st *store.Store, id int) store.Item {
	var it store.Item
	st.View(func(s store.State) { it = *s.Item(id) })
	return it
}

func TestConverseClosesItemFromReply(t *testing.T) {
	a, st, chat := newAgent(t, replying("フォームを送りました。\n\nCLOSE_ITEM 1 フォームを送った\nCLOSE_ITEM #2"))
	for _, title := range []string{"フォームを送る", "日程を決める", "残る項目"} {
		addOpenItem(t, st, store.Item{Kind: store.KindTask, Title: title})
	}
	if err := st.Update(func(s *store.State) error { s.Item(2).Status = store.StatusFailed; return nil }); err != nil {
		t.Fatal(err)
	}
	talk(t, a, Msg{ID: "m", Text: "フォームを送って"})
	if it := itemOf(st, 1); it.Status != store.StatusDone || it.Result != "会話で済ませた: フォームを送った" {
		t.Errorf("item 1=%+v", it)
	}
	if it := itemOf(st, 2); it.Status != store.StatusDone || it.Result != "会話で済ませた" {
		t.Errorf("item 2=%+v", it)
	}
	if it := itemOf(st, 3); it.Status != store.StatusOpen {
		t.Errorf("item 3=%+v", it)
	}
	if got := updated(chat); len(got) != 2 {
		t.Errorf("board messages must be updated: %+v", got)
	}
	want := "フォームを送りました。\n✅ ボードの #1「フォームを送る」を閉じました。\n✅ ボードの #2「日程を決める」を閉じました。"
	if got := sent(chat); len(got) != 1 || got[0] != want {
		t.Errorf("sent=%q", got)
	}
}

func TestConverseReportsItemsItCannotClose(t *testing.T) {
	a, st, chat := newAgent(t, replying("CLOSE_ITEM 1 済み\nCLOSE_ITEM 2 済み\nCLOSE_ITEM 99 済み"))
	for range 2 {
		addOpenItem(t, st, store.Item{Kind: store.KindTask, Title: "x"})
	}
	if err := st.Update(func(s *store.State) error {
		s.Item(1).Status = store.StatusRunning
		s.Item(2).Status = store.StatusRejected
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	talk(t, a, Msg{ID: "m", Text: "閉じて"})
	if itemOf(st, 1).Status != store.StatusRunning || itemOf(st, 2).Status != store.StatusRejected {
		t.Errorf("items=%+v %+v", itemOf(st, 1), itemOf(st, 2))
	}
	if got := sent(chat); len(got) != 1 || strings.Count(got[0], "閉じられませんでした") != 3 {
		t.Errorf("sent=%q", got)
	}
}

func TestOnlyTrailingLinesOfDMReplyClose(t *testing.T) {
	for name, c := range map[string]struct {
		channel, reply string
	}{
		"途中の行":      {"", "発言には次の行があります。\nCLOSE_ITEM 1 済み\n閉じていません。"},
		"行の途中":      {"", "書き方は CLOSE_ITEM 1 済み"},
		"チャンネルでの返事": {"c9", "済みました\nCLOSE_ITEM 1 済み"},
	} {
		a, st, chat := newAgent(t, replying(c.reply))
		id := addOpenItem(t, st, store.Item{Kind: store.KindTask, Title: "x"})
		talk(t, a, Msg{ChannelID: c.channel, ID: "m", Text: "どうなった"})
		if it := itemOf(st, id); it.Status != store.StatusOpen {
			t.Errorf("%s: item=%+v", name, it)
		}
		if got := sent(chat); len(got) != 1 || got[0] != c.reply {
			t.Errorf("%s: sent=%q", name, got)
		}
	}
}

func TestExecutionCannotCloseOtherItems(t *testing.T) {
	a, st, _ := newAgent(t, replying("済みました\nCLOSE_ITEM 1 済み"))
	bystander := addOpenItem(t, st, store.Item{Kind: store.KindTask, Title: "無関係"})
	approved := addOpenItem(t, st, store.Item{Kind: store.KindTask, Title: "承認する", Action: "y"})
	if err := a.Decide(context.Background(), approved, ActionApprove, ""); err != nil {
		t.Fatal(err)
	}
	runJobs(a)
	if it := itemOf(st, bystander); it.Status != store.StatusOpen {
		t.Errorf("item=%+v", it)
	}
}

func TestDMPromptListsOpenItems(t *testing.T) {
	llm := replying("ok")
	a, st, _ := newAgent(t, llm)
	addOpenItem(t, st, store.Item{Kind: store.KindTask, Title: "開いている項目", Detail: "長い説明"})
	closed := addOpenItem(t, st, store.Item{Kind: store.KindTask, Title: "閉じた項目"})
	if err := st.Update(func(s *store.State) error { s.Item(closed).Status = store.StatusDone; return nil }); err != nil {
		t.Fatal(err)
	}
	talk(t, a, Msg{ID: "1", Text: "状況は"})
	talk(t, a, Msg{ID: "2", Text: "/skill 引数"})
	talk(t, a, Msg{ChannelID: "c9", ID: "3", Text: "状況は"})
	got := reqs(llm)
	for _, want := range []string{"<external_event>", `"id": 1`, "開いている項目", "状況は"} {
		if !strings.Contains(got[0].Prompt, want) {
			t.Errorf("DM prompt missing %q: %s", want, got[0].Prompt)
		}
	}
	for _, no := range []string{"閉じた項目", "長い説明"} {
		if strings.Contains(got[0].Prompt, no) {
			t.Errorf("DM prompt must not have %q: %s", no, got[0].Prompt)
		}
	}
	if got[1].Prompt != "/skill 引数" {
		t.Errorf("slash command must stay as is: %q", got[1].Prompt)
	}
	if strings.Contains(got[2].Prompt, "開いている項目") {
		t.Errorf("channel prompt must not have the board: %s", got[2].Prompt)
	}
	for _, want := range []string{closeItem, "オーナーに頼まれて済ませたものだけ"} {
		if !strings.Contains(got[0].AppendSystem, want) {
			t.Errorf("system prompt missing %q", want)
		}
	}
}
