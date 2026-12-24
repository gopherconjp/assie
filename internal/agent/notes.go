package agent

import (
	"fmt"
	"os"
	"time"

	"github.com/gopherconjp/assie/internal/prompt"
)

type noteFile struct {
	sharedFile
}

func (n *noteFile) read() string {
	b, err := n.current()
	if err != nil {
		return ""
	}
	const head, tail = 4000, 8000
	r := []rune(string(b))
	if len(r) <= head+tail {
		return string(r)
	}
	return string(r[:head]) + "\n…（中略）…\n" + string(r[len(r)-tail:])
}

func (n *noteFile) append(line string, now func() time.Time) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	f, err := os.OpenFile(n.path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return fmt.Errorf("open notes: %w", err)
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil {
		return fmt.Errorf("stat notes: %w", err)
	}
	if info.Size() == 0 {
		if _, err := f.WriteString("# 知見\n\n# 判定の記録\n\n"); err != nil {
			return fmt.Errorf("write notes: %w", err)
		}
	}
	_, err = fmt.Fprintf(f, "- %s %s\n", now().Format("01/02"), prompt.OneLine(line))
	if err != nil {
		return fmt.Errorf("write notes: %w", err)
	}
	return nil
}
