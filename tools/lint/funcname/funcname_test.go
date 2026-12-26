package funcname_test

import (
	"testing"

	"golang.org/x/tools/go/analysis/analysistest"

	"github.com/gopherconjp/assie/tools/lint/funcname"
)

func TestNewAnalyzer(t *testing.T) {
	a := funcname.NewAnalyzer(funcname.Settings{Verbs: []string{"close", "hang", "run", "send"}})
	analysistest.Run(t, analysistest.TestData(), a, "a")
}
