package structsize

import (
	"go/ast"

	"github.com/golangci/plugin-module-register/register"
	"golang.org/x/tools/go/analysis"

	"github.com/gopherconjp/assie/tools/lint/plugin"
)

const maxFields = 15

func init() {
	plugin.Register(Analyzer, register.LoadModeSyntax)
}

var Analyzer = &analysis.Analyzer{
	Name: "structsize",
	Doc:  "limits the number of fields in a struct (docs/adr/20261226221700-limit-struct-fields.md)",
	Run:  run,
}

func run(pass *analysis.Pass) (any, error) {
	for _, f := range pass.Files {
		for n := range ast.Preorder(f) {
			st, ok := n.(*ast.StructType)
			if !ok {
				continue
			}
			if fields := st.Fields.NumFields(); fields > maxFields {
				pass.Reportf(st.Pos(), "struct のフィールドが %d 個ある。%d 個までにし、役割ごとに型を分ける", fields, maxFields)
			}
		}
	}
	return nil, nil
}
