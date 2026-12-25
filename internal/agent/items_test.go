package agent

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/gopherconjp/assie/internal/claude"
	"github.com/gopherconjp/assie/internal/config"
	"github.com/gopherconjp/assie/internal/prompt"
	"github.com/gopherconjp/assie/internal/store"
)

func readNotes(t *testing.T, a *Agent) string {
	t.Helper()
	b, err := os.ReadFile(a.notes.Path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	return string(b)
}

func TestApplyUpdatesOpenItem(t *testing.T) {
	a, st, chat := newAgent(t, &RunnerMock{})
	id := addOpenItem(t, st, store.Item{Title: "旧", Detail: "旧詳細", Links: []string{"l1"}})
	a.apply(t.Context(), []prompt.Op{{Op: prompt.OpUpdate, ItemID: id, Links: []string{"l1", " l2 ", " "}}})
	if it := itemOf(st, id); it.Title != "旧" || it.Detail != "旧詳細" || !slices.Equal(it.Links, []string{"l1", "l2"}) {
		t.Errorf("empty fields must keep the old values: %+v", it)
	}
	a.apply(t.Context(), []prompt.Op{{Op: prompt.OpUpdate, ItemID: id, Title: "新", Detail: "新詳細"}})
	if it := itemOf(st, id); it.Title != "新" || it.Detail != "新詳細" || it.Status != store.StatusOpen {
		t.Errorf("item=%+v", it)
	}
	if n := len(updated(chat)); n != 2 {
		t.Errorf("updated %d times", n)
	}
}

func TestApplyRespectsStatus(t *testing.T) {
	cases := []struct {
		status        store.Status
		update, close bool
	}{
		{store.StatusOpen, true, true},
		{store.StatusFailed, true, false},
		{store.StatusRunning, false, false},
		{store.StatusDone, false, false},
		{store.StatusRejected, false, false},
	}
	for _, c := range cases {
		a, st, _ := newAgent(t, &RunnerMock{})
		id := addOpenItem(t, st, store.Item{Title: "旧"})
		setStatus(t, st, id, c.status)
		a.apply(t.Context(), []prompt.Op{{Op: prompt.OpUpdate, ItemID: id, Title: "新"}, {Op: "unknown", ItemID: id}})
		if got := itemOf(st, id).Title == "新"; got != c.update {
			t.Errorf("%s: updated=%v", c.status, got)
		}
		a.apply(t.Context(), []prompt.Op{{Op: prompt.OpClose, ItemID: id, Reason: "済んだ"}})
		it := itemOf(st, id)
		if got := it.Result == "自動で閉じた: 済んだ" && it.Status == store.StatusDone; got != c.close {
			t.Errorf("%s: %+v", c.status, it)
		}
	}
}

func TestApplyLogsUnknownOp(t *testing.T) {
	a, st, chat := newAgent(t, &RunnerMock{})
	var out bytes.Buffer
	a.log = slog.New(slog.NewTextHandler(&out, nil))
	id := addOpenItem(t, st, store.Item{Title: "旧"})
	a.apply(t.Context(), []prompt.Op{{Op: "merge", ItemID: id, Title: "新"}})
	if log := out.String(); !strings.Contains(log, "level=WARN") || !strings.Contains(log, "op=merge") || !strings.Contains(log, fmt.Sprintf("item=%d", id)) {
		t.Errorf("log=%q", log)
	}
	if it := itemOf(st, id); it.Title != "旧" || it.Status != store.StatusOpen || len(updated(chat)) != 0 {
		t.Errorf("unknown op must not change the item: %+v", it)
	}
}

func TestApplyAddsWithKnownKind(t *testing.T) {
	a, st, _ := newAgent(t, &RunnerMock{})
	for _, kind := range []store.Kind{"task", "decide", "info", "other"} {
		a.apply(t.Context(), []prompt.Op{{Op: prompt.OpAdd, Kind: kind, Title: "t", Detail: "d", Action: "a", Links: []string{"l", "l"}}})
	}
	want := []store.Kind{store.KindTask, store.KindDecide, store.KindInfo, store.KindInfo}
	for i, k := range want {
		it := itemOf(st, i+1)
		if it.Kind != k || it.Title != "t" || it.Detail != "d" || it.Action != "a" || !slices.Equal(it.Links, []string{"l"}) {
			t.Errorf("item=%+v", it)
		}
	}
}

func TestApplyFixesWhatTaskRuns(t *testing.T) {
	a, st, _ := newAgent(t, &RunnerMock{})
	for i, c := range []struct {
		kind         store.Kind
		action, want string
	}{
		{"task", " 作る\n", "作る"}, {"task", " \n", "旧"}, {"decide", " \n", ""},
	} {
		a.apply(t.Context(), []prompt.Op{{Op: prompt.OpAdd, Kind: c.kind, Title: "旧", Action: c.action}, {Op: prompt.OpUpdate, ItemID: i + 1, Title: "新"}})
		if it := itemOf(st, i+1); it.Action != c.want || it.Title != "新" {
			t.Errorf("%s %q: %+v", c.kind, c.action, it)
		}
	}
}

func TestApproveFillsActionOfOlderTask(t *testing.T) {
	llm := &RunnerMock{RunFunc: func(context.Context, claude.Request) (claude.Result, error) { return claude.Result{Text: "済"}, nil }}
	a, st, _ := newAgent(t, llm)
	id := addOpenItem(t, st, store.Item{Kind: store.KindTask, Title: "名札を発注する"})
	if err := a.Decide(t.Context(), id, ActionApprove, ""); err != nil {
		t.Fatal(err)
	}
	runJobs(a)
	if it := itemOf(st, id); it.Action != "名札を発注する" {
		t.Errorf("item=%+v", it)
	}
	if p := reqs(llm)[0].Prompt; !strings.Contains(p, "\n\n\"名札を発注する\"\n\n") {
		t.Errorf("prompt=%s", p)
	}
}

func TestDecide(t *testing.T) {
	cases := []struct {
		name   string
		it     store.Item
		act    Action
		reason string
		status store.Status
		result string
		note   string
	}{
		{"task runs", store.Item{Kind: store.KindTask}, ActionApprove, "", store.StatusRunning, "", "→ する"},
		{"decision with action runs", store.Item{Kind: store.KindDecide, Action: "a"}, ActionApprove, "", store.StatusRunning, "", "→ する"},
		{"decision without action is done", store.Item{Kind: store.KindDecide}, ActionApprove, "", store.StatusDone, "承認", "→ する"},
		{"reject", store.Item{Kind: store.KindTask}, ActionReject, "", store.StatusRejected, "しない", "→ しない\n"},
		{"reject with reason", store.Item{Kind: store.KindTask}, ActionReject, "不要", store.StatusRejected, "しない: 不要", "→ しない: 不要"},
		{"ack leaves no note", store.Item{Kind: store.KindInfo}, ActionAck, "", store.StatusDone, "既読", ""},
		{"dismiss", store.Item{Kind: store.KindInfo}, ActionDismiss, "", store.StatusRejected, "不要", "→ 不要"},
	}
	for _, c := range cases {
		a, st, _ := newAgent(t, &RunnerMock{})
		id := addOpenItem(t, st, c.it)
		if err := a.Decide(t.Context(), id, c.act, c.reason); err != nil {
			t.Errorf("%s: %v", c.name, err)
		}
		if it := itemOf(st, id); it.Status != c.status || it.Result != c.result {
			t.Errorf("%s: %+v", c.name, it)
		}
		notes := readNotes(t, a)
		if !strings.Contains(notes, c.note) || (c.note == "") != (notes == "") {
			t.Errorf("%s: notes=%q", c.name, notes)
		}
		if queued := len(a.jobs) == 1; queued != (c.status == store.StatusRunning) {
			t.Errorf("%s: queued=%v", c.name, queued)
		}
	}
}

func TestDecideRefusesUnknown(t *testing.T) {
	a, st, _ := newAgent(t, &RunnerMock{})
	id := addOpenItem(t, st, store.Item{})
	if err := a.Decide(t.Context(), id, "other", ""); err == nil || itemOf(st, id).Status != store.StatusOpen {
		t.Errorf("unknown action: %v", err)
	}
	if err := a.Decide(t.Context(), 99, ActionAck, ""); err == nil {
		t.Error("unknown item")
	}
}

func TestFailedExecutionCanBeRetried(t *testing.T) {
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
		if err := a.Decide(t.Context(), id, ActionApprove, ""); err != nil {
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
}

func TestSyncItemsPostsOnlyWhatChanged(t *testing.T) {
	a, st, chat := newAgent(t, &RunnerMock{})
	fail := true
	chat.PostItemFunc = func(_ context.Context, it store.Item) (string, error) {
		if fail && it.ID == 1 {
			return "", errors.New("down")
		}
		return "posted", nil
	}
	update(t, st, func(s *store.State) {
		s.AddItem(store.Item{Title: "a"}, a.now())
		s.AddItem(store.Item{Title: "b"}, a.now())
		s.AddItem(store.Item{Title: "closed before posting"}, a.now()).Status = store.StatusDone
	})
	a.syncItems(t.Context())
	if itemOf(st, 1).MessageID != "" || itemOf(st, 2).MessageID != "posted" {
		t.Errorf("one failure must not stop the others: %+v %+v", itemOf(st, 1), itemOf(st, 2))
	}
	fail = false
	a.syncItems(t.Context())
	a.syncItems(t.Context())
	if got := pluck(posted(chat), func(it store.Item) int { return it.ID }); !slices.Equal(got, []int{1, 2, 1}) {
		t.Errorf("posted=%v", got)
	}
	if n := len(updated(chat)); n != 0 {
		t.Errorf("updated %d times", n)
	}
}

func TestExpireBoundaryAndStatus(t *testing.T) {
	a, st, _ := newAgent(t, &RunnerMock{})
	created := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	update(t, st, func(s *store.State) {
		s.AddItem(store.Item{Kind: store.KindTask, Title: "open"}, created)
		s.AddItem(store.Item{Title: "failed"}, created).Status = store.StatusFailed
	})
	now := created.Add(a.cfg.Board.ExpireAfter - 1)
	a.now = func() time.Time { return now }
	a.expireOpen()
	if it := itemOf(st, 1); it.Status != store.StatusOpen || readNotes(t, a) != "" {
		t.Errorf("expired early: %+v", it)
	}
	now = now.Add(1)
	a.expireOpen()
	if it := itemOf(st, 1); it.Status != store.StatusRejected || !it.UpdatedAt.Equal(now) {
		t.Errorf("item=%+v", it)
	}
	if it := itemOf(st, 2); it.Status != store.StatusFailed {
		t.Errorf("only open items expire: %+v", it)
	}
}

func TestRecoverRunningTouchesOnlyRunning(t *testing.T) {
	a, st, _ := newAgent(t, &RunnerMock{})
	running, open := addOpenItem(t, st, store.Item{}), addOpenItem(t, st, store.Item{})
	setStatus(t, st, running, store.StatusRunning)
	before := itemOf(st, running).UpdatedAt
	a.now = func() time.Time { return before.Add(time.Hour) }
	if err := a.Recover(); err != nil {
		t.Fatal(err)
	}
	if it := itemOf(st, running); it.Result != "実行の途中で止まりました" || !it.UpdatedAt.Equal(before.Add(time.Hour)) {
		t.Errorf("item=%+v", it)
	}
	if it := itemOf(st, open); it.Status != store.StatusOpen || it.Result != "" {
		t.Errorf("item=%+v", it)
	}
}

func TestBoardForShowsRecentlyClosedOnRequest(t *testing.T) {
	now := time.Date(2026, 12, 22, 0, 0, 0, 0, time.UTC)
	s := store.State{Items: []store.Item{
		{ID: 1, Status: store.StatusOpen},
		{ID: 2, Status: store.StatusDone, UpdatedAt: now.Add(-recentClosed)},
		{ID: 3, Status: store.StatusDone, UpdatedAt: now.Add(-recentClosed - 1)},
	}}
	id := func(it store.Item) int { return it.ID }
	if got := pluck(boardFor(s, now, false), id); !slices.Equal(got, []int{1}) {
		t.Errorf("open=%v", got)
	}
	if got := pluck(boardFor(s, now, true), id); !slices.Equal(got, []int{1, 2}) {
		t.Errorf("recent=%v", got)
	}
}

func TestBoardSummary(t *testing.T) {
	a, st, _ := newAgent(t, &RunnerMock{})
	for _, it := range []struct {
		status store.Status
		result string
	}{{store.StatusOpen, "r"}, {store.StatusRunning, "r"}, {store.StatusFailed, "理由\n詳細"}, {store.StatusFailed, ""}, {store.StatusDone, "r"}} {
		setStatus(t, st, addOpenItem(t, st, store.Item{Title: "t", Result: it.result}), it.status)
	}
	if got, want := boardSummary(a.openItems()), "- #1 [あなたの番] t\n- #2 [進めています] t\n- #3 [失敗] t（理由 詳細）\n- #4 [失敗] t\n"; got != want {
		t.Errorf("got %q", got)
	}
}

func TestOwnerTextsOverrideDefaults(t *testing.T) {
	a, _, _ := newAgent(t, &RunnerMock{})
	if a.purpose() != prompt.DefaultPurpose || a.principles() != prompt.DefaultPrinciples {
		t.Error("want defaults")
	}
	a.cfg.Purpose = " \n"
	writeFile(t, a.principlesPath, " \n")
	if a.purpose() != prompt.DefaultPurpose || a.principles() != prompt.DefaultPrinciples {
		t.Error("blank must fall back to defaults")
	}
	a.cfg.Purpose = "目的"
	writeFile(t, a.principlesPath, "原則")
	if a.purpose() != "目的" || a.principles() != "原則" {
		t.Errorf("purpose=%q principles=%q", a.purpose(), a.principles())
	}
}

func TestRoutineReports(t *testing.T) {
	cases := []struct {
		text string
		err  error
		want []string
	}{
		{" 2 件あります\n", nil, []string{"【mail】\n2 件あります"}},
		{"\n", nil, nil},
		{" " + prompt.NoReport + "\n", nil, nil},
		{"確認し終えた。まだ書いていない\n\n" + prompt.NoReport + " \n\n", nil, nil},
		{prompt.NoReport + "\n確認し終えた\n" + prompt.NoReport, nil, nil},
		{"前回は " + prompt.NoReport + " と返した", nil, []string{"【mail】\n前回は " + prompt.NoReport + " と返した"}},
		{"2 件あります\n前回は " + prompt.NoReport, nil, []string{"【mail】\n2 件あります\n前回は " + prompt.NoReport}},
		{prompt.NoReport + "\n\n2 件あります\n  - a", nil, []string{"【mail】\n2 件あります\n  - a"}},
		{"2 件あります\r\n" + prompt.NoReport + "\r\n- a", nil, []string{"【mail】\n2 件あります\r\n- a"}},
		{"", errors.New("timeout"), []string{"【mail】\n実行に失敗しました: timeout"}},
		{prompt.NoReport, errors.New("timeout\n" + prompt.NoReport), []string{"【mail】\n実行に失敗しました: timeout\n" + prompt.NoReport}},
	}
	for _, c := range cases {
		llm := replies(claude.Result{Text: c.text}, c.err)
		a, _, chat := newAgent(t, llm)
		a.runRoutine(t.Context(), config.Routine{Name: "mail", Prompt: "メールを見る"})
		if got := sent(chat); !slices.Equal(got, c.want) {
			t.Errorf("%q: sent=%q", c.text, got)
		}
		if p := reqs(llm)[0].Prompt; !strings.Contains(p, "「mail」") || !strings.Contains(p, "メールを見る") || !strings.Contains(p, prompt.NoReport) {
			t.Errorf("prompt=%q", p)
		}
	}
}

func TestRoutineLogsWhatItDidNotSend(t *testing.T) {
	for text, want := range map[string]string{
		"まだ決まっていない\n" + prompt.NoReport: "text=まだ決まっていない",
		prompt.NoReport: "",
	} {
		a, _, _ := newAgent(t, replies(claude.Result{Text: text}, nil))
		var log bytes.Buffer
		a.log = slog.New(slog.NewTextHandler(&log, nil))
		a.runRoutine(t.Context(), config.Routine{Name: "mail", Prompt: "メールを見る"})
		if got := log.String(); !strings.Contains(got, want) || strings.Contains(got, "routine not reported") != (want != "") {
			t.Errorf("%q: log=%q", text, got)
		}
	}
}

func TestRunAgentRequest(t *testing.T) {
	var deadline time.Time
	llm := &RunnerMock{RunFunc: func(ctx context.Context, _ claude.Request) (claude.Result, error) {
		deadline, _ = ctx.Deadline()
		return claude.Result{}, nil
	}}
	a, _, _ := newAgent(t, llm)
	a.self = "/opt/assie"
	a.cfg.Claude.AskPermission = new(false)
	a.permissions.mode = "plan"
	if _, err := a.runAgent(t.Context(), "依頼", "s1"); err != nil {
		t.Fatal(err)
	}
	req := reqs(llm)[0]
	if req.Prompt != "依頼" || req.Resume != "s1" || !req.Persist || req.Dir != a.cfg.Claude.Workdir || req.PermissionMode != "plan" {
		t.Errorf("req=%+v", req)
	}
	if want := []string{"Edit(/" + a.cfg.StateDir + "/state.json*)", "Edit(/" + a.cfg.StateDir + "/notes.md*)", "Edit(/" + a.cfg.StateDir + "/routines.yaml*)"}; !slices.Equal(req.DisallowedTools, want) {
		t.Errorf("disallowed=%q", req.DisallowedTools)
	}
	if req.MCPConfig != "" || req.PermissionTool != "" {
		t.Errorf("must not ask when ask_permission is off: %+v", req)
	}
	if left := time.Until(deadline); left <= 0 || left > a.cfg.Claude.Timeout {
		t.Errorf("deadline in %v", left)
	}
	a.self, a.cfg.Claude.AskPermission = "", new(true)
	if _, err := a.runAgent(t.Context(), "依頼", ""); err != nil {
		t.Fatal(err)
	}
	if req := reqs(llm)[1]; req.PermissionTool != "" || req.AllowedTools != nil {
		t.Errorf("cannot ask without the binary: %+v", req)
	}
}

func TestCardIsUpdatedAfterTheClockMovedBack(t *testing.T) {
	m := newMachine(t)
	id := addOpenItem(t, m.st, store.Item{Kind: store.KindTask, Title: "t"})
	edit := func(title string) {
		m.changeItem(t.Context(), id, func(it *store.Item) bool { it.Title = title; return true })
	}
	edit("一")
	m.now = m.now.Add(-2 * time.Second)
	edit("二")
	if it := itemOf(m.st, id); !it.SyncedAt.Equal(m.now) {
		t.Errorf("item=%+v", it)
	}
}

func TestDecisionIsShownWhenStopped(t *testing.T) {
	ctx, a, st, _ := stoppedByPosts(t, &RunnerMock{})
	id := addOpenItem(t, st, store.Item{Kind: store.KindInfo, Title: "a"})
	if err := a.Decide(ctx, id, ActionAck, ""); err != nil {
		t.Fatal(err)
	}
	if it := itemOf(st, id); it.SyncedAt.Before(it.UpdatedAt) {
		t.Errorf("item=%+v", it)
	}
}

func TestItemIsPostedOnceWhenItsMessageCannotBeSaved(t *testing.T) {
	a, st, chat := newAgent(t, &RunnerMock{})
	update(t, st, func(s *store.State) { s.AddItem(store.Item{Title: "x"}, time.Now()) })
	blockSaves(t, a)
	a.syncItems(t.Context())
	a.syncItems(t.Context())
	if got := posted(chat); len(got) != 1 {
		t.Errorf("posted=%+v", got)
	}
}

func TestApprovedItemRunsWhenStateCannotBeSaved(t *testing.T) {
	llm := replies(claude.Result{Text: "済み"}, nil)
	a, st, chat := newAgent(t, llm)
	id := addOpenItem(t, st, store.Item{Kind: store.KindTask, Title: "x"})
	unblock := blockSaves(t, a)
	if err := a.Decide(t.Context(), id, ActionApprove, ""); err != nil {
		t.Error(err)
	}
	if err := a.Decide(t.Context(), id, ActionApprove, ""); err == nil {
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
}

func TestExpiredItemIsNotedOnceWhenStateCannotBeSaved(t *testing.T) {
	a, st, _ := newAgent(t, &RunnerMock{})
	addOpenItem(t, st, store.Item{Kind: store.KindTask, Title: "古い候補"})
	a.now = func() time.Time { return time.Now().Add(73 * time.Hour) }
	blockSaves(t, a)
	a.expireOpen()
	a.expireOpen()
	if notes := readNotes(t, a); strings.Count(notes, "「古い候補」→ 反応なし") != 1 {
		t.Errorf("notes=%q", notes)
	}
}
