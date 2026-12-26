package tabletest

import (
	"fmt"
	"go/ast"
	"go/format"
	"go/token"
	"reflect"
	"slices"
	"strings"

	"github.com/golangci/plugin-module-register/register"
	"golang.org/x/tools/go/analysis"

	"github.com/gopherconjp/assie/tools/lint/plugin"
	"github.com/gopherconjp/assie/tools/lint/syntax"
)

func init() {
	plugin.Register(Analyzer, register.LoadModeSyntax)
}

var Analyzer = &analysis.Analyzer{
	Name: "tabletest",
	Doc:  "suggests a table for subtests that repeat the same steps and consecutive checks that differ only in inputs (docs/adr/20261226142138-table-tests-with-function-arguments.md)",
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
	var seen []subtest
	for _, s := range stmts {
		body := subtestBody(s)
		if body == nil {
			seen = nil
			continue
		}
		sub := newSubtest(s.Pos(), body)
		if i := slices.IndexFunc(seen, sub.repeats); i >= 0 {
			pass.Reportf(s.Pos(), "%d 行目のサブテストと同じ手順なので、テーブル駆動テストにまとめる", pass.Fset.Position(seen[i].pos).Line)
			continue
		}
		seen = append(seen, sub)
	}
}

func reportChecks(pass *analysis.Pass, stmts []ast.Stmt) {
	for len(stmts) > 0 {
		n := 1
		if isCheck(stmts[0]) {
			for n < len(stmts) && repeatsCheck(pass.Fset, stmts[n-1], stmts[n]) {
				n++
			}
			if n > 1 {
				pass.Reportf(stmts[0].Pos(), "入力だけが違う確認が %d 個続くので、テーブル駆動テストにまとめる", n)
			}
		}
		stmts = stmts[n:]
	}
}

type subtest struct {
	pos    token.Pos
	steps  string
	fields map[string]string
	checks []string
}

func newSubtest(pos token.Pos, body *ast.BlockStmt) subtest {
	sub := subtest{pos: pos, fields: map[string]string{}}
	var steps strings.Builder
	for i, s := range body.List {
		if isCheck(s) {
			sub.checks = append(sub.checks, shape(s))
			continue
		}
		if field, ok := fieldAssign(s); ok && len(sub.checks) == 0 {
			sub.fields[shape(field.Lhs[0])] = shape(field.Rhs[0])
			continue
		}
		if i > 0 && isCheck(body.List[i-1]) {
			steps.WriteString("check ")
		}
		writeNode(&steps, s)
	}
	sub.steps = steps.String()
	return sub
}

func (s subtest) repeats(other subtest) bool {
	if s.steps != other.steps || (len(s.checks) == 0) != (len(other.checks) == 0) {
		return false
	}
	for field, value := range s.fields {
		if v, ok := other.fields[field]; ok && v != value {
			return false
		}
	}
	return includes(s.checks, other.checks) || includes(other.checks, s.checks)
}

func includes(all, part []string) bool {
	return !slices.ContainsFunc(part, func(check string) bool { return !slices.Contains(all, check) })
}

func fieldAssign(s ast.Stmt) (*ast.AssignStmt, bool) {
	assign, ok := s.(*ast.AssignStmt)
	if !ok || assign.Tok != token.ASSIGN || len(assign.Lhs) != 1 || hasFunc(assign.Rhs[0]) {
		return nil, false
	}
	_, ok = assign.Lhs[0].(*ast.SelectorExpr)
	return assign, ok
}

func repeatsCheck(fset *token.FileSet, prev, next ast.Stmt) bool {
	return shape(prev) == shape(next) && inputFuncs(prev) == inputFuncs(next) && input(fset, prev) != input(fset, next)
}

func input(fset *token.FileSet, s ast.Stmt) string {
	check := s.(*ast.IfStmt)
	var from ast.Node = check.Cond
	if check.Init != nil {
		from = check.Init
	}
	var b strings.Builder
	var visit func(ast.Node) bool
	visit = func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.BinaryExpr:
			if isComparison(n.Op) {
				ast.Inspect(n.X, visit)
				return false
			}
		case *ast.CallExpr:
			_ = format.Node(&b, fset, n)
			return false
		}
		return true
	}
	ast.Inspect(from, visit)
	return b.String()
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
		case "Error", "Errorf", "Fail":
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
				if hasFunc(arg) && !isInputFunc(arg) || i == 0 && takesType(n.Fun) {
					writeNode(b, arg)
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

func inputFuncs(s ast.Stmt) string {
	var b strings.Builder
	for n := range ast.Preorder(s) {
		if call, ok := n.(*ast.CallExpr); ok {
			for _, arg := range call.Args {
				if isInputFunc(arg) {
					writeNode(&b, arg)
				}
			}
		}
	}
	return b.String()
}

func isInputFunc(e ast.Expr) bool {
	fn, ok := e.(*ast.FuncLit)
	return ok && !syntax.TakesT(fn.Type)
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
