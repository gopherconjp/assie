package syntax_test

import (
	"go/ast"
	"go/parser"
	"go/token"
	"slices"
	"testing"

	"github.com/gopherconjp/assie/tools/lint/syntax"
)

func parse(t *testing.T, fset *token.FileSet, name, src string) *ast.File {
	t.Helper()
	f, err := parser.ParseFile(fset, name, src, parser.SkipObjectResolution)
	if err != nil {
		t.Fatal(err)
	}
	return f
}

func TestSourceOfTest(t *testing.T) {
	tests := []struct {
		name   string
		source string
		isTest bool
	}{
		{"dir/a_test.go", "dir/a.go", true},
		{"dir/a.go", "", false},
		{"dir/atest.go", "", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fset := token.NewFileSet()
			source, isTest := syntax.SourceOfTest(fset, parse(t, fset, tt.name, "package a"))
			if source != tt.source || isTest != tt.isTest {
				t.Errorf("SourceOfTest() = %q, %v, want %q, %v", source, isTest, tt.source, tt.isTest)
			}
		})
	}
}

func TestFuncs(t *testing.T) {
	f := parse(t, token.NewFileSet(), "a.go", "package a\nfunc one() {}\nvar x = func() {}\nfunc (T) two() {}\ntype T int\nfunc three() {}")
	var got []string
	for fn := range syntax.Funcs(f) {
		got = append(got, fn.Name.Name)
	}
	if want := []string{"one", "two", "three"}; !slices.Equal(got, want) {
		t.Errorf("Funcs() = %v, want %v", got, want)
	}
	for fn := range syntax.Funcs(f) {
		if fn.Name.Name != "one" {
			t.Errorf("first = %s, want one", fn.Name.Name)
		}
		break
	}
}

func TestTakesT(t *testing.T) {
	tests := []struct {
		params string
		want   bool
	}{
		{"t *testing.T", true},
		{"b *testing.B", false},
		{"t testing.T", false},
		{"t *T", false},
		{"", false},
		{"t *testing.T, n int", false},
	}
	for _, tt := range tests {
		t.Run(tt.params, func(t *testing.T) {
			f := parse(t, token.NewFileSet(), "a.go", "package a\nfunc f("+tt.params+") {}")
			for fn := range syntax.Funcs(f) {
				if got := syntax.TakesT(fn.Type); got != tt.want {
					t.Errorf("TakesT() = %v, want %v", got, tt.want)
				}
			}
		})
	}
}
