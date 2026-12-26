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

func TestAddRoutine(t *testing.T) {
	t.Parallel()
	t.Run("keeps what is written", func(t *testing.T) {
		t.Parallel()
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
	})

	t.Run("files that cannot be edited", func(t *testing.T) {
		t.Parallel()
		for _, body := range []string{
			"- name: a: b\n",
			"name: a\n",
			"- {name: b}\n---\n- {name: c}\n",
		} {
			if out, err := AddRoutine([]byte(body), Routine{Name: "a", Every: time.Hour, Prompt: "p"}); err == nil || out != nil {
				t.Errorf("%q: out=%q", body, out)
			}
		}
	})
}

func TestChangeRoutine(t *testing.T) {
	t.Parallel()
	t.Run("touches only what is given", func(t *testing.T) {
		t.Parallel()
		names := []string{"朝の確認", "監視", "復帰"}
		file := handWritten + "- {name: 復帰, after_gap: 1h, prompt: 続き}\n"
		for _, c := range []struct {
			number int
			change Routine
			want   Routine
		}{
			{1, Routine{Prompt: "済み: 4"}, Routine{Name: "朝の確認", At: "09:00", Days: []int{1, 5}, Prompt: "済み: 4"}},
			{1, Routine{At: "10:00"}, Routine{Name: "朝の確認", At: "10:00", Days: []int{1, 5}, Prompt: "予定を見る\n済み: 3\n"}},
			{1, Routine{Every: 4 * time.Hour}, Routine{Name: "朝の確認", Every: 4 * time.Hour, Prompt: "予定を見る\n済み: 3\n"}},
			{2, Routine{Every: 5*time.Minute + 30*time.Second}, Routine{Name: "監視", Every: 5*time.Minute + 30*time.Second, Prompt: "CI を見る"}},
			{1, Routine{AfterGap: 30 * time.Minute}, Routine{Name: "朝の確認", AfterGap: 30 * time.Minute, Prompt: "予定を見る\n済み: 3\n"}},
			{2, Routine{AfterGap: 30 * time.Minute}, Routine{Name: "監視", AfterGap: 30 * time.Minute, Prompt: "CI を見る"}},
			{3, Routine{Every: time.Hour}, Routine{Name: "復帰", Every: time.Hour, Prompt: "続き"}},
			{3, Routine{At: "10:00"}, Routine{Name: "復帰", At: "10:00", Prompt: "続き"}},
			{3, Routine{Prompt: "まとめ"}, Routine{Name: "復帰", AfterGap: time.Hour, Prompt: "まとめ"}},
			{2, Routine{Name: "見張り", At: "12:30", Days: []int{2}}, Routine{Name: "見張り", At: "12:30", Days: []int{2}, Prompt: "CI を見る"}},
		} {
			out, err := ChangeRoutine([]byte(file), c.number, names[c.number-1], c.change)
			if err != nil {
				t.Fatal(err)
			}
			rs, _ := ParseRoutines(out)
			if len(rs) != 3 || !sameRoutine(c.want, rs[c.number-1]) {
				t.Errorf("got %+v, want %+v", rs, c.want)
			}
			if !strings.Contains(string(out), "# 手で書いた説明") {
				t.Errorf("lost the comment: %s", out)
			}
		}
	})

	t.Run("files that cannot be edited", func(t *testing.T) {
		t.Parallel()
		for _, c := range []struct {
			body  string
			given Routine
		}{
			{"- 文字\n", Routine{Prompt: "p"}},
			{"- name: \"\"\n  every: 2h\n  prompt: >\n    fold\n    ed\n\n      more\n    back\n", Routine{Every: time.Hour}},
			{"- {name: \"\", every: &e 1h, prompt: &p x}\n- {name: b, every: *e, prompt: *p}\n", Routine{Prompt: "p"}},
		} {
			if out, err := ChangeRoutine([]byte(c.body), 1, "", c.given); err == nil || out != nil {
				t.Errorf("%q: out=%q", c.body, out)
			}
		}
	})
}

func TestRemoveRoutine(t *testing.T) {
	t.Parallel()
	t.Run("removes the numbered one", func(t *testing.T) {
		t.Parallel()
		out, err := RemoveRoutine([]byte(handWritten), 1, "朝の確認")
		if err != nil {
			t.Fatal(err)
		}
		if got := names(t, out); !slices.Equal(got, []string{"監視"}) {
			t.Errorf("names=%q", got)
		}
		if out, err = RemoveRoutine(out, 1, "監視"); err != nil || len(names(t, out)) != 0 {
			t.Errorf("out=%q err=%v", out, err)
		}
	})

	t.Run("files that cannot be edited", func(t *testing.T) {
		t.Parallel()
		for _, c := range []struct {
			body    string
			number  int
			current string
		}{
			{"- {name: a, every: 1h, prompt: p}\n- name: 折り畳み\n  every: 2h\n  prompt: >\n    fold\n    ed\n\n      more\n    back\n", 1, "a"},
			{handWritten, 0, ""},
			{handWritten, 3, ""},
			{handWritten, 1, "監視"},
			{"- &a {name: a, every: 1h, prompt: p}\n- *a\n", 1, "a"},
		} {
			if out, err := RemoveRoutine([]byte(c.body), c.number, c.current); err == nil || out != nil {
				t.Errorf("%q: out=%q", c.body, out)
			}
		}
	})
}

func TestRoutineItems(t *testing.T) {
	t.Parallel()
	items, err := RoutineItems([]byte("- {name: 壊れた, every: 30min, prompt: p}\n- name: b\n  prompt: q\n"))
	if err != nil || len(items) != 2 || !strings.Contains(items[0], "30min") || !strings.Contains(items[1], "prompt: q") {
		t.Errorf("items=%q err=%v", items, err)
	}
	if items, err := RoutineItems(nil); err != nil || len(items) != 0 {
		t.Errorf("items=%q err=%v", items, err)
	}
}
