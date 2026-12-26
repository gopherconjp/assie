package assistant

import (
	"bytes"
	"log/slog"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func Test_permissionFile_reload(t *testing.T) {
	t.Parallel()
	t.Run("keeps last read values", func(t *testing.T) {
		t.Parallel()
		var log bytes.Buffer
		p := permissionFile{path: filepath.Join(t.TempDir(), "config.yaml"), log: slog.New(slog.NewTextHandler(&log, nil)), allowed: []string{"Glob"}, mode: "plan"}
		check := func(name string, read func() ([]string, string), wantAllowed []string, wantMode string) {
			t.Helper()
			if allowed, mode := read(); !slices.Equal(allowed, wantAllowed) || mode != wantMode {
				t.Errorf("%s: %q %q", name, allowed, mode)
			}
		}
		check("no file", p.reload, []string{"Glob"}, "plan")
		if n := strings.Count(log.String(), "reload config"); n != 1 {
			t.Errorf("a failed read must be logged once: %s", log.String())
		}
		writeFile(t, p.path, "discord:\n  guild_id: g\n  owner_id: o\nclaude:\n  workdir: /w\n  allowed_tools: [Read, Grep]\n  permission_mode: acceptEdits\n")
		check("last does not read the file", p.last, []string{"Glob"}, "plan")
		check("reload", p.reload, []string{"Read", "Grep"}, "acceptEdits")
		check("last after reload", p.last, []string{"Read", "Grep"}, "acceptEdits")
		writeFile(t, p.path, "discord: [broken")
		check("broken file", p.reload, []string{"Read", "Grep"}, "acceptEdits")
		if n := strings.Count(log.String(), "reload config"); n != 2 {
			t.Errorf("a broken file must be logged: %s", log.String())
		}
	})

	t.Run("without path is not read", func(t *testing.T) {
		t.Parallel()
		var log bytes.Buffer
		p := permissionFile{log: slog.New(slog.NewTextHandler(&log, nil)), allowed: []string{"Read"}, mode: "plan"}
		if allowed, mode := p.reload(); !slices.Equal(allowed, []string{"Read"}) || mode != "plan" || log.Len() != 0 {
			t.Errorf("%q %q log=%s", allowed, mode, log.String())
		}
	})
}
