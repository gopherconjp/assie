package nocomment

import (
	"strings"

	"github.com/golangci/plugin-module-register/register"
	"golang.org/x/tools/go/analysis"
)

func init() {
	register.Plugin("nocomment", New)
}

var Analyzer = &analysis.Analyzer{
	Name: "nocomment",
	Doc:  "forbids comments except //go: directives and //nolint (docs/adr/20261222210619-no-code-comments.md)",
	Run:  run,
}

func allowed(text string) bool {
	return strings.HasPrefix(text, "//go:") || strings.HasPrefix(text, "//nolint")
}

func run(pass *analysis.Pass) (any, error) {
	for _, f := range pass.Files {
		for _, g := range f.Comments {
			for _, c := range g.List {
				if !allowed(c.Text) {
					pass.Reportf(c.Pos(), "コメントは書かず、判断は docs/adr に残す")
				}
			}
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
