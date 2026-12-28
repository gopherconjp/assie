package board

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/gopherconjp/assie/internal/app/store"
)

func TestBoard_Sync(t *testing.T) {
	t.Parallel()
	t.Run("failure is logged", func(t *testing.T) {
		t.Parallel()
		a, st, _, dm := boardOf(t, 1)
		log := logOf(a)
		change := func() {
			t.Helper()
			update(t, st, func(s *store.State) { s.Item(1).UpdatedAt = time.Now() })
			a.Sync(t.Context())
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
		a, st, chat := newBoard(t)
		fail := true
		chat.PostItemFunc = func(_ context.Context, it store.Item) (string, error) {
			if fail && it.ID == 1 {
				return "", errors.New("down")
			}
			return "posted", nil
		}
		update(t, st, func(s *store.State) {
			s.AddItem(store.Item{Title: "a"}, a.Now())
			s.AddItem(store.Item{Title: "b"}, a.Now())
			s.AddItem(store.Item{Title: "closed before posting"}, a.Now()).Status = store.StatusDone
		})
		a.Sync(t.Context())
		if itemOf(st, 1).MessageID != "" || itemOf(st, 2).MessageID != "posted" {
			t.Errorf("one failure must not stop the others: %+v %+v", itemOf(st, 1), itemOf(st, 2))
		}
		fail = false
		a.Sync(t.Context())
		a.Sync(t.Context())
		if got := pluck(posted(chat), func(it store.Item) int { return it.ID }); !slices.Equal(got, []int{1, 2, 1}) {
			t.Errorf("posted=%v", got)
		}
		if n := len(updated(chat)); n != 0 {
			t.Errorf("updated %d times", n)
		}
	})

	t.Run("retries failed edit", func(t *testing.T) {
		t.Parallel()
		a, st, chat := newBoard(t)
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
		if _, err := a.Decide(context.Background(), id, Ack, ""); err != nil {
			t.Fatal(err)
		}
		down = false
		a.Sync(context.Background())
		a.Sync(context.Background())
		if got := ok; len(got) != 1 || got[0].Status != store.StatusDone {
			t.Errorf("updated=%v", got)
		}
	})

	t.Run("item is posted once when its message cannot be saved", func(t *testing.T) {
		t.Parallel()
		a, st, chat := newBoard(t)
		update(t, st, func(s *store.State) { s.AddItem(store.Item{Title: "x"}, time.Now()) })
		blockSaves(t, a)
		a.Sync(t.Context())
		a.Sync(t.Context())
		if got := posted(chat); len(got) != 1 {
			t.Errorf("posted=%+v", got)
		}
	})
}

func TestBoard_syncItem(t *testing.T) {
	t.Parallel()
	a, st, chat, dm := boardOf(t, 1)
	log := logOf(a)
	update(t, st, func(s *store.State) { s.Item(1).OldMessageID = "9" })
	dm.fail = func(string, int) error { return errors.New("down") }
	if it, err := a.syncItem(t.Context(), itemOf(st, 1)); err != nil || it.OldMessageID != "9" || len(updated(chat)) != 0 {
		t.Errorf("item=%+v err=%v updated=%v", it, err, updated(chat))
	}
	hasLog(t, log, `level=ERROR msg="delete old item message" id=1 err=down`)
}
