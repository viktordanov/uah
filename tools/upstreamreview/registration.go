package main

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path"
	"slices"
	"strconv"
	"strings"

	"github.com/viktordanov/uah-core/harness/tool"
)

const (
	toolPkg     = "github.com/viktordanov/uah-core/harness/tool"
	coreBash    = toolPkg + "#BashName"
	definitions = "StaticDefinitions"
	offerField  = "offered"
)

// Resolve local names from constant declarations and the corresponding
// registry entries. Diagnostics, comments and test fixtures do not count.
func (a asset) localTool(root *os.Root) error {
	file, name, _ := strings.Cut(a.LocalSymbol, "#")
	pkg := "github.com/viktordanov/uah/" + path.Dir(file)
	if a.LocalSymbol == coreBash {
		// Resolve the dependency of this binary without fetching any source.
		pkg = file
		if a.LocalName != tool.BashName {
			return fmt.Errorf("uah-core registers Bash as %q", tool.BashName)
		}
	} else {
		decl, err := sourceFile(root, file)
		if err != nil {
			return err
		}
		if !hasConstant(decl, name, a.LocalName) {
			return fmt.Errorf("expected %s to declare %q", a.LocalSymbol, a.LocalName)
		}
	}
	source, err := sourceFile(root, a.Registration)
	if err != nil {
		return err
	}
	if !a.installed(source) || !registration(source, pkg, name, a.Receiver) {
		return fmt.Errorf("missing registration of %s in %s", a.LocalSymbol, a.Registration)
	}

	return nil
}

func sourceFile(root *os.Root, file string) (*ast.File, error) {
	data, err := readFile(root, file)
	if err != nil {
		return nil, err
	}
	f, err := parser.ParseFile(token.NewFileSet(), file, data, parser.SkipObjectResolution)
	if err != nil {
		return nil, fmt.Errorf("parse %s: %w", file, err)
	}

	return f, nil
}

func hasConstant(f *ast.File, name, value string) bool {
	matches := 0
	for _, d := range f.Decls {
		decl, ok := d.(*ast.GenDecl)
		if !ok || decl.Tok != token.CONST {
			continue
		}
		for _, spec := range decl.Specs {
			v, ok := spec.(*ast.ValueSpec)
			if !ok {
				continue
			}
			for i, id := range v.Names {
				if id.Name != name {
					continue
				}
				if i >= len(v.Values) || !literalValue(v.Values[i], value) {
					return false
				}
				matches++
			}
		}
	}

	return matches == 1
}

func literalValue(expr ast.Expr, value string) bool {
	lit, ok := expr.(*ast.BasicLit)
	if !ok || lit.Kind != token.STRING {
		return false
	}
	got, err := strconv.Unquote(lit.Value)
	return err == nil && got == value
}

func importedName(f *ast.File, pkg string) string {
	for _, imp := range f.Imports {
		if literalValue(imp.Path, pkg) {
			if imp.Name != nil {
				return imp.Name.Name
			}
			return path.Base(pkg)
		}
	}

	return ""
}

// Only recognize the two registration paths in the embedded engine. A
// different builder, filter or control flow needs review before we can
// certify it. Finding a matching literal elsewhere proves nothing.
func registration(f *ast.File, pkg, name, registry string) bool {
	var target *ast.FuncDecl
	for _, decl := range f.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || !registrationTarget(fn, registry) {
			continue
		}
		if target != nil {
			return false
		}
		target = fn
	}
	if target == nil || target.Body == nil || target.Type.Results.NumFields() != 1 || len(target.Type.Results.List[0].Names) != 0 {
		return false
	}
	p, ok := registrationPath(target.Body.List)
	if !ok {
		return false
	}
	elem := sliceElement(target.Type.Results.List[0].Type)
	tools := importedName(f, toolPkg)
	if registry == "" {
		return matches(elem, "string") && p.enables(target.Type.Params, tools, name, importedName(f, "slices"))
	}
	llm := importedName(f, "github.com/viktordanov/uah-core/harness/llm")

	return target.Type.Params.NumFields() == 0 && matches(elem, tools, "Definition") &&
		p.defines(parameter(target.Recv, 0), registry, tools, llm, importedName(f, pkg), name)
}

// The constructors return registry values. A pointer-only method is
// outside the method set of those values.
func registrationTarget(fn *ast.FuncDecl, registry string) bool {
	if registry == "" {
		return fn.Recv == nil && fn.Name.Name == "toolNames"
	}

	return fn.Name.Name == definitions && fn.Recv.NumFields() == 1 &&
		matches(ast.Unparen(fn.Recv.List[0].Type), registry)
}

// Both paths initialize a slice, conditionally append to that same slice,
// and return it (possibly filtered). A shadowing := inside the branch
// would leave the original slice unchanged.
type listPath struct {
	list                         string
	initial, guard, item, result ast.Expr
}

func registrationPath(body []ast.Stmt) (listPath, bool) {
	if len(body) != 3 {
		return listPath{}, false
	}
	list, initial := assignment(body[0], token.DEFINE)
	branch, ok := body[1].(*ast.IfStmt)
	if list == "" || !ok || branch.Init != nil || branch.Else != nil || len(branch.Body.List) != 1 {
		return listPath{}, false
	}
	dst, expr := assignment(branch.Body.List[0], token.ASSIGN)
	call, ok := expr.(*ast.CallExpr)
	if dst != list || !ok || !matches(call.Fun, "append") || len(call.Args) != 2 || call.Ellipsis.IsValid() || !matches(call.Args[0], list) {
		return listPath{}, false
	}

	return listPath{list, initial, branch.Cond, call.Args[1], returned(body[2])}, true
}

func assignment(stmt ast.Stmt, op token.Token) (string, ast.Expr) {
	a, ok := stmt.(*ast.AssignStmt)
	if !ok || a.Tok != op || len(a.Lhs) != 1 || len(a.Rhs) != 1 {
		return "", nil
	}
	id, ok := a.Lhs[0].(*ast.Ident)
	if !ok {
		return "", nil
	}

	return id.Name, a.Rhs[0]
}

func returned(stmt ast.Stmt) ast.Expr {
	if r, ok := stmt.(*ast.ReturnStmt); ok && len(r.Results) == 1 {
		return r.Results[0]
	}

	return nil
}

func parameter(params *ast.FieldList, i int) string {
	if params == nil || i >= len(params.List) || len(params.List[i].Names) != 1 {
		return ""
	}

	return params.List[i].Names[0].Name
}

func sliceElement(expr ast.Expr) ast.Expr {
	if s, ok := expr.(*ast.ArrayType); ok && s.Len == nil {
		return s.Elt
	}

	return nil
}

// Match an identifier or an entire selector chain, including the qualifier.
func matches(expr ast.Expr, root string, fields ...string) bool {
	for _, field := range slices.Backward(fields) {
		sel, ok := expr.(*ast.SelectorExpr)
		if !ok || sel.Sel.Name != field {
			return false
		}
		expr = sel.X
	}
	id, ok := expr.(*ast.Ident)

	return ok && root != "_" && id.Name == root
}

// A selector on a receiver, parameter or local binding can have the
// same spelling as a package constant. Reject ambiguous bindings.
func shadows(locals []string, imports ...string) bool {
	for _, name := range locals {
		if slices.Contains(imports, name) {
			return true
		}
	}

	return false
}

func (p listPath) enables(params *ast.FieldList, tools, name, lists string) bool {
	req, skills := parameter(params, 0), parameter(params, 1)
	if params.NumFields() != 2 || shadows([]string{req, skills, p.list}, tools, lists, "append") {
		return false
	}
	lit, ok := p.initial.(*ast.CompositeLit)
	if !ok || !matches(sliceElement(lit.Type), "string") ||
		!matches(p.guard, skills) || !matches(p.item, tools, "SkillUseName") {
		return false
	}
	count := 0
	for _, el := range lit.Elts {
		if matches(el, tools, name) {
			count++
		}
	}

	return count == 1 && p.filteredBy(req, lists)
}

// The only supported deletion is the request's disallow list. Neither
// excluded names nor a closure that always removes Bash should count.
func (p listPath) filteredBy(req, lists string) bool {
	filter, ok := p.result.(*ast.CallExpr)
	if !ok || !matches(filter.Fun, lists, "DeleteFunc") || len(filter.Args) != 2 || !matches(filter.Args[0], p.list) {
		return false
	}
	predicate, ok := filter.Args[1].(*ast.FuncLit)
	if !ok || predicate.Type.Params.NumFields() != 1 || len(predicate.Body.List) != 1 {
		return false
	}
	key := parameter(predicate.Type.Params, 0)
	contains, ok := returned(predicate.Body.List[0]).(*ast.CallExpr)

	return ok && key != req && key != lists && matches(contains.Fun, lists, "Contains") && len(contains.Args) == 2 &&
		matches(contains.Args[0], req, "DisallowedTools") && matches(contains.Args[1], key)
}

func (p listPath) defines(receiver, registry, tools, llm, pkg, name string) bool {
	if shadows([]string{receiver, p.list}, tools, llm, pkg, "append") {
		return false
	}
	base, ok := p.initial.(*ast.CallExpr)
	if !ok || len(base.Args) != 0 || !matches(base.Fun, receiver, "Registry", definitions) || !matches(p.result, p.list) {
		return false
	}
	guard := []string{offerField}
	if registry == "questionRegistry" {
		guard = []string{"t", offerField}
	}
	if !matches(p.guard, receiver, guard...) {
		return false
	}
	message := literalField(p.item, tools, "Definition", "Tool")

	return matches(literalField(message, llm, "Tool", "Name"), pkg, name)
}

func literalField(expr ast.Expr, pkg, typ, field string) ast.Expr {
	lit, ok := expr.(*ast.CompositeLit)
	if !ok || !matches(lit.Type, pkg, typ) {
		return nil
	}
	return fieldValue(lit, field)
}

func fieldValue(lit *ast.CompositeLit, field string) ast.Expr {
	var found ast.Expr
	for _, el := range lit.Elts {
		kv, ok := el.(*ast.KeyValueExpr)
		if !ok {
			return nil
		}
		if matches(kv.Key, field) {
			if found != nil {
				return nil
			}
			found = kv.Value
		}
	}

	return found
}

// A matching method on an unused registry does not install a tool.
// The supported constructors are straight-line wrappers. Their single
// return must carry the incoming registry and the actual offer argument.
func (a asset) installed(f *ast.File) bool {
	if a.Receiver == "" {
		return true
	}
	var constructor *ast.FuncDecl
	for _, decl := range f.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Recv != nil || fn.Name.Name != a.Constructor {
			continue
		}
		if constructor != nil {
			return false
		}
		constructor = fn
	}
	if constructor == nil || constructor.Body == nil || len(constructor.Body.List) != 1 {
		return false
	}

	return a.wraps(constructor, importedName(f, toolPkg))
}

func (a asset) wraps(fn *ast.FuncDecl, tools string) bool {
	params, results := fn.Type.Params, fn.Type.Results
	if len(params.List) < 2 || results.NumFields() != 1 ||
		!matches(results.List[0].Type, tools, "Registry") || !matches(params.List[0].Type, tools, "Registry") {
		return false
	}
	field, kind := offerField, "bool"
	if a.Receiver == "questionRegistry" {
		field, kind = "t", "questionTranslator"
	}
	lit, ok := returned(fn.Body.List[0]).(*ast.CompositeLit)

	return ok && matches(lit.Type, a.Receiver) && matches(params.List[1].Type, kind) &&
		matches(fieldValue(lit, "Registry"), parameter(params, 0)) && matches(fieldValue(lit, field), parameter(params, 1))
}
