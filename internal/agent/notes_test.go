package agent

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestNotesFile(t *testing.T) {
	a, _, _ := newAgent(t, &RunnerMock{})
	a.now = func() time.Time { return time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC) }
	if got := a.notes.read(); got != "" {
		t.Errorf("no file: %q", got)
	}
	for _, l := range []string{"一\n件目", "二件目"} {
		if err := a.AppendNote(l); err != nil {
			t.Fatal(err)
		}
	}
	if got, want := a.notes.read(), "# 知見\n\n# 判定の記録\n\n- 01/02 一 件目\n- 01/02 二件目\n"; got != want {
		t.Errorf("notes=%q", got)
	}
	if info, err := os.Stat(a.notes.path); err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("mode: %v %v", info, err)
	}
	a.notes.path = t.TempDir()
	if err := a.AppendNote("x"); err == nil {
		t.Error("want error for a directory")
	}
}

func TestLongNotesKeepHeadAndTail(t *testing.T) {
	n := noteFile{sharedFile{path: filepath.Join(t.TempDir(), "notes.md")}}
	whole := strings.Repeat("頭", 4000) + strings.Repeat("尾", 8000)
	writeFile(t, n.path, whole)
	if n.read() != whole {
		t.Error("notes within the limit must be whole")
	}
	writeFile(t, n.path, strings.Repeat("頭", 4000)+"中"+strings.Repeat("尾", 8000))
	if got := n.read(); got != strings.Repeat("頭", 4000)+"\n…（中略）…\n"+strings.Repeat("尾", 8000) {
		t.Errorf("length=%d", len([]rune(got)))
	}
}
