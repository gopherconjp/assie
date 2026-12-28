package digest

import (
	"context"
	"os/exec"
	"time"

	"github.com/gopherconjp/assie/internal/app/config"
	"github.com/gopherconjp/assie/internal/pkg/chars"
)

const (
	maxMaterial       = 20000
	materialTimeout   = 30 * time.Second
	materialWaitDelay = 5 * time.Second
)

type materialCommands struct {
	commands []config.ContextCommand
	dir      string
}

func (d *Digest) materials() *materialCommands {
	return &materialCommands{commands: d.Config.ContextCommands, dir: d.Config.Workdir}
}

func (m *materialCommands) run(untilStop context.Context) map[string]string {
	out := make(map[string]string, len(m.commands))
	for _, cc := range m.commands {
		cctx, cancel := context.WithTimeout(untilStop, materialTimeout)
		cmd := exec.CommandContext(cctx, cc.Run[0], cc.Run[1:]...)
		cmd.Dir = m.dir
		cmd.WaitDelay = materialWaitDelay
		b, err := cmd.Output()
		cancel()
		text := string(b)
		if err != nil {
			text = "（取得に失敗: " + err.Error() + "）"
		}
		out[cc.Name] = chars.CutAndMark(text, maxMaterial, "\n…（以下略）")
	}
	return out
}
