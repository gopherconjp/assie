package onetest_test

import (
	"testing"

	"golang.org/x/tools/go/analysis/analysistest"

	"github.com/gopherconjp/assie/tools/lint/onetest"
)

func TestNewAnalyzer(t *testing.T) {
	known := "a/a_test.go TestKnownBehavior\na/stale_test.go TestStale\na/stale_test.go TestGone\nb/a_test.go TestDueLate\n"
	analysistest.Run(t, analysistest.TestData(), onetest.NewAnalyzer(known), "a")
}
