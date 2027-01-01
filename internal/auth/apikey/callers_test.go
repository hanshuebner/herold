package apikey_test

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"strings"
	"testing"
)

// TestOnlyThisPackageReadsAKeyByHash keeps every sign-in with a key on
// Authenticate: reading a row by its hash anywhere else skips the checks of
// expiry and account state.
func TestOnlyThisPackageReadsAKeyByHash(t *testing.T) {
	root := filepath.Join("..", "..", "..")
	fset := token.NewFileSet()
	seen := false
	for _, dir := range []string{"internal", "cmd", "plugins"} {
		err := filepath.WalkDir(filepath.Join(root, dir), func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return err
			}
			// The store implements the read and tests its own rows.
			if strings.HasPrefix(filepath.ToSlash(path), filepath.ToSlash(filepath.Join(root, "internal", "store"))) {
				return nil
			}
			f, err := parser.ParseFile(fset, path, nil, 0)
			if err != nil {
				return err
			}
			ast.Inspect(f, func(n ast.Node) bool {
				sel, ok := n.(*ast.SelectorExpr)
				if !ok || sel.Sel.Name != "GetAPIKeyByHash" {
					return true
				}
				if filepath.Base(filepath.Dir(path)) == "apikey" {
					seen = true
					return true
				}
				t.Errorf("%s reads an API key by hash; sign in with apikey.Authenticate", fset.Position(sel.Pos()))
				return true
			})
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	if !seen {
		t.Fatal("the walk did not reach this package; check the root path")
	}
}
