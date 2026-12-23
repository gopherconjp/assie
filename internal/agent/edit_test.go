package agent

import (
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gopherconjp/assie/internal/config"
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

func TestEditNotes(t *testing.T) {
	a, _, _ := newAgent(t, &RunnerMock{})
	v := versionIn(t, ask(t, a, Query{Name: QueryNotes}))
	for _, c := range []struct{ old, new, want string }{
		{"", "# 知見", "# 知見\n"},
		{"", "- 好み: 短く\n", "# 知見\n- 好み: 短く\n"},
		{"短く", "長く", "# 知見\n- 好み: 長く\n"},
		{"- 好み: 長く\n", "", "# 知見\n"},
	} {
		v = versionIn(t, ask(t, a, Query{Name: QueryEditNotes, Version: v, Old: c.old, New: c.new}))
		if got := readBack(t, a.notes.path); got != c.want {
			t.Errorf("notes=%q want %q", got, c.want)
		}
	}
	if out := ask(t, a, Query{Name: QueryNotes}); versionIn(t, out) != v || !strings.HasSuffix(out, "# 知見\n") {
		t.Errorf("out=%q", out)
	}
	writeFile(t, a.notes.path, "同じ\n同じ\n")
	v = versionIn(t, ask(t, a, Query{Name: QueryNotes}))
	for _, c := range []struct{ old, new string }{{"同じ", "x"}, {"ない", "x"}, {"", ""}} {
		if _, err := a.answer(t.Context(), Query{Name: QueryEditNotes, Version: v, Old: c.old, New: c.new}); err == nil {
			t.Errorf("%q must be refused", c.old)
		}
	}
	if got := readBack(t, a.notes.path); got != "同じ\n同じ\n" {
		t.Errorf("notes=%q", got)
	}
}

func TestEditsFromAnOldVersionAreRefused(t *testing.T) {
	a, _, _ := newAgent(t, &RunnerMock{})
	const routines = "- {name: 手で足した, every: 1h, prompt: p}\n"
	added := config.Routine{Name: "追加", Every: time.Hour, Prompt: "p"}
	notes := versionIn(t, ask(t, a, Query{Name: QueryNotes}))
	file := versionIn(t, ask(t, a, Query{Name: QueryRoutineItems}))
	if err := a.AppendNote("判定"); err != nil {
		t.Fatal(err)
	}
	writeFile(t, a.cfg.RoutinesPath(), routines)
	for _, q := range []Query{
		{Name: QueryEditNotes, Version: notes, New: "x"},
		{Name: QueryEditNotes, New: "x"},
		{Name: QueryAddRoutine, Version: file, Routine: added},
		{Name: QueryChangeRoutine, Version: file, Number: 1, Routine: added},
		{Name: QueryRemoveRoutine, Version: file, Number: 1},
	} {
		if _, err := a.answer(t.Context(), q); err == nil || !strings.Contains(err.Error(), "読み直して") {
			t.Errorf("%s: err=%v", q.Name, err)
		}
	}
	if got := readBack(t, a.notes.path); !strings.Contains(got, "判定") || strings.Contains(got, "x") {
		t.Errorf("notes=%q", got)
	}
	if got := readBack(t, a.cfg.RoutinesPath()); got != routines {
		t.Errorf("routines=%q", got)
	}
}

func TestConcurrentWritesKeepEveryChange(t *testing.T) {
	a, _, _ := newAgent(t, &RunnerMock{})
	const n = 20
	retry := func(read string, write Query) {
		for {
			out, err := a.answer(t.Context(), Query{Name: read})
			if err != nil {
				t.Error(err)
				return
			}
			write.Version = versionIn(t, out)
			if _, err := a.answer(t.Context(), write); err == nil {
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
			if err := a.AppendNote("判定" + id); err != nil {
				t.Error(err)
			}
		})
		wg.Go(func() { retry(QueryNotes, Query{Name: QueryEditNotes, New: "好み" + id}) })
		wg.Go(func() {
			retry(QueryRoutineItems, Query{Name: QueryAddRoutine, Routine: config.Routine{Name: id, Every: time.Hour, Prompt: "p"}})
		})
	}
	wg.Wait()
	notes, routines := readBack(t, a.notes.path), readBack(t, a.cfg.RoutinesPath())
	for i := range n {
		id := fmt.Sprintf("番号%02d", i)
		if !strings.Contains(notes, "判定"+id) || !strings.Contains(notes, "好み"+id) || !strings.Contains(routines, id) {
			t.Errorf("%s is lost", id)
		}
	}
}

func TestOthersCannotEditFiles(t *testing.T) {
	a, _, _ := newAgent(t, &RunnerMock{})
	v := versionIn(t, ask(t, a, Query{Name: QueryNotes}))
	queries := []Query{
		{Name: QueryNotes},
		{Name: QueryEditNotes, Version: v, New: "x"},
		{Name: QueryRoutineItems},
		{Name: QueryAddRoutine, Version: v, Routine: config.Routine{Name: "a", Every: time.Hour, Prompt: "p"}},
		{Name: QueryChangeRoutine, Version: v, Number: 1, Routine: config.Routine{Prompt: "p"}},
		{Name: QueryRemoveRoutine, Version: v, Number: 1},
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
	channel := a.turns.begin(inChannel, "")
	refused("channel", channel.key)
	refused("channel without the key", "")
	routine := a.turns.begin(notTalking, "監視")
	ask(t, a, in(routine, Query{Name: QueryNotes}))
	a.turns.end(channel)
	refused("ended channel", channel.key)
	dm := a.turns.begin(inDM, "")
	for _, turn := range []*turn{routine, dm, {}} {
		v = versionIn(t, ask(t, a, in(turn, Query{Name: QueryNotes})))
		ask(t, a, in(turn, Query{Name: QueryEditNotes, Version: v, New: "x"}))
	}
}

func TestEditRoutines(t *testing.T) {
	a, _, _ := newAgent(t, &RunnerMock{})
	a.cfg.Routines = []config.Routine{{Name: "mail", Every: 4 * time.Hour, Prompt: "p"}}
	v := versionIn(t, ask(t, a, Query{Name: QueryRoutineItems}))
	for _, q := range []Query{
		{Name: QueryAddRoutine, Routine: config.Routine{Name: "朝", At: "09:00", Prompt: "p"}},
		{Name: QueryAddRoutine, Routine: config.Routine{Name: "監視", Every: time.Hour, Prompt: "済み: 3"}},
		{Name: QueryChangeRoutine, Number: 2, Routine: config.Routine{Prompt: "済み: 4"}},
		{Name: QueryRemoveRoutine, Number: 1},
	} {
		q.Version = v
		v = versionIn(t, ask(t, a, q))
	}
	if out := ask(t, a, Query{Name: QueryRoutineItems}); !strings.Contains(out, "## 1\n") || !strings.Contains(out, "済み: 4") || strings.Contains(out, "朝") || versionIn(t, out) != v {
		t.Errorf("out=%s", out)
	}
	before := readBack(t, a.cfg.RoutinesPath())
	for _, q := range []Query{
		{Name: QueryAddRoutine, Routine: config.Routine{Name: "短い", Every: time.Minute, Prompt: "p"}},
		{Name: QueryAddRoutine, Routine: config.Routine{Name: "監視", Every: time.Hour, Prompt: "重なり"}},
		{Name: QueryAddRoutine, Routine: config.Routine{Name: "mail", Every: 4 * time.Hour, Prompt: "設定と重なる"}},
		{Name: QueryChangeRoutine, Number: 1, Routine: config.Routine{Name: "mail", Every: 4 * time.Hour}},
		{Name: QueryChangeRoutine, Number: 1, Routine: config.Routine{At: "25:00"}},
		{Name: QueryChangeRoutine, Number: 1},
		{Name: QueryChangeRoutine, Number: 2, Routine: config.Routine{Prompt: "p"}},
		{Name: QueryRemoveRoutine, Number: 2},
	} {
		q.Version = v
		if _, err := a.answer(t.Context(), q); err == nil {
			t.Errorf("must be refused: %+v", q)
		}
	}
	if got := readBack(t, a.cfg.RoutinesPath()); got != before {
		t.Errorf("routines=%q want %q", got, before)
	}
}

func TestBrokenRoutineDoesNotBlockOthers(t *testing.T) {
	a, _, _ := newAgent(t, &RunnerMock{})
	writeFile(t, a.cfg.RoutinesPath(), "- {name: 壊れた, every: 30min, prompt: p}\n- {name: 曜日, at: \"9:00\", days: [mon], prompt: p}\n")
	v := versionIn(t, ask(t, a, Query{Name: QueryRoutineItems}))
	ask(t, a, Query{Name: QueryChangeRoutine, Version: v, Number: 1, Routine: config.Routine{Every: 30 * time.Minute}})
	if rs, skipped := a.routines(); len(rs) != 1 || len(skipped) != 1 {
		t.Errorf("routines=%v skipped=%v", rs, skipped)
	}
}

func TestUnreadableFilesAreReported(t *testing.T) {
	a, _, _ := newAgent(t, &RunnerMock{})
	a.notes.path = t.TempDir()
	writeFile(t, a.cfg.RoutinesPath(), "- name: a: b\n")
	for _, name := range []string{QueryNotes, QueryRoutineItems} {
		if out, err := a.answer(t.Context(), Query{Name: name}); err == nil {
			t.Errorf("%s: out=%q", name, out)
		}
	}
}
