package setting

import (
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/gopherconjp/assie/internal/app/store"
)

func TestSettings_Reload(t *testing.T) {
	t.Parallel()
	t.Run("keeps last read values", func(t *testing.T) {
		t.Parallel()
		a, _, _ := newSettings(t, &RunnerMock{})
		log := logOf(a)
		a.Config.Path, a.Config.AllowedTools, a.Config.PermissionMode = filepath.Join(t.TempDir(), "config.yaml"), []string{"Glob"}, "plan"
		check := func(name string, read func() Values, wantAllowed []string, wantMode string) {
			t.Helper()
			if got := read(); !slices.Equal(got.AllowedTools, wantAllowed) || got.Mode != wantMode || got.Model != "opus" {
				t.Errorf("%s: %+v", name, got)
			}
		}
		check("no file", a.Reload, []string{"Glob"}, "plan")
		if n := strings.Count(log.String(), `msg="reload config" err=`); n != 1 {
			t.Errorf("a failed read must be logged once: %s", log)
		}
		writeFile(t, a.Config.Path, "discord:\n  guild_id: g\n  owner_id: o\nclaude:\n  workdir: /w\n  agent_model: haiku\n  allowed_tools: [Read, Grep]\n  permission_mode: acceptEdits\n")
		check("last does not read the file", a.Last, []string{"Glob"}, "plan")
		check("reload", a.Reload, []string{"Read", "Grep"}, "acceptEdits")
		check("last after reload", a.Last, []string{"Read", "Grep"}, "acceptEdits")
		writeFile(t, a.Config.Path, "discord: [broken")
		check("broken file", a.Reload, []string{"Read", "Grep"}, "acceptEdits")
		if n := strings.Count(log.String(), "reload config"); n != 2 {
			t.Errorf("a broken file must be logged: %s", log)
		}
	})

	t.Run("without path is not read", func(t *testing.T) {
		t.Parallel()
		a, _, _ := newSettings(t, &RunnerMock{})
		log := logOf(a)
		a.Config.AllowedTools = []string{"Read"}
		if got := a.Reload(); !slices.Equal(got.AllowedTools, []string{"Read"}) || got.Mode != "default" || log.Len() != 0 {
			t.Errorf("got=%+v log=%s", got, log)
		}
	})
}

func TestSettings_Last(t *testing.T) {
	t.Parallel()
	a, st, _ := newSettings(t, &RunnerMock{})
	a.Config.PermissionMode = "plan"
	for _, c := range []struct {
		model, mode string
		want        Values
	}{
		{"", "", Values{Model: "opus", Mode: "plan"}},
		{"haiku", "auto", Values{Model: "haiku", ModelSwitched: true, Mode: "auto", ModeSwitched: true}},
		{"", "bypassPermissions", Values{Model: "opus", Mode: "plan"}},
		{"", "dontAsk", Values{Model: "opus", Mode: "plan"}},
		{"", "plan", Values{Model: "opus", Mode: "plan"}},
		{"auto", "", Values{Model: "auto", ModelSwitched: true, Mode: "plan"}},
		{"", "x", Values{Model: "opus", Mode: "plan"}},
	} {
		update(t, st, func(s *store.State) { s.AgentModel, s.PermissionMode = c.model, c.mode })
		if got := a.Last(); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%q %q: %+v", c.model, c.mode, got)
		}
	}
}
