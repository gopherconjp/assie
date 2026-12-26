package testpair

import (
	"os"
	"path/filepath"

	"github.com/golangci/plugin-module-register/register"
	"golang.org/x/tools/go/analysis"

	"github.com/gopherconjp/assie/tools/lint/internal/plugin"
	"github.com/gopherconjp/assie/tools/lint/internal/syntax"
)

func init() {
	plugin.Register(Analyzer, register.LoadModeSyntax)
}

var Analyzer = &analysis.Analyzer{
	Name: "testpair",
	Doc:  "requires x.go next to every x_test.go (docs/adr/20261225211959-test-file-per-source-file.md)",
	Run:  run,
}

func run(pass *analysis.Pass) (any, error) {
	for _, f := range pass.Files {
		source, isTest := syntax.SourceOfTest(pass.Fset, f)
		if !isTest {
			continue
		}
		if _, err := os.Stat(source); os.IsNotExist(err) {
			pass.Reportf(f.Package, "%s がありません。テストは、確かめる実装と対になるファイルに書く", filepath.Base(source))
		} else if err != nil {
			return nil, err
		}
	}
	return nil, nil
}
