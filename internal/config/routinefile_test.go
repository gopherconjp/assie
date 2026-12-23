package config

import (
	"slices"
	"strings"
	"testing"
	"time"
)

const handWritten = `# 手で書いた説明
- name: 朝の確認
  at: "09:00"
  days: [1, 5]
  # 進み具合
  prompt: |
    予定を見る
    済み: 3
- {name: 監視, every: 1h, prompt: CI を見る} # 終わったら消す
`

func names(t *testing.T, b []byte) []string {
	t.Helper()
	rs, err := ParseRoutines(b)
	if err != nil {
		t.Fatalf("%v: %s", err, b)
	}
	out := make([]string, len(rs))
	for i, r := range rs {
		if _, err := r.Schedule(); err != nil {
			t.Errorf("routine %d: %v", i+1, err)
		}
		out[i] = r.Name
	}
	return out
}

func TestAddRoutineKeepsWhatIsWritten(t *testing.T) {
	added := Routine{Name: "yes", At: "21:00", Days: []int{0, 6}, Prompt: "一行目\n二行目: x"}
	for _, before := range []string{"", "[]\n", "# 説明だけ", handWritten} {
		out, err := AddRoutine([]byte(before), added)
		if err != nil {
			t.Fatalf("%q: %v", before, err)
		}
		if got := names(t, out); got[len(got)-1] != "yes" || len(got) != strings.Count(before, "name:")+1 {
			t.Errorf("names=%q", got)
		}
		rs, _ := ParseRoutines(out)
		if got := rs[len(rs)-1]; got.At != added.At || !slices.Equal(got.Days, added.Days) || got.Prompt != added.Prompt || got.Every != 0 {
			t.Errorf("added=%+v", got)
		}
		for line := range strings.Lines(before) {
			if _, comment, ok := strings.Cut(line, "#"); ok && !strings.Contains(string(out), strings.TrimSpace(comment)) {
				t.Errorf("lost comment %q: %s", comment, out)
			}
		}
	}
}

func TestChangeRoutineTouchesOnlyWhatIsGiven(t *testing.T) {
	for _, c := range []struct {
		number int
		change Routine
		want   Routine
	}{
		{1, Routine{Prompt: "済み: 4"}, Routine{Name: "朝の確認", At: "09:00", Days: []int{1, 5}, Prompt: "済み: 4"}},
		{1, Routine{At: "10:00"}, Routine{Name: "朝の確認", At: "10:00", Days: []int{1, 5}, Prompt: "予定を見る\n済み: 3\n"}},
		{1, Routine{Every: 4 * time.Hour}, Routine{Name: "朝の確認", Every: 4 * time.Hour, Prompt: "予定を見る\n済み: 3\n"}},
		{2, Routine{Every: 5*time.Minute + 30*time.Second}, Routine{Name: "監視", Every: 5*time.Minute + 30*time.Second, Prompt: "CI を見る"}},
		{2, Routine{Name: "見張り", At: "12:30", Days: []int{2}}, Routine{Name: "見張り", At: "12:30", Days: []int{2}, Prompt: "CI を見る"}},
	} {
		out, err := ChangeRoutine([]byte(handWritten), c.number, c.change)
		if err != nil {
			t.Fatal(err)
		}
		names(t, out)
		rs, _ := ParseRoutines(out)
		got, w := rs[c.number-1], c.want
		if len(rs) != 2 || got.Name != w.Name || got.Every != w.Every || got.At != w.At || !slices.Equal(got.Days, w.Days) || got.Prompt != w.Prompt {
			t.Errorf("got %+v, want %+v", got, w)
		}
		if !strings.Contains(string(out), "# 手で書いた説明") {
			t.Errorf("lost the comment: %s", out)
		}
	}
}

func TestRemoveRoutine(t *testing.T) {
	out, err := RemoveRoutine([]byte(handWritten), 1)
	if err != nil {
		t.Fatal(err)
	}
	if got := names(t, out); !slices.Equal(got, []string{"監視"}) {
		t.Errorf("names=%q", got)
	}
	if out, err = RemoveRoutine(out, 1); err != nil || len(names(t, out)) != 0 {
		t.Errorf("out=%q err=%v", out, err)
	}
}

func TestRoutineItemsShowTheFileAsWritten(t *testing.T) {
	items, err := RoutineItems([]byte("- {name: 壊れた, every: 30min, prompt: p}\n- name: b\n  prompt: q\n"))
	if err != nil || len(items) != 2 || !strings.Contains(items[0], "30min") || !strings.Contains(items[1], "prompt: q") {
		t.Errorf("items=%q err=%v", items, err)
	}
	if items, err := RoutineItems(nil); err != nil || len(items) != 0 {
		t.Errorf("items=%q err=%v", items, err)
	}
}

func TestRoutineFilesThatCannotBeEdited(t *testing.T) {
	add := func(b []byte) ([]byte, error) {
		return AddRoutine(b, Routine{Name: "a", Every: time.Hour, Prompt: "p"})
	}
	remove := func(n int) func([]byte) ([]byte, error) {
		return func(b []byte) ([]byte, error) { return RemoveRoutine(b, n) }
	}
	change := func(b []byte) ([]byte, error) { return ChangeRoutine(b, 1, Routine{Prompt: "p"}) }
	for _, c := range []struct {
		body string
		edit func([]byte) ([]byte, error)
	}{
		{"- name: a: b\n", add},
		{"name: a\n", add},
		{"- {name: b}\n---\n- {name: c}\n", add},
		{"- 文字\n", change},
		{handWritten, remove(0)},
		{handWritten, remove(3)},
		{"- &a {name: a, every: 1h, prompt: p}\n- *a\n", remove(1)},
	} {
		if out, err := c.edit([]byte(c.body)); err == nil || out != nil {
			t.Errorf("%q: out=%q", c.body, out)
		}
	}
}
