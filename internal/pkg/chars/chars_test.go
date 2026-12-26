package chars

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

func TestHidden(t *testing.T) {
	t.Parallel()
	for r, want := range map[rune]bool{'あ': false, ' ': false, '\n': false, '\t': false, '\r': true, 0: true, '\u200d': true, '\u202e': true, '\u2028': true, '\u2029': true, '\u3164': true, '\ufe0f': true, '\U000e0100': true} {
		if got := Hidden(r); got != want {
			t.Errorf("Hidden(%U)=%v want %v", r, got, want)
		}
	}
}

func TestHiddenInProse(t *testing.T) {
	t.Parallel()
	for r, want := range map[rune]bool{'あ': false, '\n': false, '\ufe0d': true, '\ufe0e': false, '\ufe0f': false, '\u202e': true, '\U000e0100': true} {
		if got := HiddenInProse(r); got != want {
			t.Errorf("HiddenInProse(%U)=%v want %v", r, got, want)
		}
	}
}

func TestReveal(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]string{"": "", "あ\n": "あ\n", "\r": `\u000d`, "a\u202eb\U000e0041": `a\u202eb\udb40\udc41`, "\xff\u200b": "\xff" + `\u200b`} {
		if got := Reveal(in, Hidden); got != want {
			t.Errorf("Reveal(%q)=%q want %q", in, got, want)
		}
	}
}
