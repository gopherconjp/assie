package tabletest

import (
	"fmt"
	"go/ast"
	"go/token"
	"reflect"
	"strings"

	"github.com/golangci/plugin-module-register/register"
	"golang.org/x/tools/go/analysis"

	"github.com/gopherconjp/assie/tools/lint/plugin"
	"github.com/gopherconjp/assie/tools/lint/syntax"
)

const minChecks = 3

func init() {
	plugin.Register(Analyzer, register.LoadModeSyntax)
}

var Analyzer = &analysis.Analyzer{
	Name: "tabletest",
	Doc:  "suggests a table for subtests or consecutive checks that differ only in values (docs/adr/20261226112914-suggest-table-tests.md)",
	Run:  run,
}

func run(pass *analysis.Pass) (any, error) {
	for _, f := range pass.Files {
		if _, isTest := syntax.SourceOfTest(pass.Fset, f); !isTest || ast.IsGenerated(f) {
			continue
		}
		for n := range ast.Preorder(f) {
			var stmts []ast.Stmt
			switch n := n.(type) {
			case *ast.BlockStmt:
				stmts = n.List
			case *ast.CaseClause:
				stmts = n.Body
			case *ast.CommClause:
				stmts = n.Body
			}
			reportSubtests(pass, stmts)
			reportChecks(pass, stmts)
		}
	}
	return nil, nil
}

func reportSubtests(pass *analysis.Pass, stmts []ast.Stmt) {
	first := map[string]token.Pos{}
	for _, s := range stmts {
		body := subtestBody(s)
		if body == nil {
			clear(first)
			continue
		}
		key := shape(body)
		if pos, ok := first[key]; ok {
			pass.Reportf(s.Pos(), "%d 行目のサブテストと値だけが違うので、テーブル駆動テストにまとめる", pass.Fset.Position(pos).Line)
			continue
		}
		first[key] = s.Pos()
	}
}

func reportChecks(pass *analysis.Pass, stmts []ast.Stmt) {
	for len(stmts) > 0 {
		n := 1
		if isCheck(stmts[0]) {
			key := shape(stmts[0])
			for n < len(stmts) && shape(stmts[n]) == key {
				n++
			}
			if n >= minChecks {
				pass.Reportf(stmts[0].Pos(), "値だけが違う確認が %d 個続くので、テーブル駆動テストにまとめる", n)
			}
		}
		stmts = stmts[n:]
	}
}

func subtestBody(s ast.Stmt) *ast.BlockStmt {
	expr, ok := s.(*ast.ExprStmt)
	if !ok {
		return nil
	}
	call, ok := expr.X.(*ast.CallExpr)
	if !ok || len(call.Args) != 2 {
		return nil
	}
	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok || sel.Sel.Name != "Run" {
		return nil
	}
	fn, ok := call.Args[1].(*ast.FuncLit)
	if !ok || !syntax.TakesT(fn.Type) {
		return nil
	}
	return fn.Body
}

func isCheck(s ast.Stmt) bool {
	check, ok := s.(*ast.IfStmt)
	if !ok {
		return false
	}
	return contains(check.Body, func(n ast.Node) bool {
		sel, ok := n.(*ast.SelectorExpr)
		if !ok {
			return false
		}
		switch sel.Sel.Name {
		case "Error", "Errorf", "Fail", "FailNow", "Fatal", "Fatalf":
			id, ok := sel.X.(*ast.Ident)
			return ok && id.Name == "t"
		}
		return false
	})
}

func shape(n ast.Node) string {
	var b strings.Builder
	writeNode(&b, n)
	return b.String()
}

func writeNode(b *strings.Builder, n ast.Node) {
	writeShape(b, reflect.ValueOf(n))
}

func writeShape(b *strings.Builder, v reflect.Value) {
	switch v.Kind() {
	case reflect.Interface, reflect.Pointer:
		if v.IsNil() {
			b.WriteString("nil ")
			return
		}
		switch n := v.Interface().(type) {
		case *ast.Object, *ast.CommentGroup:
			return
		case *ast.CallExpr:
			b.WriteString("call(")
			writeNode(b, n.Fun)
			for i, arg := range n.Args {
				if i == 0 && takesType(n.Fun) {
					writeNode(b, arg)
				} else {
					writeValue(b, arg)
				}
			}
			fmt.Fprint(b, n.Ellipsis.IsValid(), ")")
			return
		case *ast.BinaryExpr:
			if isComparison(n.Op) {
				writeNode(b, n.X)
				b.WriteString(n.Op.String())
				writeValue(b, n.Y)
				return
			}
		case *ast.CompositeLit:
			if !hasFunc(n) {
				if n.Type != nil {
					writeNode(b, n.Type)
				}
				b.WriteString("value ")
				return
			}
		case ast.Expr:
			if isLiteral(n) {
				b.WriteString("value ")
				return
			}
		}
		writeShape(b, v.Elem())
	case reflect.Struct:
		b.WriteString(v.Type().Name() + "{")
		for _, field := range v.Fields() {
			if field.Type() != reflect.TypeFor[token.Pos]() {
				writeShape(b, field)
			}
		}
		b.WriteString("}")
	case reflect.Slice:
		b.WriteString("[")
		for i := range v.Len() {
			writeShape(b, v.Index(i))
		}
		b.WriteString("]")
	default:
		fmt.Fprint(b, v.Interface(), " ")
	}
}

func takesType(fun ast.Expr) bool {
	id, ok := fun.(*ast.Ident)
	return ok && (id.Name == "new" || id.Name == "make")
}

func writeValue(b *strings.Builder, e ast.Expr) {
	if hasFunc(e) {
		writeNode(b, e)
		return
	}
	b.WriteString("value ")
}

func hasFunc(e ast.Expr) bool {
	return contains(e, func(n ast.Node) bool {
		_, ok := n.(*ast.FuncLit)
		return ok
	})
}

func isLiteral(e ast.Expr) bool {
	switch e := e.(type) {
	case *ast.BasicLit:
		return true
	case *ast.UnaryExpr:
		return isLiteral(e.X)
	case *ast.Ident:
		return e.Name == "true" || e.Name == "false"
	}
	return false
}

func isComparison(op token.Token) bool {
	switch op {
	case token.EQL, token.NEQ, token.LSS, token.LEQ, token.GTR, token.GEQ:
		return true
	}
	return false
}

func contains(n ast.Node, match func(ast.Node) bool) bool {
	for m := range ast.Preorder(n) {
		if match(m) {
			return true
		}
	}
	return false
}
