package oneline

import (
	"go/ast"
	"go/types"
	"slices"
	"strings"

	"github.com/golangci/plugin-module-register/register"
	"golang.org/x/tools/go/analysis"
)

func init() {
	register.Plugin("oneline", New)
}

var Analyzer = &analysis.Analyzer{
	Name: "oneline",
	Doc:  "requires each element of a list or map in tests to be on one line (docs/adr/20261226013000-one-line-per-test-case.md)",
	Run:  run,
}

func run(pass *analysis.Pass) (any, error) {
	for _, f := range pass.Files {
		if !strings.HasSuffix(pass.Fset.File(f.Package).Name(), "_test.go") || ast.IsGenerated(f) {
			continue
		}
		ast.Inspect(f, func(n ast.Node) bool {
			list, ok := n.(*ast.CompositeLit)
			if !ok || !isList(pass, list) {
				return true
			}
			for _, e := range list.Elts {
				if row := literal(e); row != nil && isSplit(pass, row) && !needsLines(pass, row) {
					pass.Reportf(e.Pos(), "テストデータの 1 件は 1 行で書く")
				}
			}
			return true
		})
	}
	return nil, nil
}

func isList(pass *analysis.Pass, lit *ast.CompositeLit) bool {
	t := pass.TypesInfo.TypeOf(lit)
	if t == nil {
		return false
	}
	t = t.Underlying()
	if p, ok := t.(*types.Pointer); ok {
		t = p.Elem().Underlying()
	}
	switch t.(type) {
	case *types.Slice, *types.Array, *types.Map:
		return true
	}
	return false
}

func literal(e ast.Expr) *ast.CompositeLit {
	if kv, ok := e.(*ast.KeyValueExpr); ok {
		e = kv.Value
	}
	if ref, ok := e.(*ast.UnaryExpr); ok {
		e = ref.X
	}
	lit, _ := e.(*ast.CompositeLit)
	return lit
}

func isSplit(pass *analysis.Pass, n ast.Node) bool {
	return pass.Fset.Position(n.Pos()).Line != pass.Fset.Position(n.End()).Line
}

func needsLines(pass *analysis.Pass, row *ast.CompositeLit) bool {
	found := false
	ast.Inspect(row, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.FuncLit, *ast.BasicLit:
			found = found || isSplit(pass, n)
		case *ast.CompositeLit:
			found = found || isList(pass, n) && isSplit(pass, n) && slices.ContainsFunc(n.Elts, func(e ast.Expr) bool { return literal(e) != nil })
		}
		return !found
	})
	return found
}

type plugin struct{}

func New(any) (register.LinterPlugin, error) {
	return plugin{}, nil
}

func (plugin) BuildAnalyzers() ([]*analysis.Analyzer, error) {
	return []*analysis.Analyzer{Analyzer}, nil
}

func (plugin) GetLoadMode() string {
	return register.LoadModeTypesInfo
}
