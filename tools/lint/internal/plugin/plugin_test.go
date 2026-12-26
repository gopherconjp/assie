package plugin_test

import (
	"testing"

	"github.com/golangci/plugin-module-register/register"
	"golang.org/x/tools/go/analysis"

	"github.com/gopherconjp/assie/tools/lint/internal/plugin"
)

func TestRegister(t *testing.T) {
	analyzer := &analysis.Analyzer{Name: "example"}
	plugin.Register(analyzer, register.LoadModeTypesInfo)

	newPlugin, err := register.GetPlugin("example")
	if err != nil {
		t.Fatal(err)
	}
	p, err := newPlugin(nil)
	if err != nil {
		t.Fatal(err)
	}
	analyzers, err := p.BuildAnalyzers()
	if err != nil {
		t.Fatal(err)
	}
	if len(analyzers) != 1 || analyzers[0] != analyzer {
		t.Errorf("BuildAnalyzers() = %v, want only %v", analyzers, analyzer)
	}
	if got := p.GetLoadMode(); got != register.LoadModeTypesInfo {
		t.Errorf("GetLoadMode() = %q, want %q", got, register.LoadModeTypesInfo)
	}
}
