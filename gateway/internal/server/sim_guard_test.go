package server

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"testing"
)

func simCallName(expr ast.Expr) string {
	switch e := expr.(type) {
	case *ast.Ident:
		return e.Name
	case *ast.SelectorExpr:
		return simCallName(e.X) + "." + e.Sel.Name
	}
	return ""
}

func TestSimFilesAvoidRealProcessSocketAndRandomIO(t *testing.T) {
	paths, err := filepath.Glob("sim*_test.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range paths {
		f, err := parser.ParseFile(token.NewFileSet(), path, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		ast.Inspect(f, func(n ast.Node) bool {
			switch n := n.(type) {
			case *ast.CallExpr:
				name := simCallName(n.Fun)
				switch name {
				case "startProcess", "os.Pipe", "exec.Command", "rand.Read":
					t.Errorf("%s: simulator uses real I/O call %s", path, name)
				}
			case *ast.SelectorExpr:
				if x, ok := n.X.(*ast.Ident); ok && x.Name == "rand" && n.Sel.Name == "Reader" {
					t.Errorf("%s: simulator uses the real random reader", path)
				}
			}
			return true
		})
	}
}
