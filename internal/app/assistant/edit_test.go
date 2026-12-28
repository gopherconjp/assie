package assistant

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gopherconjp/assie/internal/app/assistant/query"
	"github.com/gopherconjp/assie/internal/app/assistant/sharedfile"
	"github.com/gopherconjp/assie/internal/app/assistant/talk"
	"github.com/gopherconjp/assie/internal/app/config"
	"github.com/gopherconjp/assie/internal/app/store"
)

func versionIn(t *testing.T, out string) string {
	t.Helper()
	for line := range strings.Lines(out) {
		if v, ok := strings.CutPrefix(line, versionLabel); ok {
			return strings.TrimSpace(v)
		}
	}
	t.Fatalf("no version: %s", out)
	return ""
}

func readBack(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestAssistant_editNotes(t *testing.T) {
	t.Parallel()
	t.Run("adds and replaces", func(t *testing.T) {
		t.Parallel()
		a, _, _ := newAgent(t, &RunnerMock{})
		v := versionIn(t, ask(t, a, query.Query{Name: query.Notes}))
		for _, c := range []struct{ old, new, want string }{
			{"", "# 知見", "# 知見\n"},
			{"", "- 好み: 短く\n", "# 知見\n- 好み: 短く\n"},
			{"短く", "長く", "# 知見\n- 好み: 長く\n"},
			{"- 好み: 長く\n", "- 好み: 普通", "# 知見\n- 好み: 普通\n"},
			{"- 好み: 普通\n", "", "# 知見\n"},
		} {
			v = versionIn(t, ask(t, a, queryOf(query.EditNotes, query.EditNotesArgs{Version: v, Old: c.old, New: c.new})))
			if got := readBack(t, a.files.notes.Path); got != c.want {
				t.Errorf("notes=%q want %q", got, c.want)
			}
		}
		if out := ask(t, a, query.Query{Name: query.Notes}); versionIn(t, out) != v || !strings.HasSuffix(out, "# 知見\n") {
			t.Errorf("out=%q", out)
		}
		writeFile(t, a.files.notes.Path, "同じ\n同じ\n")
		v = versionIn(t, ask(t, a, query.Query{Name: query.Notes}))
		for _, c := range []struct{ old, new string }{{"同じ", "x"}, {"ない", "x"}, {"", ""}} {
			if _, err := a.answer(t.Context(), queryOf(query.EditNotes, query.EditNotesArgs{Version: v, Old: c.old, New: c.new})); err == nil {
				t.Errorf("%q must be refused", c.old)
			}
		}
		if got := readBack(t, a.files.notes.Path); got != "同じ\n同じ\n" {
			t.Errorf("notes=%q", got)
		}
	})

	t.Run("keeps the symlink", func(t *testing.T) {
		t.Parallel()
		a, _, _ := newAgent(t, &RunnerMock{})
		target := filepath.Join(t.TempDir(), "real.md")
		writeFile(t, target, "前\n")
		if err := os.Symlink(target, a.files.notes.Path); err != nil {
			t.Fatal(err)
		}
		v := versionIn(t, ask(t, a, query.Query{Name: query.Notes}))
		ask(t, a, queryOf(query.EditNotes, query.EditNotesArgs{Version: v, Old: "前", New: "後"}))
		if got := readBack(t, target); got != "後\n" {
			t.Errorf("target=%q", got)
		}
	})
}

func Test_editFile(t *testing.T) {
	t.Parallel()
	t.Run("edits from an old version are refused", func(t *testing.T) {
		t.Parallel()
		a, _, _ := newAgent(t, &RunnerMock{})
		const routines = "- {name: 手で足した, every: 1h, prompt: p}\n"
		added := config.Routine{Name: "追加", Every: time.Hour, Prompt: "p"}
		notes := versionIn(t, ask(t, a, query.Query{Name: query.Notes}))
		file := versionIn(t, ask(t, a, query.Query{Name: query.RoutineItems}))
		if err := a.files.notes.Append("判定", a.now()); err != nil {
			t.Fatal(err)
		}
		writeFile(t, a.cfg.RoutinesPath(), routines)
		for _, q := range []query.Query{
			queryOf(query.EditNotes, query.EditNotesArgs{Version: notes, New: "x"}),
			queryOf(query.EditNotes, query.EditNotesArgs{New: "x"}),
			queryOf(query.AddRoutine, query.AddRoutineArgs{Version: file, Routine: added}),
			queryOf(query.ChangeRoutine, query.ChangeRoutineArgs{Version: file, Number: 1, Routine: added}),
			queryOf(query.RemoveRoutine, query.RemoveRoutineArgs{Version: file, Number: 1}),
		} {
			if _, err := a.answer(t.Context(), q); err == nil || !strings.Contains(err.Error(), "読み直して") {
				t.Errorf("%s: err=%v", q.Name, err)
			}
		}
		if got := readBack(t, a.files.notes.Path); !strings.Contains(got, "判定") || strings.Contains(got, "x") {
			t.Errorf("notes=%q", got)
		}
		if got := readBack(t, a.cfg.RoutinesPath()); got != routines {
			t.Errorf("routines=%q", got)
		}
	})

	t.Run("concurrent writes keep every change", func(t *testing.T) {
		t.Parallel()
		a, _, _ := newAgent(t, &RunnerMock{})
		const n = 20
		retry := func(read string, write func(version string) query.Query) {
			for {
				out, err := a.answer(t.Context(), query.Query{Name: read})
				if err != nil {
					t.Error(err)
					return
				}
				if _, err := a.answer(t.Context(), write(versionIn(t, out))); err == nil {
					return
				} else if !strings.Contains(err.Error(), "読み直して") {
					t.Error(err)
					return
				}
			}
		}
		var wg sync.WaitGroup
		for i := range n {
			id := fmt.Sprintf("番号%02d", i)
			wg.Go(func() {
				if err := a.files.notes.Append("判定"+id, a.now()); err != nil {
					t.Error(err)
				}
			})
			wg.Go(func() {
				retry(query.Notes, func(version string) query.Query {
					return queryOf(query.EditNotes, query.EditNotesArgs{Version: version, New: "好み" + id})
				})
			})
			wg.Go(func() {
				retry(query.RoutineItems, func(version string) query.Query {
					return queryOf(query.AddRoutine, query.AddRoutineArgs{Version: version, Routine: config.Routine{Name: id, Every: time.Hour, Prompt: "p"}})
				})
			})
		}
		wg.Wait()
		notes, routines := readBack(t, a.files.notes.Path), readBack(t, a.cfg.RoutinesPath())
		for i := range n {
			id := fmt.Sprintf("番号%02d", i)
			if !strings.Contains(notes, "判定"+id) || !strings.Contains(notes, "好み"+id) || !strings.Contains(routines, id) {
				t.Errorf("%s is lost", id)
			}
		}
	})

	t.Run("others cannot edit files", func(t *testing.T) {
		t.Parallel()
		a, _, _ := newAgent(t, &RunnerMock{})
		v := versionIn(t, ask(t, a, query.Query{Name: query.Notes}))
		queries := []query.Query{
			{Name: query.Notes},
			queryOf(query.EditNotes, query.EditNotesArgs{Version: v, New: "x"}),
			{Name: query.RoutineItems},
			queryOf(query.AddRoutine, query.AddRoutineArgs{Version: v, Routine: config.Routine{Name: "a", Every: time.Hour, Prompt: "p"}}),
			queryOf(query.ChangeRoutine, query.ChangeRoutineArgs{Version: v, Number: 1, Routine: config.Routine{Prompt: "p"}}),
			queryOf(query.RemoveRoutine, query.RemoveRoutineArgs{Version: v, Number: 1}),
		}
		refused := func(when string, turn string) {
			t.Helper()
			for _, q := range queries {
				q.Turn = turn
				if _, err := a.answer(t.Context(), q); err == nil || !strings.Contains(err.Error(), "チャンネルの会話") {
					t.Errorf("%s: %s: err=%v", when, q.Name, err)
				}
			}
		}
		channel := a.talks.turns.begin(inChannel, "")
		refused("channel", channel.key)
		refused("channel without the key", "")
		routine := a.talks.turns.begin(notTalking, "監視")
		ask(t, a, in(routine, query.Query{Name: query.Notes}))
		a.talks.turns.end(channel)
		refused("ended channel", channel.key)
		dm := a.talks.turns.begin(inDM, "")
		for _, turn := range []*turn{routine, dm, {}} {
			v = versionIn(t, ask(t, a, in(turn, query.Query{Name: query.Notes})))
			ask(t, a, in(turn, queryOf(query.EditNotes, query.EditNotesArgs{Version: v, New: "x"})))
		}
	})

	t.Run("execution and DM handoff may use the notes while a channel talks", func(t *testing.T) {
		t.Parallel()
		a, _, _ := newAgent(t, &RunnerMock{})
		a.talks.turns.talk(talk.Channel("c9"))
		for _, turn := range []*turn{a.talks.turns.beginItem(store.Item{ID: 1}), a.talks.turns.beginHandoff(talk.OwnerDM)} {
			ask(t, a, in(turn, query.Query{Name: query.Notes}))
			ask(t, a, in(turn, query.Query{Name: query.Board}))
			for _, q := range []query.Query{releaseQuery(), queryOf(query.Close, query.CloseArgs{ItemID: 1, Reason: "x"}), queryOf(query.Resend, query.ResendArgs{All: true})} {
				if _, err := a.answer(t.Context(), in(turn, q)); err == nil {
					t.Errorf("%s could use %s", turn.name, q.Name)
				}
			}
		}
		if _, err := a.answer(t.Context(), in(a.talks.turns.beginHandoff(talk.Channel("c9")), query.Query{Name: query.Notes})); err == nil {
			t.Error("a channel handoff could read the notes")
		}
	})

	t.Run("routines", func(t *testing.T) {
		t.Parallel()
		a, _, _ := newAgent(t, &RunnerMock{})
		a.cfg.Routines = []config.Routine{{Name: "mail", Every: 4 * time.Hour, Prompt: "p"}}
		v := versionIn(t, ask(t, a, query.Query{Name: query.RoutineItems}))
		v = versionIn(t, ask(t, a, queryOf(query.AddRoutine, query.AddRoutineArgs{Version: v, Routine: config.Routine{Name: "朝", At: "09:00", Prompt: "p"}})))
		v = versionIn(t, ask(t, a, queryOf(query.AddRoutine, query.AddRoutineArgs{Version: v, Routine: config.Routine{Name: "監視", Every: time.Hour, Prompt: "済み: 3"}})))
		v = versionIn(t, ask(t, a, queryOf(query.ChangeRoutine, query.ChangeRoutineArgs{Version: v, Number: 2, Current: "監視", Routine: config.Routine{Prompt: "済み: 4"}})))
		if out := ask(t, a, queryOf(query.RemoveRoutine, query.RemoveRoutineArgs{Version: v, Number: 1, Current: "朝"})); strings.Contains(out, versionLabel) || !strings.Contains(out, "routines file") {
			t.Errorf("numbers have moved, so the version must be read again: %s", out)
		}
		v = versionIn(t, ask(t, a, query.Query{Name: query.RoutineItems}))
		if out := ask(t, a, query.Query{Name: query.RoutineItems}); !strings.Contains(out, "## 1\n") || !strings.Contains(out, "済み: 4") || strings.Contains(out, "朝") || versionIn(t, out) != v {
			t.Errorf("out=%s", out)
		}
		before := readBack(t, a.cfg.RoutinesPath())
		for _, q := range []query.Query{
			queryOf(query.AddRoutine, query.AddRoutineArgs{Version: v, Routine: config.Routine{Name: "短い", Every: time.Minute, Prompt: "p"}}),
			queryOf(query.AddRoutine, query.AddRoutineArgs{Version: v, Routine: config.Routine{Name: "監視", Every: time.Hour, Prompt: "重なり"}}),
			queryOf(query.AddRoutine, query.AddRoutineArgs{Version: v, Routine: config.Routine{Name: "mail", Every: 4 * time.Hour, Prompt: "設定と重なる"}}),
			queryOf(query.ChangeRoutine, query.ChangeRoutineArgs{Version: v, Number: 1, Current: "監視", Routine: config.Routine{Name: "mail", Every: 4 * time.Hour}}),
			queryOf(query.ChangeRoutine, query.ChangeRoutineArgs{Version: v, Number: 1, Current: "監視", Routine: config.Routine{At: "25:00"}}),
			queryOf(query.ChangeRoutine, query.ChangeRoutineArgs{Version: v, Number: 1, Current: "監視"}),
			queryOf(query.ChangeRoutine, query.ChangeRoutineArgs{Version: v, Number: 1, Current: "朝", Routine: config.Routine{Prompt: "p"}}),
			queryOf(query.RemoveRoutine, query.RemoveRoutineArgs{Version: v, Number: 1, Current: "朝"}),
			queryOf(query.ChangeRoutine, query.ChangeRoutineArgs{Version: v, Number: 2, Routine: config.Routine{Prompt: "p"}}),
			queryOf(query.RemoveRoutine, query.RemoveRoutineArgs{Version: v, Number: 2}),
		} {
			if _, err := a.answer(t.Context(), q); err == nil {
				t.Errorf("must be refused: %s %s", q.Name, q.Args)
			}
		}
		if got := readBack(t, a.cfg.RoutinesPath()); got != before {
			t.Errorf("routines=%q want %q", got, before)
		}
	})
}

func TestAssistant_checkRoutine(t *testing.T) {
	t.Parallel()
	a, _, _ := newAgent(t, &RunnerMock{})
	writeFile(t, a.cfg.RoutinesPath(), "- {name: 壊れた, every: 30min, prompt: p}\n- {name: 曜日, at: \"9:00\", days: [mon], prompt: p}\n")
	v := versionIn(t, ask(t, a, query.Query{Name: query.RoutineItems}))
	ask(t, a, queryOf(query.ChangeRoutine, query.ChangeRoutineArgs{Version: v, Number: 1, Current: "壊れた", Routine: config.Routine{Every: 30 * time.Minute}}))
	if rs, skipped := a.routines(); len(rs) != 1 || len(skipped) != 1 {
		t.Errorf("routines=%v skipped=%v", rs, skipped)
	}
}

func Test_showFile(t *testing.T) {
	t.Parallel()
	a, _, _ := newAgent(t, &RunnerMock{})
	a.files.notes.Path = t.TempDir()
	writeFile(t, a.cfg.RoutinesPath(), "- name: a: b\n")
	for _, name := range []string{query.Notes, query.RoutineItems} {
		if out, err := a.answer(t.Context(), query.Query{Name: name}); err == nil {
			t.Errorf("%s: out=%q", name, out)
		}
	}
}

func TestAssistant_showRoutineItems(t *testing.T) {
	t.Parallel()
	a, _, _ := newAgent(t, &RunnerMock{})
	writeFile(t, a.cfg.RoutinesPath(), "-\n- {name: a, every: 1h, prompt: p}\n- {name: b, every: 1h, prompt: p}\n")
	out := ask(t, a, query.Query{Name: query.RoutineItems})
	if !strings.Contains(out, "## 1\n{name: a") || strings.Contains(out, "## 3") {
		t.Errorf("out=%s", out)
	}
	change := query.ChangeRoutineArgs{Version: versionIn(t, out), Number: 2, Current: "b", Routine: config.Routine{Every: time.Minute}}
	if _, err := a.answer(t.Context(), queryOf(query.ChangeRoutine, change)); err == nil {
		t.Error("an invalid routine was written")
	}
	change.Routine.Every = 2 * time.Hour
	ask(t, a, queryOf(query.ChangeRoutine, change))
	if rs, skipped := a.routines(); len(rs) != 2 || rs[1].Every != 2*time.Hour || len(skipped) != 0 {
		t.Errorf("routines=%v skipped=%v", rs, skipped)
	}
}

func TestAssistant_changeRoutine(t *testing.T) {
	t.Parallel()
	a, _, _ := newAgent(t, &RunnerMock{})
	file := "- {name: a, every: 1h, prompt: p}\n"
	writeFile(t, a.cfg.RoutinesPath(), file)
	for _, r := range []config.Routine{{AfterGap: time.Hour, At: "09:00"}, {Every: time.Hour, AfterGap: time.Hour}} {
		if _, err := a.changeRoutine(query.ChangeRoutineArgs{Version: sharedfile.Version([]byte(file)), Number: 1, Current: "a", Routine: r}); err == nil || !strings.Contains(err.Error(), "exactly one") {
			t.Errorf("%+v: err=%v", r, err)
		}
	}
}

func FuzzReplaceOnce(f *testing.F) {
	for _, from := range []string{"", "一件目", "- 済\n- 済\n", "済"} {
		f.Add("# 知見\n- 一件目\n- 済\n- 済\n- 済", from, "直した")
	}
	f.Fuzz(func(t *testing.T, text, from, to string) {
		if from == to {
			return
		}
		out, err := replaceOnce(text, from, to)
		want, places := endLine(text)+to, 1
		if from != "" {
			places = 0
			for i := range len(text) {
				if rest, ok := strings.CutPrefix(text[i:], from); ok {
					want = text[:i] + to + rest
					places++
				}
			}
		}
		if (err == nil) != (places == 1) {
			t.Fatalf("%q is at %d places in %q: %v", from, places, text, err)
		}
		if got := string(out); err == nil && got != want && got != want+"\n" {
			t.Errorf("replaced %q with %q in %q: got %q want %q", from, to, text, got, want)
		}
	})
}
