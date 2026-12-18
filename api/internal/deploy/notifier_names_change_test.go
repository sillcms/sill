package deploy_test

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"strings"
	"testing"
)

// TestEveryNotifierCallNamesItsChange fails for a non-test call to
// PublicContentChangedTx that passes no Change, so a store cannot queue a
// publish whose history row names neither who nor what.
func TestEveryNotifierCallNamesItsChange(t *testing.T) {
	fset := token.NewFileSet()
	calls := 0
	err := filepath.WalkDir("..", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return err
		}
		file, err := parser.ParseFile(fset, path, nil, 0)
		if err != nil {
			return err
		}
		ast.Inspect(file, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			sel, ok := call.Fun.(*ast.SelectorExpr)
			if !ok || sel.Sel.Name != "PublicContentChangedTx" {
				return true
			}
			calls++
			// ctx, tx, tags, then at least one Change.
			if len(call.Args) < 4 {
				t.Errorf("%s calls PublicContentChangedTx without naming its change", fset.Position(call.Pos()))
			}
			return true
		})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if calls == 0 {
		t.Fatal("found no PublicContentChangedTx calls; the walk is looking in the wrong place")
	}
}
