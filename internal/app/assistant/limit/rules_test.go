package limit

import (
	"slices"
	"testing"
)

func TestLimits_dangerousRules(t *testing.T) {
	t.Parallel()
	l := newLimits(t)
	own := []string{"Bash(/bin/assie deploy*)", "Bash(/bin/assie daemon*)", "Bash(/bin/assie watch*)"}
	with := l.dangerousRules("/w")
	l.Self = ""
	without := l.dangerousRules("/w")
	if len(without) == 0 || !slices.Equal(with, slices.Concat(without, own)) {
		t.Errorf("with the binary: %q\nwithout: %q", with, without)
	}
	if slices.Contains(without, "Bash( *)") {
		t.Errorf("no rule for an unset claude: %q", without)
	}
}
