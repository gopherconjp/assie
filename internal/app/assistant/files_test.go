package assistant

import (
	"testing"

	"github.com/gopherconjp/assie/internal/adapter/claude/prompt"
)

func Test_files_principles(t *testing.T) {
	t.Parallel()
	a, _, _ := newAgent(t, &RunnerMock{})
	if got := a.files.principles(); got != prompt.DefaultPrinciples {
		t.Errorf("no file: principles=%q", got)
	}
	for _, c := range []struct{ given, want string }{{" \n", prompt.DefaultPrinciples}, {"原則", "原則"}, {"a", "a"}} {
		writeFile(t, a.files.principlesPath, c.given)
		if got := a.files.principles(); got != c.want {
			t.Errorf("%q: principles=%q", c.given, got)
		}
	}
}
