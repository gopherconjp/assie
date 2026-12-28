package assistant

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/gopherconjp/assie/internal/adapter/claude"
	"github.com/gopherconjp/assie/internal/adapter/claude/prompt"
	"github.com/gopherconjp/assie/internal/app/store"
)

func readNotes(t *testing.T, a *Assistant) string {
	t.Helper()
	b, err := os.ReadFile(a.files.notes.Path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	return string(b)
}

func Test_cards_apply(t *testing.T) {
	t.Parallel()
	t.Run("updates open item", func(t *testing.T) {
		t.Parallel()
		a, st, chat := newAgent(t, &RunnerMock{})
		id := addOpenItem(t, st, store.Item{Title: "旧", Detail: "旧詳細", Links: []string{"l1"}})
		a.posts.cards.apply(t.Context(), []prompt.Op{{Op: prompt.OpUpdate, ItemID: id, Links: []string{"l1", " l2 ", " "}}})
		if it := itemOf(st, id); it.Title != "旧" || it.Detail != "旧詳細" || !slices.Equal(it.Links, []string{"l1", "l2"}) {
			t.Errorf("empty fields must keep the old values: %+v", it)
		}
		a.posts.cards.apply(t.Context(), []prompt.Op{{Op: prompt.OpUpdate, ItemID: id, Title: "新", Detail: "新詳細"}})
		if it := itemOf(st, id); it.Title != "新" || it.Detail != "新詳細" || it.Status != store.StatusOpen {
			t.Errorf("item=%+v", it)
		}
		if n := len(updated(chat)); n != 2 {
			t.Errorf("updated %d times", n)
		}
	})

	t.Run("respects status", func(t *testing.T) {
		t.Parallel()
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
			a.posts.cards.apply(t.Context(), []prompt.Op{{Op: prompt.OpUpdate, ItemID: id, Title: "新"}, {Op: "unknown", ItemID: id}})
			if got := itemOf(st, id).Title == "新"; got != c.update {
				t.Errorf("%s: updated=%v", c.status, got)
			}
			a.posts.cards.apply(t.Context(), []prompt.Op{{Op: prompt.OpClose, ItemID: id, Reason: "済んだ"}})
			it := itemOf(st, id)
			if got := it.Result == "自動で閉じた: 済んだ" && it.Status == store.StatusDone; got != c.close {
				t.Errorf("%s: %+v", c.status, it)
			}
		}
	})

	t.Run("logs unknown op", func(t *testing.T) {
		t.Parallel()
		a, st, chat := newAgent(t, &RunnerMock{})
		out := logOf(a)
		id := addOpenItem(t, st, store.Item{Title: "旧"})
		a.posts.cards.apply(t.Context(), []prompt.Op{{Op: "merge", ItemID: id, Title: "新"}})
		if log := out.String(); !strings.Contains(log, "level=WARN") || !strings.Contains(log, `msg="unknown op"`) || !strings.Contains(log, "op=merge") || !strings.Contains(log, fmt.Sprintf("item=%d", id)) {
			t.Errorf("log=%q", log)
		}
		if it := itemOf(st, id); it.Title != "旧" || it.Status != store.StatusOpen || len(updated(chat)) != 0 {
			t.Errorf("unknown op must not change the item: %+v", it)
		}
	})

	t.Run("adds with known kind", func(t *testing.T) {
		t.Parallel()
		a, st, _ := newAgent(t, &RunnerMock{})
		for _, kind := range []store.Kind{"task", "decide", "info", "other"} {
			a.posts.cards.apply(t.Context(), []prompt.Op{{Op: prompt.OpAdd, Kind: kind, Title: "t", Detail: "d", Action: "a", Links: []string{"l", "l"}}})
		}
		want := []store.Kind{store.KindTask, store.KindDecide, store.KindInfo, store.KindInfo}
		for i, k := range want {
			it := itemOf(st, i+1)
			if it.Kind != k || it.Title != "t" || it.Detail != "d" || it.Action != "a" || !slices.Equal(it.Links, []string{"l"}) {
				t.Errorf("item=%+v", it)
			}
		}
	})

	t.Run("fixes what task runs", func(t *testing.T) {
		t.Parallel()
		a, st, _ := newAgent(t, &RunnerMock{})
		for i, c := range []struct {
			kind         store.Kind
			action, want string
		}{
			{"task", " 作る\n", "作る"}, {"task", " \n", "旧"}, {"decide", " \n", ""},
		} {
			a.posts.cards.apply(t.Context(), []prompt.Op{{Op: prompt.OpAdd, Kind: c.kind, Title: "旧", Action: c.action}, {Op: prompt.OpUpdate, ItemID: i + 1, Title: "新"}})
			if it := itemOf(st, i+1); it.Action != c.want || it.Title != "新" {
				t.Errorf("%s %q: %+v", c.kind, c.action, it)
			}
		}
	})

	t.Run("shows hidden characters in what runs", func(t *testing.T) {
		t.Parallel()
		a, st, _ := newAgent(t, &RunnerMock{})
		for i, c := range []struct{ title, action, want string }{
			{"題", "消す\u202eあ\u26a0\ufe0f", `消す\u202eあ` + "\u26a0\ufe0f"}, {"題\u200b", "", `題\u200b`}, {"題", strings.Repeat("\u200b", store.MaxAction), strings.Repeat(`\u200b`, store.MaxAction)[:store.MaxAction-1] + "…"},
		} {
			a.posts.cards.apply(t.Context(), []prompt.Op{{Op: prompt.OpAdd, Kind: "task", Title: c.title, Action: c.action}})
			if it := itemOf(st, i+1); it.Action != c.want {
				t.Errorf("action=%q want %q", it.Action, c.want)
			}
		}
	})

	t.Run("item fields clipped to shown length", func(t *testing.T) {
		t.Parallel()
		a, st, _ := newAgent(t, &RunnerMock{})
		long := strings.Repeat("あ", store.MaxAction+500)
		a.posts.cards.apply(context.Background(), []prompt.Op{{Op: prompt.OpAdd, Kind: "task", Title: long, Detail: long + long, Action: long}})
		var it store.Item
		st.View(func(s store.State) { it = s.Items[0] })
		for _, c := range []struct {
			field, got string
			want       int
		}{{"action", it.Action, store.MaxAction}, {"detail", it.Detail, store.MaxDetail}, {"title", it.Title, store.MaxTitle}} {
			if n := len([]rune(c.got)); n != c.want {
				t.Errorf("%s length %d, want %d", c.field, n, c.want)
			}
		}
	})
}

func TestAssistant_Decide(t *testing.T) {
	t.Parallel()
	t.Run("actions", func(t *testing.T) {
		t.Parallel()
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
			if queued := waitingJobs(a) == 1; queued != (c.status == store.StatusRunning) {
				t.Errorf("%s: queued=%v", c.name, queued)
			}
		}
	})

	t.Run("tells that the approved work will not run when stopped meanwhile", func(t *testing.T) {
		t.Parallel()
		ctx, a, st, _ := stoppedByPosts(t, &RunnerMock{})
		id := addOpenItem(t, st, store.Item{Kind: store.KindTask})
		if err := a.Decide(ctx, id, ActionApprove, ""); err == nil || err.Error() != "shutting down" || itemOf(st, id).Status != store.StatusRunning || waitingJobs(a) != 0 {
			t.Errorf("err=%v status=%s queued=%d", err, itemOf(st, id).Status, waitingJobs(a))
		}
	})

	t.Run("refuses unknown", func(t *testing.T) {
		t.Parallel()
		a, st, _ := newAgent(t, &RunnerMock{})
		id := addOpenItem(t, st, store.Item{})
		if err := a.Decide(t.Context(), id, "other", ""); err == nil || err.Error() != "item 1 is not open" || itemOf(st, id).Status != store.StatusOpen {
			t.Errorf("unknown action: %v", err)
		}
		if err := a.Decide(t.Context(), 99, ActionAck, ""); err == nil {
			t.Error("unknown item")
		}
	})

	t.Run("refused after shutdown", func(t *testing.T) {
		t.Parallel()
		a, st, _ := newAgent(t, &RunnerMock{})
		id := addOpenItem(t, st, store.Item{Kind: store.KindTask, Title: "x", Action: "y"})
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		if err := a.Decide(ctx, id, ActionApprove, ""); err == nil {
			t.Fatal("want error")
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
		if err := a.Decide(t.Context(), id, ActionApprove, ""); err != nil {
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
		if err := a.Decide(context.Background(), id, ActionApprove, ""); err != nil {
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
		if err := a.Decide(context.Background(), id, ActionApprove, ""); err == nil {
			t.Error("approved a closed item twice")
		}
		notes, err := os.ReadFile(filepath.Join(a.cfg.StateDir, "notes.md"))
		if err != nil || !strings.Contains(string(notes), "「フォームを共有」→ する") {
			t.Errorf("notes=%q err=%v", notes, err)
		}
	})

	t.Run("reject with reason notes", func(t *testing.T) {
		t.Parallel()
		a, st, _ := newAgent(t, &RunnerMock{})
		id := addOpenItem(t, st, store.Item{Kind: store.KindTask, Title: "設定を変える"})
		if err := a.Decide(context.Background(), id, ActionReject, "個人の設定だけ"); err != nil {
			t.Fatal(err)
		}
		notes, err := os.ReadFile(filepath.Join(a.cfg.StateDir, "notes.md"))
		if err != nil || !strings.Contains(string(notes), "しない: 個人の設定だけ") {
			t.Errorf("notes=%q err=%v", notes, err)
		}
	})

	t.Run("approve fills action of older task", func(t *testing.T) {
		t.Parallel()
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
		if req := reqs(llm)[0]; req.Resume != "" {
			t.Errorf("resumed %q", req.Resume)
		}
		if p := reqs(llm)[0].Prompt; !strings.Contains(p, "\n\n\"名札を発注する\"\n\n") {
			t.Errorf("prompt=%s", p)
		}
	})

	t.Run("approve keeps action the owner saw", func(t *testing.T) {
		t.Parallel()
		llm := &RunnerMock{RunFunc: func(context.Context, claude.Request) (claude.Result, error) { return claude.Result{Text: "済"}, nil }}
		a, st, _ := newAgent(t, llm)
		seen := strings.Repeat("\u200b", 500) + "消さない"
		id := addOpenItem(t, st, store.Item{Kind: store.KindTask, Title: "題", Action: seen})
		if err := a.Decide(t.Context(), id, ActionApprove, ""); err != nil {
			t.Fatal(err)
		}
		runJobs(a)
		if it := itemOf(st, id); it.Action != seen {
			t.Errorf("action=%q", it.Action)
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
	})

	t.Run("decision is shown when stopped", func(t *testing.T) {
		t.Parallel()
		ctx, a, st, _ := stoppedByPosts(t, &RunnerMock{})
		id := addOpenItem(t, st, store.Item{Kind: store.KindInfo, Title: "a"})
		if err := a.Decide(ctx, id, ActionAck, ""); err != nil {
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
	})
}

func Test_cards_syncItems(t *testing.T) {
	t.Parallel()
	t.Run("failure is logged", func(t *testing.T) {
		t.Parallel()
		a, st, _, dm := boardOf(t, &RunnerMock{}, 1)
		log := logOf(a)
		change := func() {
			t.Helper()
			update(t, st, func(s *store.State) { s.Item(1).UpdatedAt = time.Now() })
			a.posts.cards.syncItems(t.Context())
		}
		change()
		if log.Len() != 0 {
			t.Errorf("log=%s", log)
		}
		dm.fail = func(string, int) error { return errors.New("down") }
		change()
		hasLog(t, log, `level=ERROR msg="sync item message" id=1 err=down`)
	})

	t.Run("posts only what changed", func(t *testing.T) {
		t.Parallel()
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
		a.posts.cards.syncItems(t.Context())
		if itemOf(st, 1).MessageID != "" || itemOf(st, 2).MessageID != "posted" {
			t.Errorf("one failure must not stop the others: %+v %+v", itemOf(st, 1), itemOf(st, 2))
		}
		fail = false
		a.posts.cards.syncItems(t.Context())
		a.posts.cards.syncItems(t.Context())
		if got := pluck(posted(chat), func(it store.Item) int { return it.ID }); !slices.Equal(got, []int{1, 2, 1}) {
			t.Errorf("posted=%v", got)
		}
		if n := len(updated(chat)); n != 0 {
			t.Errorf("updated %d times", n)
		}
	})

	t.Run("retries failed edit", func(t *testing.T) {
		t.Parallel()
		a, st, chat := newAgent(t, &RunnerMock{})
		id := addOpenItem(t, st, store.Item{Kind: store.KindInfo, Title: "お知らせ"})
		var ok []store.Item
		down := true
		chat.UpdateItemFunc = func(_ context.Context, it store.Item) error {
			if down {
				return errors.New("discord is down")
			}
			ok = append(ok, it)
			return nil
		}
		if err := a.Decide(context.Background(), id, ActionAck, ""); err != nil {
			t.Fatal(err)
		}
		down = false
		a.posts.cards.syncItems(context.Background())
		a.posts.cards.syncItems(context.Background())
		if got := ok; len(got) != 1 || got[0].Status != store.StatusDone {
			t.Errorf("updated=%v", got)
		}
	})

	t.Run("item is posted once when its message cannot be saved", func(t *testing.T) {
		t.Parallel()
		a, st, chat := newAgent(t, &RunnerMock{})
		update(t, st, func(s *store.State) { s.AddItem(store.Item{Title: "x"}, time.Now()) })
		blockSaves(t, a)
		a.posts.cards.syncItems(t.Context())
		a.posts.cards.syncItems(t.Context())
		if got := posted(chat); len(got) != 1 {
			t.Errorf("posted=%+v", got)
		}
	})
}

func Test_cards_expireOpen(t *testing.T) {
	t.Parallel()
	t.Run("failure to save is logged", func(t *testing.T) {
		t.Parallel()
		a, st, _ := newAgent(t, &RunnerMock{})
		log := logOf(a)
		addOpenItem(t, st, store.Item{Kind: store.KindTask, Title: "候補"})
		a.posts.cards.expireOpen()
		if log.Len() != 0 {
			t.Errorf("log=%s", log)
		}
		a.now = func() time.Time { return time.Now().Add(73 * time.Hour) }
		blockSaves(t, a)
		a.posts.cards.expireOpen()
		hasLog(t, log, `level=ERROR msg="expire items" err=`)
	})

	t.Run("open items", func(t *testing.T) {
		t.Parallel()
		a, st, chat := newAgent(t, &RunnerMock{})
		a.cfg.Board.ExpireAfter = 72 * time.Hour
		old := addOpenItem(t, st, store.Item{Kind: store.KindTask, Title: "古い候補"})
		fresh := addOpenItem(t, st, store.Item{Kind: store.KindTask, Title: "新しい候補"})
		now := time.Now().Add(73 * time.Hour)
		if err := st.Update(func(s *store.State) bool { s.Item(fresh).CreatedAt = now; return true }); err != nil {
			t.Fatal(err)
		}
		a.now = func() time.Time { return now }
		a.posts.cards.expireOpen()
		a.posts.cards.syncItems(context.Background())
		st.View(func(s store.State) {
			if s.Item(old).Status != store.StatusRejected || s.Item(old).Result != "反応なし" || s.Item(fresh).Status != store.StatusOpen {
				t.Errorf("items=%+v", s.Items)
			}
		})
		if got := updated(chat); len(got) != 1 {
			t.Errorf("updated=%v", got)
		}
		notes, err := os.ReadFile(filepath.Join(a.cfg.StateDir, "notes.md"))
		if err != nil || !strings.Contains(string(notes), "「古い候補」→ 反応なし") {
			t.Errorf("notes=%q err=%v", notes, err)
		}
	})

	t.Run("boundary and status", func(t *testing.T) {
		t.Parallel()
		a, st, _ := newAgent(t, &RunnerMock{})
		created := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
		update(t, st, func(s *store.State) {
			s.AddItem(store.Item{Kind: store.KindTask, Title: "open"}, created)
			s.AddItem(store.Item{Title: "failed"}, created).Status = store.StatusFailed
		})
		now := created.Add(a.cfg.Board.ExpireAfter - 1)
		a.now = func() time.Time { return now }
		a.posts.cards.expireOpen()
		if it := itemOf(st, 1); it.Status != store.StatusOpen || readNotes(t, a) != "" {
			t.Errorf("expired early: %+v", it)
		}
		now = now.Add(1)
		a.posts.cards.expireOpen()
		if it := itemOf(st, 1); it.Status != store.StatusRejected || !it.UpdatedAt.Equal(now) {
			t.Errorf("item=%+v", it)
		}
		if it := itemOf(st, 2); it.Status != store.StatusFailed {
			t.Errorf("only open items expire: %+v", it)
		}
	})

	t.Run("expired item is noted once when state cannot be saved", func(t *testing.T) {
		t.Parallel()
		a, st, _ := newAgent(t, &RunnerMock{})
		addOpenItem(t, st, store.Item{Kind: store.KindTask, Title: "古い候補"})
		a.now = func() time.Time { return time.Now().Add(73 * time.Hour) }
		blockSaves(t, a)
		a.posts.cards.expireOpen()
		a.posts.cards.expireOpen()
		if notes := readNotes(t, a); strings.Count(notes, "「古い候補」→ 反応なし") != 1 {
			t.Errorf("notes=%q", notes)
		}
	})
}

func Test_cards_recoverRunning(t *testing.T) {
	t.Parallel()
	a, st, _ := newAgent(t, &RunnerMock{})
	running, open := addOpenItem(t, st, store.Item{}), addOpenItem(t, st, store.Item{})
	setStatus(t, st, running, store.StatusRunning)
	before := itemOf(st, running).UpdatedAt
	a.now = func() time.Time { return before.Add(time.Hour) }
	if err := a.Recover(t.Context()); err != nil {
		t.Fatal(err)
	}
	if it := itemOf(st, running); it.Result != "実行の途中で止まりました" || !it.UpdatedAt.Equal(before.Add(time.Hour)) {
		t.Errorf("item=%+v", it)
	}
	if it := itemOf(st, open); it.Status != store.StatusOpen || it.Result != "" {
		t.Errorf("item=%+v", it)
	}
}

func Test_boardFor(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 22, 0, 0, 0, 0, time.UTC)
	s := store.State{Items: []store.Item{{ID: 1, Status: store.StatusOpen}, {ID: 2, Status: store.StatusDone, UpdatedAt: now.Add(-recentClosed)}, {ID: 3, Status: store.StatusDone, UpdatedAt: now.Add(-recentClosed - 1)}}}
	id := func(it store.Item) int { return it.ID }
	for _, c := range []struct {
		recent bool
		want   []int
	}{{false, []int{1}}, {true, []int{1, 2}}} {
		if got := pluck(boardFor(s, now, c.recent), id); !slices.Equal(got, c.want) {
			t.Errorf("recent=%v: %v want %v", c.recent, got, c.want)
		}
	}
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
	if got, want := boardSummary(a.posts.cards.openItems()), "- #1 [あなたの番] t\n- #2 [進めています] t\n- #3 [失敗] t（理由 詳細）\n- #4 [失敗] t\n"; got != want {
		t.Errorf("got %q", got)
	}
}

func Test_cards_changeItem(t *testing.T) {
	t.Parallel()
	t.Run("only a change is synced", func(t *testing.T) {
		t.Parallel()
		a, st, chat := newAgent(t, &RunnerMock{})
		log := logOf(a)
		update(t, st, func(s *store.State) { s.AddItem(store.Item{Title: "x"}, time.Now()) })
		keep := func(*store.Item) bool { return false }
		if _, changed := a.posts.cards.changeItem(t.Context(), 1, keep); changed || len(posted(chat)) != 0 || log.Len() != 0 {
			t.Errorf("changed=%v posted=%v log=%s", changed, posted(chat), log)
		}
		blockSaves(t, a)
		a.posts.cards.changeItem(t.Context(), 1, func(it *store.Item) bool { it.Title = "y"; return true })
		hasLog(t, log, `level=ERROR msg="update item" id=1 err=`)
	})

	t.Run("card is updated after the clock moved back", func(t *testing.T) {
		t.Parallel()
		m := newMachine(t)
		id := addOpenItem(t, m.st, store.Item{Kind: store.KindTask, Title: "t"})
		edit := func(title string) {
			m.posts.cards.changeItem(t.Context(), id, func(it *store.Item) bool { it.Title = title; return true })
		}
		edit("一")
		m.now = m.now.Add(-2 * time.Second)
		edit("二")
		if it := itemOf(m.st, id); !it.SyncedAt.Equal(m.now) {
			t.Errorf("item=%+v", it)
		}
	})

	t.Run("saves the wall clock", func(t *testing.T) {
		t.Parallel()
		a, st, _ := newAgent(t, &RunnerMock{})
		a.posts.cards.addItem(prompt.Op{Kind: store.KindTask, Title: "t"})
		a.posts.cards.changeItem(t.Context(), 1, func(*store.Item) bool { return true })
		st.View(func(s store.State) { wallClock(t, s.Item(1).UpdatedAt) })
	})
}

func Test_cards_addItem(t *testing.T) {
	t.Parallel()
	a, st, _ := newAgent(t, &RunnerMock{})
	log := logOf(a)
	a.posts.cards.addItem(prompt.Op{Kind: store.KindTask, Title: "t"})
	st.View(func(s store.State) { wallClock(t, s.Item(1).CreatedAt) })
	if log.Len() != 0 {
		t.Errorf("log=%s", log)
	}
	blockSaves(t, a)
	a.posts.cards.addItem(prompt.Op{Kind: store.KindTask, Title: "t"})
	hasLog(t, log, `level=ERROR msg="add item" err=`)
}

func Test_cards_recordVerdict(t *testing.T) {
	t.Parallel()
	a, _, _ := newAgent(t, &RunnerMock{})
	log := logOf(a)
	it := store.Item{Kind: store.KindTask, Title: "会場"}
	a.posts.cards.recordVerdict(it, "する")
	if notes := readNotes(t, a); !strings.Contains(notes, "「会場」→ する") || log.Len() != 0 {
		t.Errorf("notes=%q log=%s", notes, log)
	}
	a.files.notes.Path = filepath.Join(a.files.notes.Path, "x")
	a.posts.cards.recordVerdict(it, "する")
	hasLog(t, log, "level=ERROR msg=note err=")
}

func Test_cards_syncItem(t *testing.T) {
	t.Parallel()
	a, st, chat, dm := boardOf(t, &RunnerMock{}, 1)
	log := logOf(a)
	update(t, st, func(s *store.State) { s.Item(1).OldMessageID = "9" })
	dm.fail = func(string, int) error { return errors.New("down") }
	if it, err := a.posts.cards.syncItem(t.Context(), itemOf(st, 1)); err != nil || it.OldMessageID != "9" || len(updated(chat)) != 0 {
		t.Errorf("item=%+v err=%v updated=%v", it, err, updated(chat))
	}
	hasLog(t, log, `level=ERROR msg="delete old item message" id=1 err=down`)
}
