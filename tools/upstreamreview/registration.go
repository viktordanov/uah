package main

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path"
	"strconv"
	"strings"

	"github.com/viktordanov/uah-core/harness/tool"
)

const coreBash = "github.com/viktordanov/uah-core/harness/tool#BashName"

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
	if !registration(source, pkg, name, a.LocalSymbol == coreBash) {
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

func isSelector(expr ast.Expr, pkg, name string) bool {
	sel, ok := expr.(*ast.SelectorExpr)
	if !ok || sel.Sel.Name != name {
		return false
	}
	id, ok := sel.X.(*ast.Ident)
	return ok && id.Name == pkg
}

func registration(f *ast.File, pkg, name string, builtin bool) bool {
	qualifier := importedName(f, pkg)
	if qualifier == "" {
		return false
	}
	fnName := "StaticDefinitions"
	if builtin {
		fnName = "toolNames"
	}
	llm := importedName(f, "github.com/viktordanov/uah-core/harness/llm")
	count := 0
	for _, decl := range f.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Name.Name != fnName || fn.Body == nil {
			continue
		}
		for node := range ast.Preorder(fn.Body) {
			lit, ok := node.(*ast.CompositeLit)
			if !ok {
				continue
			}
			if builtin && isEnabled(lit, qualifier, name) || !builtin && isDefinition(lit, llm, qualifier, name) {
				count++
			}
		}
	}

	return count == 1
}

func isEnabled(lit *ast.CompositeLit, pkg, name string) bool {
	slice, ok := lit.Type.(*ast.ArrayType)
	if !ok || slice.Len != nil {
		return false
	}
	id, ok := slice.Elt.(*ast.Ident)
	if !ok || id.Name != "string" {
		return false
	}
	for _, el := range lit.Elts {
		if isSelector(el, pkg, name) {
			return true
		}
	}

	return false
}

func isDefinition(lit *ast.CompositeLit, llm, pkg, name string) bool {
	if !isSelector(lit.Type, llm, "Tool") {
		return false
	}
	for _, el := range lit.Elts {
		kv, ok := el.(*ast.KeyValueExpr)
		if !ok {
			continue
		}
		id, ok := kv.Key.(*ast.Ident)
		if ok && id.Name == "Name" && isSelector(kv.Value, pkg, name) {
			return true
		}
	}

	return false
}
