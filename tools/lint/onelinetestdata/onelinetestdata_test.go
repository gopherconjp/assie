package onelinetestdata_test

import (
	"testing"

	"golang.org/x/tools/go/analysis/analysistest"

	"github.com/gopherconjp/assie/tools/lint/onelinetestdata"
)

func Test_run(t *testing.T) {
	analysistest.Run(t, analysistest.TestData(), onelinetestdata.Analyzer, "a")
}
