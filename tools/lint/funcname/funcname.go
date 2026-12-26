package funcname

import (
	_ "embed"
	"go/ast"
	"slices"
	"strings"
	"unicode"

	"github.com/golangci/plugin-module-register/register"
	"golang.org/x/tools/go/analysis"
)

func init() {
	register.Plugin("funcname", New)
}

//go:embed verbs.txt
var verbList string

var verbs = strings.Fields(verbList)

var Analyzer = &analysis.Analyzer{
	Name: "funcname",
	Doc:  "requires functions that do something to start with a verb and functions that return a value not to start with Get (docs/adr/20261226104701-function-names.md)",
	Run:  run,
}

func run(pass *analysis.Pass) (any, error) {
	for _, f := range pass.Files {
		for _, d := range f.Decls {
			fn, ok := d.(*ast.FuncDecl)
			if !ok || isEntryPoint(fn) {
				continue
			}
			name := fn.Name.Name
			word := firstWord(name)
			switch {
			case returnsValue(fn):
				if word == "get" {
					pass.Reportf(fn.Name.Pos(), "%s は値を返すので、Get を外して返すものの名前にする", name)
				}
			case word != "on" && !slices.Contains(verbs, word):
				pass.Reportf(fn.Name.Pos(), "%s は処理をする関数なので、動詞から始める。%q が動詞なら tools/lint/funcname/verbs.txt に足す", name, word)
			}
		}
	}
	return nil, nil
}

func isEntryPoint(fn *ast.FuncDecl) bool {
	return fn.Recv == nil && (fn.Name.Name == "main" || fn.Name.Name == "init")
}

func returnsValue(fn *ast.FuncDecl) bool {
	if fn.Type.Results.NumFields() != 1 {
		return fn.Type.Results.NumFields() > 1
	}
	id, ok := fn.Type.Results.List[0].Type.(*ast.Ident)
	return !ok || id.Name != "error"
}

func firstWord(name string) string {
	rs := []rune(strings.TrimLeft(name, "_"))
	end := 1
	for end < len(rs) && isWordRune(rs, end) {
		end++
	}
	return strings.ToLower(string(rs[:min(end, len(rs))]))
}

func isWordRune(rs []rune, i int) bool {
	if !unicode.IsLetter(rs[i]) {
		return false
	}
	if !unicode.IsUpper(rs[i]) {
		return true
	}
	return unicode.IsUpper(rs[i-1]) && (i+1 == len(rs) || !unicode.IsLower(rs[i+1]))
}

type plugin struct{}

func New(any) (register.LinterPlugin, error) {
	return plugin{}, nil
}

func (plugin) BuildAnalyzers() ([]*analysis.Analyzer, error) {
	return []*analysis.Analyzer{Analyzer}, nil
}

func (plugin) GetLoadMode() string {
	return register.LoadModeSyntax
}
