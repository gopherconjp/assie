package testpair

import (
	"os"
	"path/filepath"
	"strings"

	"github.com/golangci/plugin-module-register/register"
	"golang.org/x/tools/go/analysis"
)

func init() {
	register.Plugin("testpair", New)
}

var Analyzer = &analysis.Analyzer{
	Name: "testpair",
	Doc:  "requires x.go next to every x_test.go (docs/adr/20261225211959-test-file-per-source-file.md)",
	Run:  run,
}

func run(pass *analysis.Pass) (any, error) {
	for _, f := range pass.Files {
		base, isTest := strings.CutSuffix(pass.Fset.File(f.Package).Name(), "_test.go")
		if !isTest {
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

type plugin struct{}

func New(any) (register.LinterPlugin, error) {
	return plugin{}, nil
}

func (plugin) BuildAnalyzers() ([]*analysis.Analyzer, error) {
	return []*analysis.Analyzer{Analyzer}, nil
}

func (plugin) GetLoadMode() string {
	return register.LoadModeSyntax
}
