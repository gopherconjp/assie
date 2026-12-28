package board

//go:generate go tool mimic gen -o chat_mock_test.go -pkg board -skip-ensure . Chat

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/gopherconjp/assie/internal/adapter/claude/prompt"
	"github.com/gopherconjp/assie/internal/app/assistant/sharedfile"
	"github.com/gopherconjp/assie/internal/app/assistant/talk"
	"github.com/gopherconjp/assie/internal/app/store"
)

func newBoard(t *testing.T) (*Board, *store.Store, *ChatMock) {
	t.Helper()
	dir := t.TempDir()
	st, err := store.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	chat := &ChatMock{
		PostItemFunc:        func(_ context.Context, it store.Item) (string, error) { return "msg-" + it.Title, nil },
		UpdateItemFunc:      func(context.Context, store.Item) error { return nil },
		PostPlaceholderFunc: func(_ context.Context, it store.Item) (string, error) { return "msg-" + it.Title, nil },
		DeleteMessageFunc:   func(context.Context, talk.Place, string) error { return nil },
	}
	return &Board{
		ExpireAfter: 72 * time.Hour,
		Store:       st,
		Chat:        chat,
		Log:         slog.New(slog.DiscardHandler),
		Now:         func() time.Time { return time.Now().Round(0) },
		Notes:       &sharedfile.Notes{Path: filepath.Join(dir, "notes.md")},
	}, st, chat
}

func restart(t *testing.T, a *Board) (*Board, *store.Store) {
	t.Helper()
	st, err := store.Open(filepath.Dir(a.Notes.Path))
	if err != nil {
		t.Fatal(err)
	}
	b := &Board{ExpireAfter: a.ExpireAfter, Store: st, Chat: a.Chat, Log: a.Log, Now: a.Now, Notes: a.Notes}
	if err := b.RecoverRunning(); err != nil {
		t.Fatal(err)
	}
	return b, st
}

func logOf(a *Board) *bytes.Buffer {
	var out bytes.Buffer
	a.Log = slog.New(slog.NewTextHandler(&out, nil))
	return &out
}

func pluck[C, T any](calls []C, f func(C) T) []T {
	out := make([]T, len(calls))
	for i, c := range calls {
		out[i] = f(c)
	}
	return out
}

func posted(c *ChatMock) []store.Item {
	return pluck(c.PostItemCalls(), func(c ChatMockPostItemCall) store.Item { return c.It })
}

func updated(c *ChatMock) []store.Item {
	return pluck(c.UpdateItemCalls(), func(c ChatMockUpdateItemCall) store.Item { return c.It })
}

func update(t *testing.T, st *store.Store, fn func(*store.State)) {
	t.Helper()
	if err := st.Update(func(s *store.State) bool { fn(s); return true }); err != nil {
		t.Fatal(err)
	}
}

func hasLog(t *testing.T, out *bytes.Buffer, lines ...string) {
	t.Helper()
	for _, line := range lines {
		if !strings.Contains(out.String(), line) {
			t.Errorf("missing %q in %s", line, out)
		}
	}
}

func addOpenItem(t *testing.T, st *store.Store, it store.Item) int {
	t.Helper()
	var id int
	if err := st.Update(func(s *store.State) bool {
		p := s.AddItem(it, time.Now())
		p.MessageID, p.SyncedAt = "m1", p.UpdatedAt
		id = p.ID
		return true
	}); err != nil {
		t.Fatal(err)
	}
	return id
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

func blockSaves(t *testing.T, a *Board) (unblock func()) {
	t.Helper()
	blocker := filepath.Join(filepath.Dir(a.Notes.Path), "state.json.tmp")
	if err := os.Mkdir(blocker, 0o700); err != nil {
		t.Fatal(err)
	}
	return func() {
		t.Helper()
		if err := os.Remove(blocker); err != nil {
			t.Fatal(err)
		}
	}
}

func wrote(t *testing.T, a *Board, act func()) bool {
	t.Helper()
	path := filepath.Join(filepath.Dir(a.Notes.Path), "state.json")
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	act()
	_, err := os.Stat(path)
	return err == nil
}

func readNotes(t *testing.T, a *Board) string {
	t.Helper()
	b, err := os.ReadFile(a.Notes.Path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	return string(b)
}

func TestBoard_Apply(t *testing.T) {
	t.Parallel()
	t.Run("updates open item", func(t *testing.T) {
		t.Parallel()
		a, st, chat := newBoard(t)
		id := addOpenItem(t, st, store.Item{Title: "旧", Detail: "旧詳細", Links: []string{"l1"}})
		a.Apply(t.Context(), []prompt.Op{{Op: prompt.OpUpdate, ItemID: id, Links: []string{"l1", " l2 ", " "}}})
		if it := itemOf(st, id); it.Title != "旧" || it.Detail != "旧詳細" || !slices.Equal(it.Links, []string{"l1", "l2"}) {
			t.Errorf("empty fields must keep the old values: %+v", it)
		}
		a.Apply(t.Context(), []prompt.Op{{Op: prompt.OpUpdate, ItemID: id, Title: "新", Detail: "新詳細"}})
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
			a, st, _ := newBoard(t)
			id := addOpenItem(t, st, store.Item{Title: "旧"})
			setStatus(t, st, id, c.status)
			a.Apply(t.Context(), []prompt.Op{{Op: prompt.OpUpdate, ItemID: id, Title: "新"}, {Op: "unknown", ItemID: id}})
			if got := itemOf(st, id).Title == "新"; got != c.update {
				t.Errorf("%s: updated=%v", c.status, got)
			}
			a.Apply(t.Context(), []prompt.Op{{Op: prompt.OpClose, ItemID: id, Reason: "済んだ"}})
			it := itemOf(st, id)
			if got := it.Result == "自動で閉じた: 済んだ" && it.Status == store.StatusDone; got != c.close {
				t.Errorf("%s: %+v", c.status, it)
			}
		}
	})

	t.Run("shows what it changed", func(t *testing.T) {
		t.Parallel()
		a, st, chat := newBoard(t)
		a.Apply(t.Context(), []prompt.Op{{Op: prompt.OpAdd, Kind: store.KindInfo, Title: "t"}})
		if got := posted(chat); len(got) != 1 || itemOf(st, 1).MessageID != "msg-t" {
			t.Errorf("posted=%+v", got)
		}
		closing := []prompt.Op{{Op: prompt.OpClose, ItemID: 1, Reason: "済み"}}
		a.Apply(t.Context(), closing)
		before := itemOf(st, 1)
		if before.Result != "自動で閉じた: 済み" || len(updated(chat)) != 1 {
			t.Errorf("item=%+v updated=%v", before, updated(chat))
		}
		a.Apply(t.Context(), append(closing, prompt.Op{Op: prompt.OpUpdate, ItemID: 1, Title: "新"}))
		if after := itemOf(st, 1); !after.UpdatedAt.Equal(before.UpdatedAt) || len(updated(chat)) != 1 {
			t.Errorf("a closed item must stay as it is: %+v", after)
		}
	})

	t.Run("logs unknown op", func(t *testing.T) {
		t.Parallel()
		a, st, chat := newBoard(t)
		out := logOf(a)
		id := addOpenItem(t, st, store.Item{Title: "旧"})
		a.Apply(t.Context(), []prompt.Op{{Op: "merge", ItemID: id, Title: "新"}})
		if log := out.String(); !strings.Contains(log, "level=WARN") || !strings.Contains(log, `msg="unknown op"`) || !strings.Contains(log, "op=merge") || !strings.Contains(log, fmt.Sprintf("item=%d", id)) {
			t.Errorf("log=%q", log)
		}
		if it := itemOf(st, id); it.Title != "旧" || it.Status != store.StatusOpen || len(updated(chat)) != 0 {
			t.Errorf("unknown op must not change the item: %+v", it)
		}
	})

	t.Run("adds with known kind", func(t *testing.T) {
		t.Parallel()
		a, st, _ := newBoard(t)
		for _, kind := range []store.Kind{"task", "decide", "info", "other"} {
			a.Apply(t.Context(), []prompt.Op{{Op: prompt.OpAdd, Kind: kind, Title: "t", Detail: "d", Action: "a", Links: []string{"l", "l"}}})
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
		a, st, _ := newBoard(t)
		for i, c := range []struct {
			kind         store.Kind
			action, want string
		}{
			{"task", " 作る\n", "作る"}, {"task", " \n", "旧"}, {"decide", " \n", ""},
		} {
			a.Apply(t.Context(), []prompt.Op{{Op: prompt.OpAdd, Kind: c.kind, Title: "旧", Action: c.action}, {Op: prompt.OpUpdate, ItemID: i + 1, Title: "新"}})
			if it := itemOf(st, i+1); it.Action != c.want || it.Title != "新" {
				t.Errorf("%s %q: %+v", c.kind, c.action, it)
			}
		}
	})

	t.Run("shows hidden characters in what runs", func(t *testing.T) {
		t.Parallel()
		a, st, _ := newBoard(t)
		for i, c := range []struct{ title, action, want string }{
			{"題", "消す\u202eあ\u26a0\ufe0f", `消す\u202eあ` + "\u26a0\ufe0f"}, {"題\u200b", "", `題\u200b`}, {"題", strings.Repeat("\u200b", store.MaxAction), strings.Repeat(`\u200b`, store.MaxAction)[:store.MaxAction-1] + "…"},
		} {
			a.Apply(t.Context(), []prompt.Op{{Op: prompt.OpAdd, Kind: "task", Title: c.title, Action: c.action}})
			if it := itemOf(st, i+1); it.Action != c.want {
				t.Errorf("action=%q want %q", it.Action, c.want)
			}
		}
	})

	t.Run("item fields clipped to shown length", func(t *testing.T) {
		t.Parallel()
		a, st, _ := newBoard(t)
		long := strings.Repeat("あ", store.MaxAction+500)
		a.Apply(context.Background(), []prompt.Op{{Op: prompt.OpAdd, Kind: "task", Title: long, Detail: long + long, Action: long}})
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

func TestBoard_Decide(t *testing.T) {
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
			{"task runs", store.Item{Kind: store.KindTask}, Approve, "", store.StatusRunning, "", "→ する"},
			{"task with action runs", store.Item{Kind: store.KindTask, Action: "a"}, Approve, "", store.StatusRunning, "", "→ する"},
			{"decision with action runs", store.Item{Kind: store.KindDecide, Action: "a"}, Approve, "", store.StatusRunning, "", "→ する"},
			{"decision without action is done", store.Item{Kind: store.KindDecide}, Approve, "", store.StatusDone, "承認", "→ する"},
			{"reject", store.Item{Kind: store.KindTask}, Reject, "", store.StatusRejected, "しない", "→ しない\n"},
			{"reject with reason", store.Item{Kind: store.KindTask}, Reject, "不要", store.StatusRejected, "しない: 不要", "→ しない: 不要"},
			{"ack leaves no note", store.Item{Kind: store.KindInfo}, Ack, "", store.StatusDone, "既読", ""},
			{"dismiss", store.Item{Kind: store.KindInfo}, Dismiss, "", store.StatusRejected, "不要", "→ 不要"},
		}
		for _, c := range cases {
			a, st, _ := newBoard(t)
			id := addOpenItem(t, st, c.it)
			if _, err := a.Decide(t.Context(), id, c.act, c.reason); err != nil {
				t.Errorf("%s: %v", c.name, err)
			}
			if it := itemOf(st, id); it.Status != c.status || it.Result != c.result {
				t.Errorf("%s: %+v", c.name, it)
			}
			notes := readNotes(t, a)
			if !strings.Contains(notes, c.note) || (c.note == "") != (notes == "") {
				t.Errorf("%s: notes=%q", c.name, notes)
			}
		}
	})

	t.Run("refuses unknown", func(t *testing.T) {
		t.Parallel()
		a, st, _ := newBoard(t)
		id := addOpenItem(t, st, store.Item{})
		if _, err := a.Decide(t.Context(), id, "other", ""); err == nil || err.Error() != "item 1 is not open" || itemOf(st, id).Status != store.StatusOpen {
			t.Errorf("unknown action: %v", err)
		}
		if _, err := a.Decide(t.Context(), 99, Ack, ""); err == nil {
			t.Error("unknown item")
		}
	})

	t.Run("refuses an item that is not waiting", func(t *testing.T) {
		t.Parallel()
		for _, status := range []store.Status{store.StatusRunning, store.StatusDone, store.StatusRejected} {
			a, st, chat := newBoard(t)
			id := addOpenItem(t, st, store.Item{Kind: store.KindTask, Title: "t"})
			setStatus(t, st, id, status)
			before := itemOf(st, id)
			for act, name := range map[Action]string{Approve: "approve", Reject: "reject", Ack: "ack", Dismiss: "dismiss"} {
				if _, err := a.Decide(t.Context(), id, act, ""); err == nil || string(act) != name {
					t.Errorf("%s %s: want an error", status, act)
				}
			}
			if after := itemOf(st, id); !after.UpdatedAt.Equal(before.UpdatedAt) || after.Status != status || len(updated(chat)) != 0 || readNotes(t, a) != "" {
				t.Errorf("item=%+v", after)
			}
		}
	})

	t.Run("keeps the action the owner saw", func(t *testing.T) {
		t.Parallel()
		a, st, _ := newBoard(t)
		seen := strings.Repeat("\u200b", 500) + "消さない"
		for action, want := range map[string]string{"": "名札を発注する", seen: seen} {
			id := addOpenItem(t, st, store.Item{Kind: store.KindTask, Title: "名札を発注する", Action: action})
			if got, err := a.Decide(t.Context(), id, Approve, ""); err != nil || got.Action != want || itemOf(st, id).Action != want {
				t.Errorf("item=%+v err=%v", got, err)
			}
		}
	})
}

func TestBoard_Expire(t *testing.T) {
	t.Parallel()
	t.Run("writes only when something expires", func(t *testing.T) {
		t.Parallel()
		a, st, _ := newBoard(t)
		addOpenItem(t, st, store.Item{Title: "t"})
		if wrote(t, a, a.Expire) {
			t.Error("nothing expired")
		}
	})

	t.Run("failure to save is logged", func(t *testing.T) {
		t.Parallel()
		a, st, _ := newBoard(t)
		log := logOf(a)
		addOpenItem(t, st, store.Item{Kind: store.KindTask, Title: "候補"})
		a.Expire()
		if log.Len() != 0 {
			t.Errorf("log=%s", log)
		}
		a.Now = func() time.Time { return time.Now().Add(73 * time.Hour) }
		blockSaves(t, a)
		a.Expire()
		hasLog(t, log, `level=ERROR msg="expire items" err=`)
	})

	t.Run("open items", func(t *testing.T) {
		t.Parallel()
		a, st, chat := newBoard(t)
		a.ExpireAfter = 72 * time.Hour
		old := addOpenItem(t, st, store.Item{Kind: store.KindTask, Title: "古い候補"})
		fresh := addOpenItem(t, st, store.Item{Kind: store.KindTask, Title: "新しい候補"})
		now := time.Now().Add(73 * time.Hour)
		if err := st.Update(func(s *store.State) bool { s.Item(fresh).CreatedAt = now; return true }); err != nil {
			t.Fatal(err)
		}
		a.Now = func() time.Time { return now }
		a.Expire()
		a.Sync(context.Background())
		st.View(func(s store.State) {
			if s.Item(old).Status != store.StatusRejected || s.Item(old).Result != "反応なし" || s.Item(fresh).Status != store.StatusOpen {
				t.Errorf("items=%+v", s.Items)
			}
		})
		if got := updated(chat); len(got) != 1 {
			t.Errorf("updated=%v", got)
		}
		notes, err := os.ReadFile(a.Notes.Path)
		if err != nil || !strings.Contains(string(notes), "「古い候補」→ 反応なし") {
			t.Errorf("notes=%q err=%v", notes, err)
		}
	})

	t.Run("boundary and status", func(t *testing.T) {
		t.Parallel()
		a, st, _ := newBoard(t)
		created := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
		update(t, st, func(s *store.State) {
			s.AddItem(store.Item{Kind: store.KindTask, Title: "open"}, created)
			s.AddItem(store.Item{Title: "failed"}, created).Status = store.StatusFailed
		})
		now := created.Add(a.ExpireAfter - 1)
		a.Now = func() time.Time { return now }
		a.Expire()
		if it := itemOf(st, 1); it.Status != store.StatusOpen || readNotes(t, a) != "" {
			t.Errorf("expired early: %+v", it)
		}
		now = now.Add(1)
		a.Expire()
		if it := itemOf(st, 1); it.Status != store.StatusRejected || !it.UpdatedAt.Equal(now) {
			t.Errorf("item=%+v", it)
		}
		if it := itemOf(st, 2); it.Status != store.StatusFailed {
			t.Errorf("only open items expire: %+v", it)
		}
	})

	t.Run("expired item is noted once when state cannot be saved", func(t *testing.T) {
		t.Parallel()
		a, st, _ := newBoard(t)
		addOpenItem(t, st, store.Item{Kind: store.KindTask, Title: "古い候補"})
		a.Now = func() time.Time { return time.Now().Add(73 * time.Hour) }
		blockSaves(t, a)
		a.Expire()
		a.Expire()
		if notes := readNotes(t, a); strings.Count(notes, "「古い候補」→ 反応なし") != 1 {
			t.Errorf("notes=%q", notes)
		}
	})
}

func TestBoard_RecoverRunning(t *testing.T) {
	t.Parallel()
	a, st, _ := newBoard(t)
	running, open := addOpenItem(t, st, store.Item{}), addOpenItem(t, st, store.Item{})
	setStatus(t, st, running, store.StatusRunning)
	before := itemOf(st, running).UpdatedAt
	a.Now = func() time.Time { return before.Add(time.Hour) }
	if err := a.RecoverRunning(); err != nil {
		t.Fatal(err)
	}
	if it := itemOf(st, running); it.Status != store.StatusFailed || it.Result != "実行の途中で止まりました" || !it.UpdatedAt.Equal(before.Add(time.Hour)) {
		t.Errorf("item=%+v", it)
	}
	if it := itemOf(st, open); it.Status != store.StatusOpen || it.Result != "" {
		t.Errorf("item=%+v", it)
	}
	if wrote(t, a, func() {
		if err := a.RecoverRunning(); err != nil {
			t.Error(err)
		}
	}) {
		t.Error("nothing was running")
	}
	setStatus(t, st, open, store.StatusRunning)
	if !wrote(t, a, func() { _ = a.RecoverRunning() }) {
		t.Error("the recovery was not saved")
	}
}

func TestItemsIn(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 22, 0, 0, 0, 0, time.UTC)
	s := store.State{Items: []store.Item{{ID: 1, Status: store.StatusOpen, UpdatedAt: now}, {ID: 2, Status: store.StatusDone, UpdatedAt: now.Add(-72 * time.Hour)}, {ID: 3, Status: store.StatusDone, UpdatedAt: now.Add(-72*time.Hour - 1)}, {ID: 4, Status: store.StatusDone, UpdatedAt: now.Add(-time.Hour)}}}
	id := func(it store.Item) int { return it.ID }
	for _, c := range []struct {
		recent bool
		want   []int
	}{{false, []int{1}}, {true, []int{1, 2, 4}}} {
		if got := pluck(ItemsIn(s, now, c.recent), id); !slices.Equal(got, c.want) {
			t.Errorf("recent=%v: %v want %v", c.recent, got, c.want)
		}
	}
}

func TestBoard_changeItem(t *testing.T) {
	t.Parallel()
	t.Run("only a change is synced", func(t *testing.T) {
		t.Parallel()
		a, st, chat := newBoard(t)
		log := logOf(a)
		update(t, st, func(s *store.State) { s.AddItem(store.Item{Title: "x"}, time.Now()) })
		keep := func(*store.Item) bool { return false }
		if wrote(t, a, func() { a.changeItem(t.Context(), 1, keep) }) {
			t.Error("nothing changed")
		}
		if _, changed := a.changeItem(t.Context(), 1, keep); changed || len(posted(chat)) != 0 || log.Len() != 0 {
			t.Errorf("changed=%v posted=%v log=%s", changed, posted(chat), log)
		}
		blockSaves(t, a)
		a.changeItem(t.Context(), 1, func(it *store.Item) bool { it.Title = "y"; return true })
		hasLog(t, log, `level=ERROR msg="update item" id=1 err=`)
	})

	t.Run("card is updated after the clock moved back", func(t *testing.T) {
		t.Parallel()
		a, st, _ := newBoard(t)
		now := time.Date(2026, 12, 23, 23, 0, 0, 0, time.Local)
		a.Now = func() time.Time { return now }
		id := addOpenItem(t, st, store.Item{Kind: store.KindTask, Title: "t"})
		edit := func(title string) {
			a.changeItem(t.Context(), id, func(it *store.Item) bool { it.Title = title; return true })
		}
		edit("一")
		now = now.Add(-2 * time.Second)
		edit("二")
		if it := itemOf(st, id); !it.SyncedAt.Equal(now) {
			t.Errorf("item=%+v", it)
		}
	})
}

func TestBoard_addItem(t *testing.T) {
	t.Parallel()
	a, st, _ := newBoard(t)
	now := time.Date(2026, 12, 23, 23, 0, 0, 0, time.Local)
	a.Now = func() time.Time { return now }
	log := logOf(a)
	a.addItem(prompt.Op{Kind: store.KindTask, Title: "t"})
	if it := itemOf(st, 1); !it.CreatedAt.Equal(now) || !it.UpdatedAt.Equal(now) {
		t.Errorf("item=%+v", it)
	}
	if log.Len() != 0 {
		t.Errorf("log=%s", log)
	}
	blockSaves(t, a)
	a.addItem(prompt.Op{Kind: store.KindTask, Title: "t"})
	hasLog(t, log, `level=ERROR msg="add item" err=`)
}

func TestBoard_recordVerdict(t *testing.T) {
	t.Parallel()
	a, _, _ := newBoard(t)
	log := logOf(a)
	it := store.Item{Kind: store.KindTask, Title: "会場"}
	a.recordVerdict(it, "する")
	if notes := readNotes(t, a); !strings.Contains(notes, "「会場」→ する") || log.Len() != 0 {
		t.Errorf("notes=%q log=%s", notes, log)
	}
	a.Notes.Path = filepath.Join(a.Notes.Path, "x")
	a.recordVerdict(it, "する")
	hasLog(t, log, "level=ERROR msg=note err=")
}

func TestBoard_Close(t *testing.T) {
	t.Parallel()
	for status, want := range map[store.Status]bool{store.StatusOpen: true, store.StatusFailed: true, store.StatusRunning: false, store.StatusDone: false, store.StatusRejected: false} {
		a, st, chat := newBoard(t)
		id := addOpenItem(t, st, store.Item{Title: "t"})
		setStatus(t, st, id, status)
		it, closed, err := a.Close(id, "送った\n済み")
		if err != nil || closed != want || len(updated(chat)) != 0 {
			t.Errorf("%s: closed=%v err=%v", status, closed, err)
		}
		if closed && (it.Status != store.StatusDone || it.Result != "会話で済ませた: 送った 済み" || !it.UpdatedAt.After(it.SyncedAt)) {
			t.Errorf("%s: item=%+v", status, it)
		}
	}
}

func TestBoard_Finish(t *testing.T) {
	t.Parallel()
	a, st, chat := newBoard(t)
	id := addOpenItem(t, st, store.Item{Title: "t"})
	setStatus(t, st, id, store.StatusRunning)
	if it := a.Finish(t.Context(), id, store.StatusFailed, "失敗"); it.Status != store.StatusFailed || it.Result != "失敗" || it.MessageID != "m1" || len(updated(chat)) != 1 {
		t.Errorf("item=%+v updated=%v", it, updated(chat))
	}
}

func TestBoard_OpenItems(t *testing.T) {
	t.Parallel()
	a, st, _ := newBoard(t)
	for _, s := range []store.Status{store.StatusOpen, store.StatusDone, store.StatusRunning, store.StatusFailed} {
		setStatus(t, st, addOpenItem(t, st, store.Item{Title: "t"}), s)
	}
	if got := IDs(a.OpenItems()); !slices.Equal(got, []int{1, 3, 4}) {
		t.Errorf("open=%v", got)
	}
}
