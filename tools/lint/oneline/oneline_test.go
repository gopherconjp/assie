package oneline_test

import (
	"testing"

	"golang.org/x/tools/go/analysis/analysistest"

	"github.com/gopherconjp/assie/tools/lint/oneline"
)

func Test_run(t *testing.T) {
	analysistest.Run(t, analysistest.TestData(), oneline.Analyzer, "a")
}
