package testpair_test

import (
	"testing"

	"golang.org/x/tools/go/analysis/analysistest"

	"github.com/gopherconjp/assie/tools/testpair"
)

func TestAnalyzer(t *testing.T) {
	p, err := testpair.New(map[string]any{"exclude": []string{"*_mock_test.go"}})
	if err != nil {
		t.Fatal(err)
	}
	analyzers, err := p.BuildAnalyzers()
	if err != nil {
		t.Fatal(err)
	}
	analysistest.Run(t, analysistest.TestData(), analyzers[0], "a")
}

func TestNewRefusesABrokenPattern(t *testing.T) {
	if _, err := testpair.New(map[string]any{"exclude": []string{"["}}); err == nil {
		t.Error("must fail")
	}
}
