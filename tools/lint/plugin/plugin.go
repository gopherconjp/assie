package plugin

import (
	"github.com/golangci/plugin-module-register/register"
	"golang.org/x/tools/go/analysis"
)

type plugin struct {
	analyzer *analysis.Analyzer
	loadMode string
}

func Register(analyzer *analysis.Analyzer, loadMode string) {
	register.Plugin(analyzer.Name, func(any) (register.LinterPlugin, error) {
		return plugin{analyzer: analyzer, loadMode: loadMode}, nil
	})
}

func (p plugin) BuildAnalyzers() ([]*analysis.Analyzer, error) {
	return []*analysis.Analyzer{p.analyzer}, nil
}

func (p plugin) GetLoadMode() string {
	return p.loadMode
}
