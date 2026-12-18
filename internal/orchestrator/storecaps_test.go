package orchestrator

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"sort"
	"strings"
	"testing"
)

// Every interface the package looks up on a store at run time (x.store.(I) or
// x.st.(I)) needs a compile-time check that *store.Store has it, so renaming a
// store method cannot silently switch a feature off.
func TestStoreAssertionsChecked(t *testing.T) {
	fset := token.NewFileSet()
	pkgs, err := parser.ParseDir(fset, ".", func(fi os.FileInfo) bool {
		return !strings.HasSuffix(fi.Name(), "_test.go")
	}, 0)
	if err != nil {
		t.Fatal(err)
	}
	asserted := map[string]string{}
	checked := map[string]bool{}
	for _, pkg := range pkgs {
		for _, f := range pkg.Files {
			ast.Inspect(f, func(n ast.Node) bool {
				switch n := n.(type) {
				case *ast.TypeAssertExpr:
					sel, ok := n.X.(*ast.SelectorExpr)
					if !ok || (sel.Sel.Name != "store" && sel.Sel.Name != "st") {
						return true
					}
					if id, ok := n.Type.(*ast.Ident); ok {
						asserted[id.Name] = fset.Position(n.Pos()).String()
					}
				case *ast.ValueSpec:
					if len(n.Names) == 1 && n.Names[0].Name == "_" && len(n.Values) == 1 && isStorePtrNil(n.Values[0]) {
						if id, ok := n.Type.(*ast.Ident); ok {
							checked[id.Name] = true
						}
					}
				}
				return true
			})
		}
	}
	if len(asserted) == 0 {
		t.Fatal("found no store lookups; the test no longer matches the code")
	}
	var missing []string
	for name, at := range asserted {
		if !checked[name] {
			missing = append(missing, name+" ("+at+")")
		}
	}
	sort.Strings(missing)
	if len(missing) > 0 {
		t.Errorf("store interfaces looked up at run time without `var _ I = (*store.Store)(nil)`:\n  %s", strings.Join(missing, "\n  "))
	}
}

// isStorePtrNil reports whether e is (*store.Store)(nil).
func isStorePtrNil(e ast.Expr) bool {
	call, ok := e.(*ast.CallExpr)
	if !ok || len(call.Args) != 1 {
		return false
	}
	if id, ok := call.Args[0].(*ast.Ident); !ok || id.Name != "nil" {
		return false
	}
	paren, ok := call.Fun.(*ast.ParenExpr)
	if !ok {
		return false
	}
	star, ok := paren.X.(*ast.StarExpr)
	if !ok {
		return false
	}
	sel, ok := star.X.(*ast.SelectorExpr)
	if !ok || sel.Sel.Name != "Store" {
		return false
	}
	pkg, ok := sel.X.(*ast.Ident)
	return ok && pkg.Name == "store"
}
