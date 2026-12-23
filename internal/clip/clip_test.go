package clip

import "testing"

func TestFit(t *testing.T) {
	for _, c := range []struct {
		in, want string
	}{{"あい", "あい"}, {"あいう", "あいう"}, {"あいうえ", "あい…"}} {
		if got := Fit(c.in, 3); got != c.want {
			t.Errorf("Fit(%q)=%q want %q", c.in, got, c.want)
		}
	}
}

func TestCutAndMark(t *testing.T) {
	for in, want := range map[string]string{"あ": "あ", "あい": "あい", "あいう": "あい（略）"} {
		if got := CutAndMark(in, 2, "（略）"); got != want {
			t.Errorf("CutAndMark(%q)=%q want %q", in, got, want)
		}
	}
}
