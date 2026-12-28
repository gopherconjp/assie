package digest

import (
	"context"
	"os/exec"
	"time"

	"github.com/gopherconjp/assie/internal/pkg/chars"
)

const (
	maxMaterial       = 20000
	materialTimeout   = 30 * time.Second
	materialWaitDelay = 5 * time.Second
)

func (d *Digest) runMaterials(untilStop context.Context) map[string]string {
	out := make(map[string]string, len(d.Config.ContextCommands))
	for _, cc := range d.Config.ContextCommands {
		cctx, cancel := context.WithTimeout(untilStop, materialTimeout)
		cmd := exec.CommandContext(cctx, cc.Run[0], cc.Run[1:]...)
		cmd.Dir = d.Config.Workdir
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
