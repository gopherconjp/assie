package store

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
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

func TestStatusGroups(t *testing.T) {
	cases := []struct {
		status             Status
		closed, actionable bool
	}{
		{StatusOpen, false, true},
		{StatusRunning, false, false},
		{StatusFailed, false, true},
		{StatusDone, true, false},
		{StatusRejected, true, false},
	}
	for _, c := range cases {
		it := Item{Status: c.status}
		if it.Closed() != c.closed || it.Actionable() != c.actionable {
			t.Errorf("%s: closed=%v actionable=%v", c.status, it.Closed(), it.Actionable())
		}
	}
}

func TestAddAndFindItem(t *testing.T) {
	now := time.Date(2026, 12, 22, 0, 0, 0, 0, time.UTC)
	var st State
	st.AddItem(Item{Title: "a"}, now)
	added := st.AddItem(Item{Title: "b", Status: StatusDone}, now)
	if added.ID != 2 || added.Status != StatusOpen || !added.CreatedAt.Equal(now) || !added.UpdatedAt.Equal(now) {
		t.Errorf("added=%+v", added)
	}
	if got := st.Item(2); got != added {
		t.Errorf("Item must point into the state: %+v", got)
	}
	if got := st.Item(3); got != nil {
		t.Errorf("unknown id: %+v", got)
	}
}

func TestPruneKeepsUntilPeriodPasses(t *testing.T) {
	now := time.Date(2026, 12, 22, 0, 0, 0, 0, time.UTC)
	st := State{Items: []Item{
		{ID: 1, Status: StatusDone, UpdatedAt: now.Add(-time.Hour)},
		{ID: 2, Status: StatusRejected, UpdatedAt: now.Add(-time.Hour - 1)},
	}}
	st.Prune(now, time.Hour)
	if len(st.Items) != 1 || st.Items[0].ID != 1 {
		t.Errorf("items=%+v", st.Items)
	}
}

func TestUpdateSavesOnlyOnSuccess(t *testing.T) {
	dir := t.TempDir()
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "state.json")
	if err := s.Update(func(*State) error { return ErrNoChange }); err != nil {
		t.Errorf("ErrNoChange must not surface: %v", err)
	}
	boom := errors.New("boom")
	if err := s.Update(func(*State) error { return boom }); !errors.Is(err, boom) {
		t.Errorf("err=%v", err)
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("state must not be written: %v", err)
	}
	if err := s.Update(func(*State) error { return nil }); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("state file: %v %v", info, err)
	}
}

func TestOpenPreparesMapsForOldState(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "new")
	if _, err := Open(dir); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "state.json"), []byte(`{"next_item_id":7}`), 0o600); err != nil {
		t.Fatal(err)
	}
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	s.View(func(st State) {
		if st.NextItemID != 7 || st.Cursors == nil || st.RoutineLast == nil || st.Sessions == nil || st.Handoffs == nil {
			t.Errorf("state=%+v", st)
		}
	})
}

func TestOpenKeepsSavedMaps(t *testing.T) {
	dir := t.TempDir()
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 22, 0, 0, 0, 0, time.UTC)
	if err := s.Update(func(st *State) error {
		st.Sessions["c"], st.Handoffs["c"], st.RoutineLast["r"] = "s", "h", now
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if s, err = Open(dir); err != nil {
		t.Fatal(err)
	}
	s.View(func(st State) {
		if st.Sessions["c"] != "s" || st.Handoffs["c"] != "h" || !st.RoutineLast["r"].Equal(now) {
			t.Errorf("state=%+v", st)
		}
	})
}

func TestOpenRefusesBrokenState(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "state.json")
	if err := os.WriteFile(path, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(dir); err == nil || !strings.Contains(err.Error(), "parse state") {
		t.Errorf("broken state: %v", err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(path, 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(dir); err == nil || !strings.Contains(err.Error(), "read state") {
		t.Errorf("unreadable state: %v", err)
	}
}

func TestClip(t *testing.T) {
	for _, c := range []struct {
		in, want string
	}{{"あい", "あい"}, {"あいう", "あいう"}, {"あいうえ", "あい…"}} {
		if got := Clip(c.in, 3); got != c.want {
			t.Errorf("Clip(%q)=%q want %q", c.in, got, c.want)
		}
	}
}
