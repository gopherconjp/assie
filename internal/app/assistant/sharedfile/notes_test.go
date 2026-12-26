package sharedfile

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestNotes_Append(t *testing.T) {
	t.Parallel()
	n := Notes{File{Path: filepath.Join(t.TempDir(), "notes.md")}}
	now := time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC)
	if got := n.Read(); got != "" {
		t.Errorf("no file: %q", got)
	}
	for _, l := range []string{"一\n件目", "二件目"} {
		if err := n.Append(l, now); err != nil {
			t.Fatal(err)
		}
	}
	if got, want := n.Read(), "# 知見\n\n# 判定の記録\n\n- 01/02 一 件目\n- 01/02 二件目\n"; got != want {
		t.Errorf("notes=%q", got)
	}
	if info, err := os.Stat(n.Path); err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("mode: %v %v", info, err)
	}
	n.Path = t.TempDir()
	if err := n.Append("x", now); err == nil {
		t.Error("want error for a directory")
	}
}

func TestNotes_Read(t *testing.T) {
	t.Parallel()
	n := Notes{File{Path: filepath.Join(t.TempDir(), "notes.md")}}
	whole := strings.Repeat("頭", 4000) + strings.Repeat("尾", 8000)
	write := func(s string) {
		t.Helper()
		if err := os.WriteFile(n.Path, []byte(s), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(whole)
	if n.Read() != whole {
		t.Error("notes within the limit must be whole")
	}
	write(strings.Repeat("頭", 4000) + "中" + strings.Repeat("尾", 8000))
	if got := n.Read(); got != strings.Repeat("頭", 4000)+"\n…（中略）…\n"+strings.Repeat("尾", 8000) {
		t.Errorf("length=%d", len([]rune(got)))
	}
}
