package onetest

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/golangci/plugin-module-register/register"
	"golang.org/x/tools/go/analysis"

	"github.com/gopherconjp/assie/tools/lint/internal/plugin"
	"github.com/gopherconjp/assie/tools/lint/internal/syntax"
)

func init() {
	plugin.Register(Analyzer, register.LoadModeTypesInfo)
}

var Analyzer = &analysis.Analyzer{
	Name: "onetest",
	Doc:  "requires one test function per function or method, named after it (docs/adr/20261225234500-one-test-per-function.md)",
	Run:  run,
}

func run(pass *analysis.Pass) (any, error) {
	for _, f := range pass.Files {
		source, isTest := syntax.SourceOfTest(pass.Fset, f)
		if !isTest {
			continue
		}
		want, err := testNames(source)
		if err != nil {
			return nil, err
		}
		for fn := range syntax.Funcs(f) {
			if !isTestFunc(fn) || want[fn.Name.Name] {
				continue
			}
			pass.Reportf(fn.Name.Pos(), "%s に対応する関数・メソッドが %s にありません。テスト関数は対象ごとに 1 つ（TestFunc・Test_func・TestType_Method）にまとめ、場合分けはサブテストかテーブル駆動で書く", fn.Name.Name, filepath.Base(source))
		}
	}
	return nil, nil
}

func testNames(source string) (map[string]bool, error) {
	names := map[string]bool{}
	f, err := parser.ParseFile(token.NewFileSet(), source, nil, parser.SkipObjectResolution)
	if os.IsNotExist(err) {
		return names, nil
	}
	if err != nil {
		return nil, err
	}
	for fn := range syntax.Funcs(f) {
		names[testName(fn)] = true
	}
	return names, nil
}

func testName(fn *ast.FuncDecl) string {
	target := fn.Name.Name
	if fn.Recv != nil {
		target = typeName(fn.Recv.List[0].Type) + "_" + target
	}
	if startsLower(target) {
		return "Test_" + target
	}
	return "Test" + target
}

func typeName(e ast.Expr) string {
	switch e := e.(type) {
	case *ast.Ident:
		return e.Name
	case *ast.StarExpr:
		return typeName(e.X)
	case *ast.ParenExpr:
		return typeName(e.X)
	case *ast.IndexExpr:
		return typeName(e.X)
	case *ast.IndexListExpr:
		return typeName(e.X)
	}
	return ""
}

func isTestFunc(fn *ast.FuncDecl) bool {
	rest, ok := strings.CutPrefix(fn.Name.Name, "Test")
	if !ok || startsLower(rest) || strings.HasPrefix(rest, "E2E") || fn.Recv != nil || len(fn.Type.Params.List) != 1 {
		return false
	}
	star, ok := fn.Type.Params.List[0].Type.(*ast.StarExpr)
	if !ok {
		return false
	}
	sel, ok := star.X.(*ast.SelectorExpr)
	return ok && sel.Sel.Name == "T"
}

func startsLower(s string) bool {
	r, _ := utf8.DecodeRuneInString(s)
	return unicode.IsLower(r)
}
