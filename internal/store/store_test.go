package store

import (
	"testing"
	"time"
)

func TestPersistAndPrune(t *testing.T) {
	dir := t.TempDir()
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 22, 0, 0, 0, 0, time.UTC)
	if err := s.Update(func(st *State) error {
		st.AddItem(Item{Title: "open"}, now.Add(-30*24*time.Hour))
		old := st.AddItem(Item{Title: "old"}, now.Add(-30*24*time.Hour))
		old.Status = StatusDone
		st.Cursors["c"] = "1"
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	s2, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := s2.Update(func(st *State) error {
		if len(st.Items) != 2 || st.Cursors["c"] != "1" || st.NextItemID != 2 {
			t.Errorf("reloaded state: %+v", st)
		}
		st.Prune(now, 7*24*time.Hour)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	s2.View(func(st State) {
		if len(st.Items) != 1 || st.Items[0].Title != "open" {
			t.Errorf("prune kept %+v", st.Items)
		}
	})
}
