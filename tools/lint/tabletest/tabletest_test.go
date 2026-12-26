package tabletest_test

import (
	"testing"

	"golang.org/x/tools/go/analysis/analysistest"

	"github.com/gopherconjp/assie/tools/lint/tabletest"
)

func Test_run(t *testing.T) {
	analysistest.Run(t, analysistest.TestData(), tabletest.Analyzer, "a")
}
