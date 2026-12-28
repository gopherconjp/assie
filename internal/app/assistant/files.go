package assistant

import (
	"os"
	"strings"

	"github.com/gopherconjp/assie/internal/adapter/claude/prompt"
	"github.com/gopherconjp/assie/internal/app/assistant/sharedfile"
)

type files struct {
	notes          sharedfile.Notes
	routines       sharedfile.File
	principlesPath string
}

func (f *files) principles() string {
	if b, err := os.ReadFile(f.principlesPath); err == nil && len(strings.TrimSpace(string(b))) > 0 {
		return string(b)
	}
	return prompt.DefaultPrinciples
}
