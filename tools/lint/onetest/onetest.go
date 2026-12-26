package onetest

import (
	_ "embed"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/golangci/plugin-module-register/register"
	"golang.org/x/tools/go/analysis"
)

func init() {
	register.Plugin("onetest", New)
}

//go:embed known.txt
var knownList string

func NewAnalyzer(knownList string) *analysis.Analyzer {
	known := map[string][]string{}
	for line := range strings.Lines(knownList) {
		if file, name, ok := strings.Cut(strings.TrimSpace(line), " "); ok {
			known[file] = append(known[file], name)
		}
	}
	return &analysis.Analyzer{
		Name: "onetest",
		Doc:  "requires one test function per function or method, named after it (docs/adr/20261225234500-one-test-per-function.md)",
		Run: func(pass *analysis.Pass) (any, error) {
			return nil, run(pass, known)
		},
	}
}

func run(pass *analysis.Pass, known map[string][]string) error {
	for _, f := range pass.Files {
		path := pass.Fset.File(f.Package).Name()
		base, isTest := strings.CutSuffix(path, "_test.go")
		if !isTest {
			continue
		}
		source := base + ".go"
		want, err := testNames(source)
		if err != nil {
			return err
		}
		pending := slices.Clone(known[strings.TrimSuffix(pass.Pkg.Path(), "_test")+"/"+filepath.Base(path)])
		for _, d := range f.Decls {
			fn, ok := d.(*ast.FuncDecl)
			if !ok || !isTestFunc(fn) || want[fn.Name.Name] {
				continue
			}
			if i := slices.Index(pending, fn.Name.Name); i >= 0 {
				pending = slices.Delete(pending, i, i+1)
				continue
			}
			pass.Reportf(fn.Name.Pos(), "%s に対応する関数・メソッドが %s にありません。テスト関数は対象ごとに 1 つ（TestFunc・Test_func・TestType_Method）にまとめ、場合分けはサブテストかテーブル駆動で書く", fn.Name.Name, filepath.Base(source))
		}
		if len(pending) > 0 {
			pass.Reportf(f.Package, "%s は tools/lint/onetest/known.txt から消す", strings.Join(pending, "・"))
		}
	}
	return nil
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
	for _, d := range f.Decls {
		if fn, ok := d.(*ast.FuncDecl); ok {
			names[testName(fn)] = true
		}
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

type plugin struct{}

func New(any) (register.LinterPlugin, error) {
	return plugin{}, nil
}

func (plugin) BuildAnalyzers() ([]*analysis.Analyzer, error) {
	return []*analysis.Analyzer{NewAnalyzer(knownList)}, nil
}

func (plugin) GetLoadMode() string {
	return register.LoadModeTypesInfo
}
