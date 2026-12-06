package usecases_test

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"strings"
	"testing"
)

// TestVariantsGuard enforces rule R5 mechanically: every TestUC_* function must
// contain at least 3 named t.Run subtests (happy + negative + boundary), either
// via 3+ explicit t.Run(...) calls or a table-driven loop over a slice/map literal
// with >= 3 entries.
func TestVariantsGuard(t *testing.T) {
	fset := token.NewFileSet()
	var checked int

	err := filepath.WalkDir(".", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || !strings.HasSuffix(d.Name(), "_uc_test.go") {
			return nil
		}
		file, parseErr := parser.ParseFile(fset, path, nil, 0)
		if parseErr != nil {
			t.Errorf("parse %s: %v", path, parseErr)
			return nil
		}
		for _, decl := range file.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Body == nil || !strings.HasPrefix(fn.Name.Name, "TestUC_") {
				continue
			}
			checked++
			count := countVariants(fn.Body)
			if count < 3 {
				pos := fset.Position(fn.Pos())
				t.Errorf("%s:%d: %s has %d subtest variant(s), want >= 3 (happy + negative + boundary per R5)",
					path, pos.Line, fn.Name.Name, count)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("WalkDir: %v", err)
	}
	if checked == 0 {
		t.Fatal("variants_guard_test found 0 TestUC_* functions")
	}
}

func countVariants(body *ast.BlockStmt) int {
	// Track slice/map literal lengths assigned to variables in the function body,
	// so `for _, tc := range cases { t.Run(tc.name, ...) }` counts len(cases).
	tableLens := map[string]int{}
	ast.Inspect(body, func(n ast.Node) bool {
		switch stmt := n.(type) {
		case *ast.AssignStmt:
			if len(stmt.Lhs) == 1 && len(stmt.Rhs) == 1 {
				if id, ok := stmt.Lhs[0].(*ast.Ident); ok {
					if cl, ok := stmt.Rhs[0].(*ast.CompositeLit); ok {
						if l := compositeLen(cl); l > 0 {
							tableLens[id.Name] = l
						}
					}
				}
			}
		case *ast.ValueSpec:
			if len(stmt.Names) == 1 && len(stmt.Values) == 1 {
				if cl, ok := stmt.Values[0].(*ast.CompositeLit); ok {
					if l := compositeLen(cl); l > 0 {
						tableLens[stmt.Names[0].Name] = l
					}
				}
			}
		}
		return true
	})

	total := 0
	var walk func(node ast.Node, inLoopMult int)
	walk = func(node ast.Node, inLoopMult int) {
		if node == nil {
			return
		}
		switch n := node.(type) {
		case *ast.RangeStmt:
			mult := 0
			switch x := n.X.(type) {
			case *ast.CompositeLit:
				mult = compositeLen(x)
			case *ast.Ident:
				mult = tableLens[x.Name]
			}
			if mult > 0 {
				walk(n.Body, mult)
				return
			}
		case *ast.CallExpr:
			if isTRunCall(n) {
				if inLoopMult > 0 {
					total += inLoopMult
				} else {
					total++
				}
			}
			for _, arg := range n.Args {
				walk(arg, inLoopMult)
			}
			return
		}
		ast.Inspect(node, func(child ast.Node) bool {
			if child == node {
				return true
			}
			switch child.(type) {
			case *ast.RangeStmt, *ast.CallExpr:
				walk(child, inLoopMult)
				return false
			}
			return true
		})
	}
	walk(body, 0)
	return total
}

func compositeLen(cl *ast.CompositeLit) int {
	switch cl.Type.(type) {
	case *ast.ArrayType, *ast.MapType:
		return len(cl.Elts)
	}
	return 0
}

func isTRunCall(call *ast.CallExpr) bool {
	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok || sel.Sel.Name != "Run" {
		return false
	}
	if id, ok := sel.X.(*ast.Ident); ok && id.Name == "t" {
		return true
	}
	return false
}
