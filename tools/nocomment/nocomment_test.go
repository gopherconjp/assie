package nocomment_test

import (
	"testing"

	"golang.org/x/tools/go/analysis/analysistest"

	"github.com/gopherconjp/discord-agent/tools/nocomment"
)

func TestAnalyzer(t *testing.T) {
	analysistest.Run(t, analysistest.TestData(), nocomment.Analyzer, "a")
}
