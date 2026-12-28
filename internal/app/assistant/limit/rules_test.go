package limit

import (
	"slices"
	"testing"
)

func TestLimits_dangerousRules(t *testing.T) {
	t.Parallel()
	l := newLimits(t, &fakeMachine{dir: "/claude"})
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

func Test_movedSecretFiles(t *testing.T) {
	t.Setenv("GH_CONFIG_DIR", "")
	t.Setenv("XDG_CONFIG_HOME", "")
	if got := movedSecretFiles(); len(got) != 0 {
		t.Errorf("nothing was moved: %q", got)
	}
}

func Test_optionsFirst(t *testing.T) {
	t.Parallel()
	got := optionsFirst()
	if want := []string{"gh secret *", "gh -* secret *", "gh variable *", "gh -* variable *", "gh issue delete *", "gh -* issue delete *", "gh issue -* delete *", "gh issue artifact delete *"}; !slices.Equal(got[:len(want)], want) {
		t.Errorf("rules=%q", got[:len(want)])
	}
}
