package store

import "testing"

func TestCompareMessageIDs(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		a, b string
		want int
	}{
		{"", "1", -1},
		{"9", "10", -1},
		{"10", "9", 1},
		{"123", "124", -1},
		{"124", "124", 0},
	} {
		if got := CompareMessageIDs(c.a, c.b); got != c.want {
			t.Errorf("CompareMessageIDs(%q,%q)=%d", c.a, c.b, got)
		}
	}
}

func TestState_Advance(t *testing.T) {
	t.Parallel()
	s := State{Cursors: map[string]string{}}
	for _, c := range []struct {
		id    string
		moved bool
		want  string
	}{{"9", true, "9"}, {"9", false, "9"}, {"10", true, "10"}, {"9", false, "10"}} {
		if moved := s.Advance("c", c.id); moved != c.moved || s.Cursors["c"] != c.want {
			t.Errorf("Advance(%q)=%v, cursor %q", c.id, moved, s.Cursors["c"])
		}
	}
}
