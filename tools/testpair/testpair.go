package testpair

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/golangci/plugin-module-register/register"
	"golang.org/x/tools/go/analysis"
)

func init() {
	register.Plugin("testpair", New)
}

type Settings struct {
	Exclude []string `json:"exclude"`
}

func New(raw any) (register.LinterPlugin, error) {
	s, err := register.DecodeSettings[Settings](raw)
	if err != nil {
		return nil, err
	}
	for _, pattern := range s.Exclude {
		if _, err := filepath.Match(pattern, ""); err != nil {
			return nil, fmt.Errorf("testpair: exclude %q: %w", pattern, err)
		}
	}
	return s, nil
}

func (s Settings) BuildAnalyzers() ([]*analysis.Analyzer, error) {
	return []*analysis.Analyzer{{
		Name: "testpair",
		Doc:  "requires x.go next to every x_test.go (docs/adr/20261225211959-test-file-per-source-file.md)",
		Run:  s.run,
	}}, nil
}

func (Settings) GetLoadMode() string {
	return register.LoadModeSyntax
}

func (s Settings) excluded(name string) bool {
	for _, pattern := range s.Exclude {
		if ok, _ := filepath.Match(pattern, name); ok {
			return true
		}
	}
	return false
}

func (s Settings) run(pass *analysis.Pass) (any, error) {
	for _, f := range pass.Files {
		path := pass.Fset.File(f.Package).Name()
		base, isTest := strings.CutSuffix(path, "_test.go")
		if !isTest || s.excluded(filepath.Base(path)) {
			continue
		}
		source := base + ".go"
		if _, err := os.Stat(source); os.IsNotExist(err) {
			pass.Reportf(f.Package, "%s がありません。テストは、確かめる実装と対になるファイルに書く", filepath.Base(source))
		} else if err != nil {
			return nil, err
		}
	}
	return nil, nil
}
