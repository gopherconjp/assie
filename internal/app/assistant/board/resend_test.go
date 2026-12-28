package board

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/gopherconjp/assie/internal/app/assistant/talk"
	"github.com/gopherconjp/assie/internal/app/store"
)

type fakeDM struct {
	mu    sync.Mutex
	next  int
	cards map[string]store.Item
	fail  func(call string, id int) error
}

func newDM(chat *ChatMock) *fakeDM {
	dm := &fakeDM{next: 1000, cards: map[string]store.Item{}, fail: func(string, int) error { return nil }}
	post := func(call string, it store.Item, shown store.Item) (string, error) {
		dm.mu.Lock()
		defer dm.mu.Unlock()
		if err := dm.fail(call, it.ID); err != nil {
			return "", err
		}
		dm.next++
		id := strconv.Itoa(dm.next)
		dm.cards[id] = shown
		return id, nil
	}
	chat.PostItemFunc = func(_ context.Context, it store.Item) (string, error) { return post("post", it, it) }
	chat.PostPlaceholderFunc = func(_ context.Context, it store.Item) (string, error) {
		return post("placeholder", it, store.Item{})
	}
	chat.UpdateItemFunc = func(_ context.Context, it store.Item) error {
		dm.mu.Lock()
		defer dm.mu.Unlock()
		if err := dm.fail("update", it.ID); err != nil {
			return err
		}
		if _, ok := dm.cards[it.MessageID]; !ok {
			return errors.New("unknown message")
		}
		dm.cards[it.MessageID] = it
		return nil
	}
	chat.DeleteMessageFunc = func(_ context.Context, _ talk.Place, id string) error {
		dm.mu.Lock()
		defer dm.mu.Unlock()
		if err := dm.fail("delete", 0); err != nil {
			return err
		}
		delete(dm.cards, id)
		return nil
	}
	return dm
}

func (dm *fakeDM) buttons(id int) []string {
	dm.mu.Lock()
	defer dm.mu.Unlock()
	var out []string
	for messageID, it := range dm.cards {
		if it.ID == id && it.Actionable() {
			out = append(out, messageID)
		}
	}
	slices.Sort(out)
	return out
}

func (dm *fakeDM) order() []int {
	dm.mu.Lock()
	defer dm.mu.Unlock()
	var out []int
	for _, messageID := range slices.Sorted(maps.Keys(dm.cards)) {
		out = append(out, dm.cards[messageID].ID)
	}
	return out
}

func boardOf(t *testing.T, n int) (*Board, *store.Store, *ChatMock, *fakeDM) {
	t.Helper()
	a, st, chat := newBoard(t)
	dm := newDM(chat)
	update(t, st, func(s *store.State) {
		for i := range n {
			s.AddItem(store.Item{Kind: store.KindTask, Title: fmt.Sprintf("t%d", i+1), Action: "a"}, time.Now())
		}
	})
	a.Sync(t.Context())
	return a, st, chat, dm
}

func pressable(a *Board, dm *fakeDM, id int) []string {
	return slices.DeleteFunc(dm.buttons(id), func(messageID string) bool { return a.Superseded(id, messageID) })
}

func TestBoard_resendItem(t *testing.T) {
	t.Parallel()
	t.Run("stops when the card cannot be brought up to date", func(t *testing.T) {
		t.Parallel()
		a, st, chat, dm := boardOf(t, 1)
		update(t, st, func(s *store.State) { s.AddItem(store.Item{Title: "x"}, time.Now()) })
		down := errors.New("down")
		dm.fail = func(string, int) error { return down }
		if err := a.resendItem(t.Context(), 2); !errors.Is(err, down) {
			t.Errorf("an item never shown: %v", err)
		}
		update(t, st, func(s *store.State) { s.Item(1).OldMessageID, s.Item(1).UpdatedAt = "9", time.Now() })
		if err := a.resendItem(t.Context(), 1); !errors.Is(err, down) {
			t.Errorf("an item with an old message: %v", err)
		}
		if n := len(chat.PostPlaceholderCalls()); n != 0 {
			t.Errorf("posted %d times", n)
		}
	})

	t.Run("moves the card and keeps the item", func(t *testing.T) {
		t.Parallel()
		a, st, _, dm := boardOf(t, 2)
		setStatus(t, st, 1, store.StatusFailed)
		a.Sync(t.Context())
		before := itemOf(st, 1)
		a.Now = func() time.Time { return before.CreatedAt.Add(time.Hour) }
		if err := a.resendItem(t.Context(), 1); err != nil {
			t.Fatal(err)
		}
		after := itemOf(st, 1)
		if got := dm.order(); !slices.Equal(got, []int{2, 1}) || !slices.Equal(dm.buttons(1), []string{after.MessageID}) {
			t.Errorf("order=%v buttons=%v item=%+v", got, dm.buttons(1), after)
		}
		if !a.Superseded(1, before.MessageID) || a.Superseded(1, after.MessageID) {
			t.Errorf("only the new message may work: %+v", after)
		}
		if after.OldMessageID != "" || !after.SyncedAt.Equal(after.UpdatedAt) {
			t.Errorf("item=%+v", after)
		}
		after.MessageID, after.SyncedAt = before.MessageID, before.SyncedAt
		if fmt.Sprint(after) != fmt.Sprint(before) {
			t.Errorf("resending must not change the item:\n%+v\n%+v", before, after)
		}
		a.Now = func() time.Time { return itemOf(st, 2).CreatedAt.Add(a.ExpireAfter) }
		if err := a.resendItem(t.Context(), 2); err != nil {
			t.Fatal(err)
		}
		a.Expire()
		if it := itemOf(st, 2); it.Result != "反応なし" {
			t.Errorf("resending must not extend the deadline: %+v", it)
		}
	})

	t.Run("refuses items without buttons", func(t *testing.T) {
		t.Parallel()
		a, st, chat, _ := boardOf(t, 3)
		for i, s := range []store.Status{store.StatusRunning, store.StatusDone, store.StatusRejected} {
			setStatus(t, st, i+1, s)
		}
		for id := range 5 {
			if err := a.resendItem(t.Context(), id); err == nil || err.Error() != "開いている項目か失敗した項目の番号ではありません" {
				t.Errorf("#%d must be refused", id)
			}
		}
		if n := len(chat.PostPlaceholderCalls()); n != 0 {
			t.Errorf("posted %d times", n)
		}
	})

	t.Run("tells which step failed", func(t *testing.T) {
		t.Parallel()
		for _, call := range []string{"placeholder", "update"} {
			a, st, _, dm := boardOf(t, 1)
			before, down := itemOf(st, 1).MessageID, errors.New("down")
			dm.fail = func(c string, _ int) error {
				if c == call {
					return down
				}
				return nil
			}
			if err := a.resendItem(t.Context(), 1); !errors.Is(err, down) {
				t.Errorf("%s: err=%v", call, err)
			}
			if it := itemOf(st, 1); (it.MessageID == before) != (call == "placeholder") || (it.OldMessageID == "") != (call == "placeholder") {
				t.Errorf("%s: item=%+v", call, it)
			}
		}
	})

	t.Run("first clears the message left from before", func(t *testing.T) {
		t.Parallel()
		for _, shown := range []bool{true, false} {
			a, st, chat, dm := boardOf(t, 1)
			update(t, st, func(s *store.State) {
				s.Item(1).OldMessageID = "9"
				if !shown {
					s.Item(1).MessageID = ""
				}
			})
			err := a.resendItem(t.Context(), 1)
			if got := len(chat.PostPlaceholderCalls()) == 1; err != nil || got != shown || chat.DeleteMessageCalls()[0].MessageID != "9" || itemOf(st, 1).OldMessageID != "" {
				t.Errorf("shown=%v err=%v item=%+v order=%v", shown, err, itemOf(st, 1), dm.order())
			}
		}
	})

	t.Run("posts an item never shown", func(t *testing.T) {
		t.Parallel()
		a, st, chat, dm := boardOf(t, 0)
		update(t, st, func(s *store.State) { s.AddItem(store.Item{Title: "x"}, time.Now()) })
		if err := a.resendItem(t.Context(), 1); err != nil {
			t.Fatal(err)
		}
		if got := dm.order(); !slices.Equal(got, []int{1}) || len(chat.PostPlaceholderCalls()) != 0 {
			t.Errorf("order=%v", got)
		}
	})

	t.Run("survives failure and crash", func(t *testing.T) {
		t.Parallel()
		type crash struct{}
		for _, call := range []string{"placeholder", "update", "delete"} {
			for _, crashes := range []bool{false, true} {
				t.Run(fmt.Sprintf("%s crash=%v", call, crashes), func(t *testing.T) {
					t.Parallel()
					a, st, _, dm := boardOf(t, 1)
					dm.fail = func(c string, _ int) error {
						if c != call {
							return nil
						}
						if crashes {
							panic(crash{})
						}
						return errors.New("down")
					}
					func() {
						defer func() { _ = recover() }()
						_ = a.resendItem(t.Context(), 1)
					}()
					if crashes {
						a, st = restart(t, a)
					}
					if got := pressable(a, dm, 1); len(got) != 1 {
						t.Errorf("exactly one message must work after the failure: %v", got)
					}
					dm.fail = func(string, int) error { return nil }
					a.Sync(t.Context())
					if got := dm.buttons(1); !slices.Equal(got, []string{itemOf(st, 1).MessageID}) {
						t.Errorf("buttons=%v item=%+v", got, itemOf(st, 1))
					}
					if _, err := a.Decide(t.Context(), 1, Reject, ""); err != nil {
						t.Fatal(err)
					}
					if got := dm.buttons(1); len(got) != 0 {
						t.Errorf("no message may still look open: %v", got)
					}
				})
			}
		}
	})

	t.Run("survives crash after Discord accepted", func(t *testing.T) {
		t.Parallel()
		for _, call := range []string{"placeholder", "update", "delete"} {
			t.Run(call, func(t *testing.T) {
				t.Parallel()
				a, _, chat, dm := boardOf(t, 1)
				post, edit, remove := chat.PostPlaceholderFunc, chat.UpdateItemFunc, chat.DeleteMessageFunc
				stop := func(c string) {
					if c == call {
						panic("crash")
					}
				}
				chat.PostPlaceholderFunc = func(ctx context.Context, it store.Item) (string, error) {
					defer stop("placeholder")
					return post(ctx, it)
				}
				chat.UpdateItemFunc = func(ctx context.Context, it store.Item) error {
					defer stop("update")
					return edit(ctx, it)
				}
				chat.DeleteMessageFunc = func(ctx context.Context, to talk.Place, id string) error {
					defer stop("delete")
					return remove(ctx, to, id)
				}
				func() {
					defer func() { _ = recover() }()
					_ = a.resendItem(t.Context(), 1)
				}()
				chat.PostPlaceholderFunc, chat.UpdateItemFunc, chat.DeleteMessageFunc = post, edit, remove
				a, st := restart(t, a)
				if got := pressable(a, dm, 1); len(got) == 0 {
					t.Error("one message must work right after the restart")
				}
				a.Sync(t.Context())
				if got := dm.buttons(1); !slices.Equal(got, []string{itemOf(st, 1).MessageID}) {
					t.Errorf("buttons=%v item=%+v", got, itemOf(st, 1))
				}
			})
		}
	})

	t.Run("waits until the old message is gone", func(t *testing.T) {
		t.Parallel()
		a, _, chat, dm := boardOf(t, 1)
		dm.fail = func(call string, _ int) error {
			if call == "delete" {
				return errors.New("down")
			}
			return nil
		}
		if err := a.resendItem(t.Context(), 1); err != nil {
			t.Errorf("the new message already works: %v", err)
		}
		if err := a.resendItem(t.Context(), 1); err == nil || err.Error() != "前に出し直したときの古いメッセージを、まだ消せていません" {
			t.Error("the message that could not be deleted must not be forgotten")
		}
		if n := len(chat.PostPlaceholderCalls()); n != 1 {
			t.Errorf("posted %d times", n)
		}
	})

	t.Run("replaces a message that is gone", func(t *testing.T) {
		t.Parallel()
		a, st, _, dm := boardOf(t, 1)
		update(t, st, func(s *store.State) {
			s.Item(1).Status, s.Item(1).UpdatedAt = store.StatusFailed, time.Now()
		})
		dm.cards = map[string]store.Item{}
		if err := a.resendItem(t.Context(), 1); err != nil {
			t.Fatal(err)
		}
		if got := pressable(a, dm, 1); !slices.Equal(got, []string{itemOf(st, 1).MessageID}) {
			t.Errorf("buttons=%v", got)
		}
	})

	t.Run("old message stays until the new ID is saved", func(t *testing.T) {
		t.Parallel()
		a, _, chat, dm := boardOf(t, 1)
		unblock := blockSaves(t, a)
		if err := a.resendItem(t.Context(), 1); err == nil || len(updated(chat)) != 0 {
			t.Error("want the save error")
		}
		a.Sync(t.Context())
		a.Sync(t.Context())
		if got := dm.buttons(1); len(chat.DeleteMessageCalls()) != 0 || !slices.Equal(got, []string{"1001"}) {
			t.Errorf("only the saved message may have buttons: %v", got)
		}
		unblock()
		a.Sync(t.Context())
		_, st := restart(t, a)
		if got := dm.buttons(1); !slices.Equal(got, []string{itemOf(st, 1).MessageID}) {
			t.Errorf("buttons=%v item=%+v", got, itemOf(st, 1))
		}
	})
}

func TestBoard_Superseded(t *testing.T) {
	t.Parallel()
	a, st, _ := newBoard(t)
	update(t, st, func(s *store.State) {
		s.AddItem(store.Item{}, time.Now()).MessageID = "20"
		p := s.AddItem(store.Item{}, time.Now())
		p.MessageID, p.SyncedAt = "20", p.UpdatedAt
	})
	for _, c := range []struct {
		id        int
		messageID string
		want      bool
	}{{1, "9", false}, {1, "20", false}, {1, "21", false}, {2, "9", true}, {2, "20", false}, {2, "21", false}, {3, "9", false}} {
		if got := a.Superseded(c.id, c.messageID); got != c.want {
			t.Errorf("#%d %s: %v", c.id, c.messageID, got)
		}
	}
}

func TestBoard_Resend(t *testing.T) {
	t.Parallel()
	a, _, _, dm := boardOf(t, 2)
	log := logOf(a)
	dm.fail = func(_ string, id int) error {
		if id == 1 {
			return errors.New("down")
		}
		return nil
	}
	if done, err := a.Resend(t.Context(), []int{1, 2}); err == nil || err.Error() != "#1: down" || !slices.Equal(done, []int{2}) {
		t.Errorf("done=%v err=%v", done, err)
	}
	hasLog(t, log, `level=ERROR msg="resend item" id=1 err=down`)
}

func TestBoard_ResendAll(t *testing.T) {
	t.Parallel()
	t.Run("oldest cards first", func(t *testing.T) {
		t.Parallel()
		a, st, _, dm := boardOf(t, 13)
		setStatus(t, st, 2, store.StatusRunning)
		setStatus(t, st, 3, store.StatusFailed)
		for _, c := range []struct{ done, left, order []int }{
			{[]int{1, 3, 4, 5, 6, 7, 8, 9, 10, 11}, []int{2, 12, 13}, []int{2, 12, 13, 1, 3, 4, 5, 6, 7, 8, 9, 10, 11}},
			{[]int{1, 3, 4, 5, 6, 7, 8, 9, 12, 13}, []int{2, 10, 11}, []int{2, 10, 11, 1, 3, 4, 5, 6, 7, 8, 9, 12, 13}},
		} {
			done, left, err := a.ResendAll(t.Context())
			if err != nil || !slices.Equal(done, c.done) || !slices.Equal(IDs(left), c.left) || !slices.Equal(dm.order(), c.order) {
				t.Errorf("done=%v left=%v order=%v err=%v", done, IDs(left), dm.order(), err)
			}
		}
		if itemOf(st, 1).Status != store.StatusOpen || itemOf(st, 3).Status != store.StatusFailed {
			t.Errorf("resending must not decide: %+v %+v", itemOf(st, 1), itemOf(st, 3))
		}
	})

	t.Run("tells what is left after a failure", func(t *testing.T) {
		t.Parallel()
		a, _, _, dm := boardOf(t, 2)
		dm.fail = func(_ string, id int) error {
			if id == 1 {
				return errors.New("down")
			}
			return nil
		}
		if done, left, err := a.ResendAll(t.Context()); err == nil || !slices.Equal(done, []int{2}) || !slices.Equal(IDs(left), []int{1}) {
			t.Errorf("done=%v left=%v err=%v", done, IDs(left), err)
		}
	})
}
