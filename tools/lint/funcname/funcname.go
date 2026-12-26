package funcname

import (
	"go/ast"
	"strings"
	"unicode"

	"github.com/golangci/plugin-module-register/register"
	"golang.org/x/tools/go/analysis"
)

func init() {
	register.Plugin("funcname", New)
}

type Settings struct {
	Verbs []string `json:"verbs"`
}

func NewAnalyzer(s Settings) *analysis.Analyzer {
	verbs := map[string]bool{}
	for _, v := range s.Verbs {
		verbs[v] = true
	}
	return &analysis.Analyzer{
		Name: "funcname",
		Doc:  "requires functions that do something to start with a verb and functions that return a value not to start with Get (docs/adr/20261226104701-function-names.md)",
		Run: func(pass *analysis.Pass) (any, error) {
			check(pass, verbs)
			return nil, nil
		},
	}
}

func check(pass *analysis.Pass, verbs map[string]bool) {
	for _, f := range pass.Files {
		if strings.HasSuffix(pass.Fset.File(f.Package).Name(), "_test.go") {
			continue
		}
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
			case word != "on" && !verbs[word]:
				pass.Reportf(fn.Name.Pos(), "%s は処理をする関数なので、動詞から始める。%q が動詞なら .golangci.yml の funcname の verbs に足す", name, word)
			}
		}
	}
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

type plugin struct {
	settings Settings
}

func New(raw any) (register.LinterPlugin, error) {
	s, err := register.DecodeSettings[Settings](raw)
	if err != nil {
		return nil, err
	}
	return plugin{settings: s}, nil
}

func (p plugin) BuildAnalyzers() ([]*analysis.Analyzer, error) {
	return []*analysis.Analyzer{NewAnalyzer(p.settings)}, nil
}

func (plugin) GetLoadMode() string {
	return register.LoadModeSyntax
}
