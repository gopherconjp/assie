package syntax

import (
	"go/ast"
	"go/token"
	"iter"
	"strings"
)

func SourceOfTest(fset *token.FileSet, f *ast.File) (source string, isTest bool) {
	base, isTest := strings.CutSuffix(fset.File(f.Package).Name(), "_test.go")
	if !isTest {
		return "", false
	}
	return base + ".go", true
}

func Funcs(f *ast.File) iter.Seq[*ast.FuncDecl] {
	return func(yield func(*ast.FuncDecl) bool) {
		for _, d := range f.Decls {
			if fn, ok := d.(*ast.FuncDecl); ok && !yield(fn) {
				return
			}
		}
	}
}

func TakesT(fn *ast.FuncType) bool {
	if len(fn.Params.List) != 1 {
		return false
	}
	star, ok := fn.Params.List[0].Type.(*ast.StarExpr)
	if !ok {
		return false
	}
	sel, ok := star.X.(*ast.SelectorExpr)
	return ok && sel.Sel.Name == "T"
}
