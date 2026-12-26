package onelinetestdata

import (
	"go/ast"
	"go/types"
	"slices"
	"strings"

	"github.com/golangci/plugin-module-register/register"
	"golang.org/x/tools/go/analysis"
)

func init() {
	register.Plugin("onelinetestdata", New)
}

var Analyzer = &analysis.Analyzer{
	Name: "onelinetestdata",
	Doc:  "requires each struct and each element of a list or map in tests to be on one line (docs/adr/20261226013000-one-line-test-data.md)",
	Run:  run,
}

func run(pass *analysis.Pass) (any, error) {
	for _, f := range pass.Files {
		if !strings.HasSuffix(pass.Fset.File(f.Package).Name(), "_test.go") || ast.IsGenerated(f) {
			continue
		}
		rows := map[ast.Expr]bool{}
		ast.Inspect(f, func(n ast.Node) bool {
			lit, ok := n.(*ast.CompositeLit)
			if !ok {
				return true
			}
			if isList(pass, lit) {
				for _, e := range lit.Elts {
					row := value(e)
					rows[row] = true
					if isSplit(pass, row) && !needsLines(pass, row) {
						pass.Reportf(e.Pos(), "テストデータの 1 件は 1 行で書く")
					}
				}
			} else if !rows[lit] && isSplit(pass, lit) && !needsLines(pass, lit) && !hasStruct(pass, lit) && !hasFunc(pass, lit) {
				pass.Reportf(lit.Pos(), "テストデータの構造体は 1 行で書く")
			}
			return true
		})
	}
	return nil, nil
}

func isList(pass *analysis.Pass, lit *ast.CompositeLit) bool {
	t := pass.TypesInfo.TypeOf(lit).Underlying()
	if p, ok := t.(*types.Pointer); ok {
		t = p.Elem().Underlying()
	}
	_, isStruct := t.(*types.Struct)
	return !isStruct
}

func value(e ast.Expr) ast.Expr {
	if kv, ok := e.(*ast.KeyValueExpr); ok {
		e = kv.Value
	}
	if ref, ok := e.(*ast.UnaryExpr); ok {
		e = ref.X
	}
	return e
}

func isSplit(pass *analysis.Pass, n ast.Node) bool {
	return pass.Fset.Position(n.Pos()).Line != pass.Fset.Position(n.End()).Line
}

func contains(root ast.Node, match func(ast.Node) bool) bool {
	found := false
	ast.Inspect(root, func(n ast.Node) bool {
		found = found || n != nil && n != root && match(n)
		return !found
	})
	return found
}

func needsLines(pass *analysis.Pass, e ast.Expr) bool {
	match := func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.FuncLit, *ast.BasicLit:
			return isSplit(pass, n)
		case *ast.CompositeLit:
			return isList(pass, n) && isSplit(pass, n) && slices.ContainsFunc(n.Elts, func(e ast.Expr) bool {
				_, ok := value(e).(*ast.CompositeLit)
				return ok
			})
		}
		return false
	}
	return match(e) || contains(e, match)
}

func hasStruct(pass *analysis.Pass, lit *ast.CompositeLit) bool {
	return contains(lit, func(n ast.Node) bool {
		inner, ok := n.(*ast.CompositeLit)
		return ok && !isList(pass, inner)
	})
}

func hasFunc(pass *analysis.Pass, lit *ast.CompositeLit) bool {
	return slices.ContainsFunc(lit.Elts, func(e ast.Expr) bool {
		_, ok := pass.TypesInfo.TypeOf(value(e)).Underlying().(*types.Signature)
		return ok
	})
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
