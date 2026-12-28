package store

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
)

func TestState_Prune(t *testing.T) {
	t.Parallel()
	t.Run("persist and prune", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		s, err := Open(dir)
		if err != nil {
			t.Fatal(err)
		}
		now := time.Date(2026, 12, 22, 0, 0, 0, 0, time.UTC)
		if err = s.Update(func(st *State) bool {
			st.AddItem(Item{Title: "open"}, now.Add(-30*24*time.Hour))
			old := st.AddItem(Item{Title: "old"}, now.Add(-30*24*time.Hour))
			old.Status = StatusDone
			st.Cursors["c"] = "1"
			return true
		}); err != nil {
			t.Fatal(err)
		}
		s2, err := Open(dir)
		if err != nil {
			t.Fatal(err)
		}
		if err := s2.Update(func(st *State) bool {
			if len(st.Items) != 2 || st.Cursors["c"] != "1" || st.NextItemID != 2 {
				t.Errorf("reloaded state: %+v", st)
			}
			st.Prune(now, 7*24*time.Hour)
			return true
		}); err != nil {
			t.Fatal(err)
		}
		s2.View(func(st State) {
			if len(st.Items) != 1 || st.Items[0].Title != "open" {
				t.Errorf("prune kept %+v", st.Items)
			}
		})
	})

	t.Run("keeps until period passes", func(t *testing.T) {
		t.Parallel()
		now := time.Date(2026, 12, 22, 0, 0, 0, 0, time.UTC)
		st := State{Items: []Item{{ID: 1, Status: StatusDone, UpdatedAt: now.Add(-time.Hour)}, {ID: 2, Status: StatusRejected, UpdatedAt: now.Add(-time.Hour - 1)}}}
		st.Prune(now, time.Hour)
		if len(st.Items) != 1 || st.Items[0].ID != 1 {
			t.Errorf("items=%+v", st.Items)
		}
	})
}

func TestItem_Closed(t *testing.T) {
	t.Parallel()
	for status, want := range map[Status]bool{
		StatusOpen:     false,
		StatusRunning:  false,
		StatusFailed:   false,
		StatusDone:     true,
		StatusRejected: true,
	} {
		if got := (Item{Status: status}).Closed(); got != want {
			t.Errorf("%s: got %v, want %v", status, got, want)
		}
	}
}

func TestItem_Actionable(t *testing.T) {
	t.Parallel()
	for status, want := range map[Status]bool{
		StatusOpen:     true,
		StatusRunning:  false,
		StatusFailed:   true,
		StatusDone:     false,
		StatusRejected: false,
	} {
		if got := (Item{Status: status}).Actionable(); got != want {
			t.Errorf("%s: got %v, want %v", status, got, want)
		}
	}
}

func TestState_AddItem(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 22, 0, 0, 0, 0, time.UTC)
	var st State
	st.AddItem(Item{Title: "a"}, now)
	added := st.AddItem(Item{Title: "b", Status: StatusDone}, now)
	if added.ID != 2 || added.Status != StatusOpen || !added.CreatedAt.Equal(now) || !added.UpdatedAt.Equal(now) {
		t.Errorf("added=%+v", added)
	}
	for id, want := range map[int]*Item{2: added, 3: nil} {
		if got := st.Item(id); got != want {
			t.Errorf("Item(%d)=%p want the pointer into the state %p", id, got, want)
		}
	}
}

func TestStore_Update(t *testing.T) {
	t.Parallel()
	t.Run("saves only changes", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		s, err := Open(dir)
		if err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(dir, "state.json")
		if err := s.Update(func(*State) bool { return false }); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("state must not be written: %v", err)
		}
		if err := s.Update(func(*State) bool { return true }); err != nil {
			t.Fatal(err)
		}
		if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0o600 {
			t.Errorf("state file: %v %v", info, err)
		}
	})

	t.Run("keeps and retries unsaved changes", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		s, err := Open(dir)
		if err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(dir, "state.json")
		blocker := path + ".tmp"
		if err = os.Mkdir(blocker, 0o700); err != nil {
			t.Fatal(err)
		}
		unchanged := func(*State) bool { return false }
		if err = s.Update(func(st *State) bool { st.Cursors["c"] = "1"; return true }); err == nil {
			t.Error("want the save error")
		}
		if err = s.Update(unchanged); err == nil {
			t.Error("the change is still not saved")
		}
		check := func(s *Store) {
			t.Helper()
			s.View(func(st State) {
				if st.Cursors["c"] != "1" {
					t.Errorf("the change must stay: %+v", st)
				}
			})
		}
		check(s)
		if err = os.Remove(blocker); err != nil {
			t.Fatal(err)
		}
		if err = s.Update(unchanged); err != nil {
			t.Fatal(err)
		}
		saved, err := Open(dir)
		if err != nil {
			t.Fatal(err)
		}
		check(saved)
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
		if err := s.Update(unchanged); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("nothing is left to save: %v", err)
		}
	})
}

func checkNotShared(t *testing.T, path string, a, b reflect.Value) {
	t.Helper()
	switch a.Kind() {
	case reflect.Struct:
		if a.Type() == reflect.TypeFor[time.Time]() {
			return
		}
		for i := range a.NumField() {
			checkNotShared(t, path+"."+a.Type().Field(i).Name, a.Field(i), b.Field(i))
		}
	case reflect.Slice, reflect.Map, reflect.Pointer:
		if a.IsNil() || b.IsNil() {
			t.Errorf("%s: fill it in this test", path)
			return
		}
		if a.Pointer() == b.Pointer() {
			t.Errorf("%s is shared", path)
		}
		if a.Kind() == reflect.Slice && a.Len() > 0 {
			checkNotShared(t, path+"[0]", a.Index(0), b.Index(0))
		}
	}
}

func TestStore_View(t *testing.T) {
	t.Parallel()
	t.Run("shares nothing", func(t *testing.T) {
		t.Parallel()
		s, err := Open(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		s.st = State{Inbox: []Event{{ID: "1"}}, Skipped: []string{"1"}, Taken: []string{"1"}, Outage: &Outage{Failures: 1}, Items: []Item{{ID: 1, Links: []string{"l"}}}, Questions: []Question{{ID: 1, Options: []Option{{Label: "o"}}, Chosen: new(0)}}, Cursors: map[string]string{"c": "1"}, Sessions: map[string]string{"c": "s"}, Handoffs: map[string]string{"c": "h"}, Failures: map[string]int{"c": 1}, Lost: map[string]bool{"c": true}, MemberChanges: map[string]bool{"30": true}, ErrorMarks: []ErrorMark{{Kind: "send"}}, RoutineLast: map[string]time.Time{"r": time.Now()}, RoutineSkip: []string{"r"}, Gaps: []Gap{{From: time.Now(), Until: time.Now()}}, OwedGaps: map[string][]Gap{"r": {{From: time.Now(), Until: time.Now()}}}}
		s.View(func(st State) {
			if diff := cmp.Diff(s.st, st); diff != "" {
				t.Errorf("(-want +got):\n%s", diff)
			}
			checkNotShared(t, "State", reflect.ValueOf(s.st), reflect.ValueOf(st))
		})
	})

	t.Run("viewed state outlives the lock", func(t *testing.T) {
		t.Parallel()
		s, err := Open(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		if err := s.Update(func(st *State) bool { st.AddItem(Item{Title: "a"}, time.Now()); return true }); err != nil {
			t.Fatal(err)
		}
		var viewed State
		s.View(func(st State) { viewed = st })
		done := make(chan error)
		go func() {
			done <- s.Update(func(st *State) bool { st.Items[0].Title = "b"; return true })
		}()
		if viewed.Items[0].Title != "a" {
			t.Errorf("viewed=%+v", viewed)
		}
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	})
}

func TestOpen(t *testing.T) {
	t.Parallel()
	t.Run("prepares maps for old state", func(t *testing.T) {
		t.Parallel()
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
			if st.NextItemID != 7 || st.Cursors == nil || st.RoutineLast == nil || st.Sessions == nil || st.Handoffs == nil || st.Failures == nil || st.Lost == nil || len(st.MemberChanges) != 0 {
				t.Errorf("state=%+v", st)
			}
		})
	})

	t.Run("keeps the shape of a saved state", func(t *testing.T) {
		t.Parallel()
		const saved = `{"inbox":[{"id":"1","channel_id":"c","channel_name":"n","parent_name":"p","author_id":"a","author_name":"A","content":"本文","link":"l","timestamp":AT,"enqueued_at":AT,"attempts":1,"blamed":2,"retry_at":AT,"others_passed":true,"asked":true,"guest":true}],"items":[],"next_item_id":1,"questions":[{"id":1,"message_id":"m","text":"t","options":[],"recommended":true,"routine":"r","then":"th","channel_id":"c","request_id":"q","member":"30","member_name":"M","guest":true,"by_owner":true,"asked_at":AT,"chosen":0,"reply":"re","answered_at":AT,"withdrawn_at":AT,"expired":true,"delivered":true,"synced":true,"deleted":true}],"cursors":{"c":"1"},"sessions":{"c":"s"},"handoffs":{"c":"h"},"failures":{"c":1},"lost":{"c":true},"routine_last":{"r":AT},"routine_skip":["r"],"alive_at":AT,"gaps":[{"from":AT,"until":AT}],"owed_gaps":{"r":[{"from":AT,"until":AT}]},"agent_model":"opus","permission_mode":"plan","member_changes":{"30":true}}`
		dir := t.TempDir()
		path := filepath.Join(dir, FileName)
		before := []byte(strings.ReplaceAll(saved, "AT", `"2026-12-24T09:00:00Z"`))
		if err := os.WriteFile(path, before, 0o600); err != nil {
			t.Fatal(err)
		}
		s, err := Open(dir)
		if err != nil {
			t.Fatal(err)
		}
		if err = s.Update(func(*State) bool { return true }); err != nil {
			t.Fatal(err)
		}
		after, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		var want, got bytes.Buffer
		if err := errors.Join(json.Compact(&want, before), json.Compact(&got, after)); err != nil {
			t.Fatal(err)
		}
		if diff := cmp.Diff(want.String(), got.String()); diff != "" {
			t.Errorf("(-want +got):\n%s", diff)
		}
	})

	t.Run("reads the marks of errors", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, FileName), []byte(`{"error_marks":[{"at":"2026-12-24T09:00:00Z","kind":"send","status":"fixing"}]}`), 0o600); err != nil {
			t.Fatal(err)
		}
		s, err := Open(dir)
		if err != nil {
			t.Fatal(err)
		}
		want := []ErrorMark{{At: time.Date(2026, 12, 24, 9, 0, 0, 0, time.UTC), Kind: "send", Status: "fixing"}}
		s.View(func(st State) {
			if diff := cmp.Diff(want, st.ErrorMarks); diff != "" {
				t.Errorf("(-want +got):\n%s", diff)
			}
		})
	})

	t.Run("keeps saved maps", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		s, err := Open(dir)
		if err != nil {
			t.Fatal(err)
		}
		now := time.Date(2026, 12, 22, 0, 0, 0, 0, time.UTC)
		if err = s.Update(func(st *State) bool {
			st.Sessions["c"], st.Handoffs["c"], st.RoutineLast["r"] = "s", "h", now
			return true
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
	})

	t.Run("refuses broken state", func(t *testing.T) {
		t.Parallel()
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
	})
}
