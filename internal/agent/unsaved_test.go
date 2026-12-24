package agent

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gopherconjp/assie/internal/claude"
	"github.com/gopherconjp/assie/internal/config"
	"github.com/gopherconjp/assie/internal/prompt"
	"github.com/gopherconjp/assie/internal/store"
)

func blockSaves(t *testing.T, a *Agent) (unblock func()) {
	t.Helper()
	blocker := filepath.Join(a.cfg.StateDir, "state.json.tmp")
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

func savedState(t *testing.T, a *Agent) store.State {
	t.Helper()
	st, err := store.Open(a.cfg.StateDir)
	if err != nil {
		t.Fatal(err)
	}
	var saved store.State
	st.View(func(s store.State) { saved = s })
	return saved
}

func TestSweepSavesWhatCouldNotBeSaved(t *testing.T) {
	a, _, _ := newAgent(t, &RunnerMock{})
	unblock := blockSaves(t, a)
	if err := a.Enqueue(event("1", "x")); err == nil {
		t.Error("want the save error")
	}
	unblock()
	a.sweep(t.Context())
	if s := savedState(t, a); len(s.Inbox) != 1 || s.Cursors["c1"] != "1" {
		t.Errorf("state=%+v", s)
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

func TestRoutineRunsOnceWhenStateCannotBeSaved(t *testing.T) {
	llm := replies(claude.Result{Text: prompt.NoReport}, nil)
	a, _, _ := newAgent(t, llm)
	a.cfg.Routines = []config.Routine{{Name: "mail", Every: time.Hour, Prompt: "メールを見る"}}
	blockSaves(t, a)
	a.runRoutines(t.Context(), t.Context())
	a.runRoutines(t.Context(), t.Context())
	if n := len(llm.RunCalls()); n != 1 {
		t.Errorf("routine ran %d times", n)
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
