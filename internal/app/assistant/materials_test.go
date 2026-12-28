package assistant

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/gopherconjp/assie/internal/adapter/claude/prompt"
	"github.com/gopherconjp/assie/internal/app/config"
)

func Test_materialCommands_run(t *testing.T) {
	t.Parallel()
	t.Run("outputs", func(t *testing.T) {
		t.Parallel()
		m := materialCommands{dir: t.TempDir(), commands: []config.ContextCommand{{Name: "ok", Run: []string{"cat", "f"}}, {Name: "long", Run: []string{"cat", "long"}}, {Name: "full", Run: []string{"cat", "full"}}, {Name: "ng", Run: []string{"false"}}}}
		writeFile(t, filepath.Join(m.dir, "f"), "中身")
		writeFile(t, filepath.Join(m.dir, "long"), strings.Repeat("あ", maxMaterial+1))
		writeFile(t, filepath.Join(m.dir, "full"), strings.Repeat("あ", maxMaterial))
		got := m.run(t.Context())
		if got["ok"] != "中身" || got["ng"] != "（取得に失敗: exit status 1）" {
			t.Errorf("materials: %q %q", got["ok"], got["ng"])
		}
		if got["long"] != strings.Repeat("あ", maxMaterial)+"\n…（以下略）" || got["full"] != strings.Repeat("あ", maxMaterial) {
			t.Errorf("lengths: %d %d", len(got["long"]), len(got["full"]))
		}
	})

	t.Run("reflector gets configured materials", func(t *testing.T) {
		t.Parallel()
		llm := replies(structured(t, prompt.ReflectorOutput{}), nil)
		base, st, chat := newAgent(t, llm)
		cfg := *base.cfg
		cfg.Claude.Workdir = t.TempDir()
		cfg.ContextCommands = []config.ContextCommand{{Name: "issues", Run: []string{"cat", "f"}}}
		writeFile(t, filepath.Join(cfg.Claude.Workdir, "f"), "課題の一覧")
		a := New(&cfg, st, llm, chat, "/bin/assie", base.log)
		if _, err := a.digest.reflect(t.Context(), "", nil, nil); err != nil {
			t.Fatal(err)
		}
		if p := reqs(llm)[0].Prompt; !strings.Contains(p, "issues") || !strings.Contains(p, "課題の一覧") {
			t.Errorf("prompt=%s", p)
		}
	})
}
