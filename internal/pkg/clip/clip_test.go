package clip

import (
	"strings"
	"testing"
)

func TestFit(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]string{"あい": "あい", "あいう": "あいう", "あいうえ": "あい…"} {
		if got := Fit(in, 3); got != want {
			t.Errorf("Fit(%q)=%q want %q", in, got, want)
		}
	}
}

func TestCutAndMark(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]string{"あ": "あ", "あい": "あい", "あいう": "あい（略）"} {
		if got := CutAndMark(in, 2, "（略）"); got != want {
			t.Errorf("CutAndMark(%q)=%q want %q", in, got, want)
		}
	}
}

func TestOneLine(t *testing.T) {
	t.Parallel()
	limit := strings.Repeat("あ", 200)
	for _, c := range []struct{ in, want string }{{" a\n\tb ", "a b"}, {limit, limit}, {limit + "い", limit + "…"}} {
		if got := OneLine(c.in); got != c.want {
			t.Errorf("OneLine(%q)=%q", c.in, got)
		}
	}
}
