package mimicmock_test

import (
	"testing"

	"golang.org/x/tools/go/analysis/analysistest"

	"github.com/gopherconjp/assie/tools/lint/mimicmock"
)

func Test_run(t *testing.T) {
	analysistest.Run(t, analysistest.TestData(), mimicmock.Analyzer, "github.com/gopherconjp/assie/a")
}
