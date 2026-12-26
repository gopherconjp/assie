package onelinetestdata

import (
	"go/ast"
	"go/token"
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
	Doc:  "requires test data to be on one line, and each row of a table to be on one line (docs/adr/20261226013000-one-line-test-data.md)",
	Run:  run,
}

func run(pass *analysis.Pass) (any, error) {
	for _, f := range pass.Files {
		if !strings.HasSuffix(pass.Fset.File(f.Package).Name(), "_test.go") || ast.IsGenerated(f) {
			continue
		}
		tables, reported := findTables(pass, f), map[ast.Expr]bool{}
		ast.Inspect(f, func(n ast.Node) bool {
			if e, ok := n.(ast.Expr); ok && reported[e] {
				return false
			}
			lit, ok := n.(*ast.CompositeLit)
			if !ok {
				return true
			}
			if tables[lit] {
				for _, e := range lit.Elts {
					row := value(e)
					if ref, ok := row.(*ast.UnaryExpr); ok {
						row = ref.X
					}
					if isSplit(pass, row.Pos(), row.End()) && !needsLines(pass, row) {
						pass.Reportf(e.Pos(), "table の 1 要素は 1 行で書く")
						reported[row] = true
					}
				}
				return true
			}
			if isSplit(pass, lit.Lbrace, lit.Rbrace) && !needsLines(pass, lit) {
				pass.Reportf(lit.Pos(), "テストデータは composite literal 全体を 1 行で書く")
				return false
			}
			return true
		})
	}
	return nil, nil
}

func findTables(pass *analysis.Pass, f *ast.File) map[ast.Expr]bool {
	tables := map[ast.Expr]bool{}
	ranged := map[types.Object]bool{}
	ast.Inspect(f, func(n ast.Node) bool {
		if loop, ok := n.(*ast.RangeStmt); ok {
			tables[loop.X] = true
			if id, ok := loop.X.(*ast.Ident); ok {
				ranged[pass.TypesInfo.ObjectOf(id)] = true
			}
		}
		return true
	})
	mark := func(names, values []ast.Expr) {
		for i, v := range values {
			if len(names) != len(values) {
				return
			}
			if id, ok := names[i].(*ast.Ident); ok && ranged[pass.TypesInfo.ObjectOf(id)] {
				tables[v] = true
			}
		}
	}
	ast.Inspect(f, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.AssignStmt:
			mark(n.Lhs, n.Rhs)
		case *ast.ValueSpec:
			names := make([]ast.Expr, len(n.Names))
			for i, id := range n.Names {
				names[i] = id
			}
			mark(names, n.Values)
		}
		return true
	})
	return tables
}

func value(e ast.Expr) ast.Expr {
	if kv, ok := e.(*ast.KeyValueExpr); ok {
		e = kv.Value
	}
	return e
}

func isSplit(pass *analysis.Pass, from, to token.Pos) bool {
	return pass.Fset.Position(from).Line != pass.Fset.Position(to).Line
}

func needsLines(pass *analysis.Pass, e ast.Expr) bool {
	found := false
	ast.Inspect(e, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.FuncLit, *ast.BasicLit:
			found = found || isSplit(pass, n.Pos(), n.End())
		case *ast.CompositeLit:
			found = found || slices.ContainsFunc(n.Elts, func(e ast.Expr) bool {
				_, ok := pass.TypesInfo.TypeOf(value(e)).Underlying().(*types.Signature)
				return ok
			})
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
