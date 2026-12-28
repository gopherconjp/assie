package digest

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/gopherconjp/assie/internal/adapter/claude/prompt"
	"github.com/gopherconjp/assie/internal/app/config"
)

func TestDigest_runMaterials(t *testing.T) {
	t.Parallel()
	t.Run("outputs", func(t *testing.T) {
		t.Parallel()
		a, _, _ := newDigest(t, &RunnerMock{})
		a.Config.ContextCommands = []config.ContextCommand{{Name: "ok", Run: []string{"cat", "f"}}, {Name: "long", Run: []string{"cat", "long"}}, {Name: "full", Run: []string{"cat", "full"}}, {Name: "ng", Run: []string{"false"}}}
		writeFile(t, filepath.Join(a.Config.Workdir, "f"), "中身")
		writeFile(t, filepath.Join(a.Config.Workdir, "long"), strings.Repeat("あ", 20000+1))
		writeFile(t, filepath.Join(a.Config.Workdir, "full"), strings.Repeat("あ", 20000))
		got := a.runMaterials(t.Context())
		if got["ok"] != "中身" || got["ng"] != "（取得に失敗: exit status 1）" {
			t.Errorf("materials: %q %q", got["ok"], got["ng"])
		}
		if got["long"] != strings.Repeat("あ", 20000)+"\n…（以下略）" || got["full"] != strings.Repeat("あ", 20000) {
			t.Errorf("lengths: %d %d", len(got["long"]), len(got["full"]))
		}
	})

	t.Run("reflector gets configured materials", func(t *testing.T) {
		t.Parallel()
		llm := replies(structured(t, prompt.ReflectorOutput{}), nil)
		a, _, _ := newDigest(t, llm)
		a.Config.Workdir = t.TempDir()
		a.Config.ContextCommands = []config.ContextCommand{{Name: "issues", Run: []string{"cat", "f"}}}
		writeFile(t, filepath.Join(a.Config.Workdir, "f"), "課題の一覧")
		if _, err := a.reflect(t.Context(), "", nil, nil); err != nil {
			t.Fatal(err)
		}
		if p := reqs(llm)[0].Prompt; !strings.Contains(p, "issues") || !strings.Contains(p, "課題の一覧") {
			t.Errorf("prompt=%s", p)
		}
	})
}
