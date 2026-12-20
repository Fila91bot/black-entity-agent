package main

import (
	"context"
	"encoding/json"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"os/exec"
	"path/filepath"
	"strings"
)

type testPackage struct {
	Dir, ImportPath                              string
	GoFiles, CgoFiles, TestGoFiles, XTestGoFiles []string
}

// Inspect only selected files for this build and tests observed passing in go test -json.
func checkTestBodies(ctx context.Context, root string, executed map[string]map[string]bool) error {
	cmd := exec.CommandContext(ctx, "go", "list", "-json", "./...")
	cmd.Dir = root
	out, err := cmd.Output()
	if err != nil {
		return fmt.Errorf("go list: %w", err)
	}
	dec := json.NewDecoder(strings.NewReader(string(out)))
	checked := 0
	for {
		var p testPackage
		err := dec.Decode(&p)
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
		tests := executed[p.ImportPath]
		if len(tests) == 0 {
			continue
		}
		prod := map[string]bool{}
		helpers := map[string]*ast.FuncDecl{}
		for _, file := range append(append(append(p.GoFiles, p.CgoFiles...), p.TestGoFiles...), p.XTestGoFiles...) {
			src, e := parser.ParseFile(token.NewFileSet(), filepath.Join(p.Dir, file), nil, 0)
			if e != nil {
				return e
			}
			for _, decl := range src.Decls {
				fn, ok := decl.(*ast.FuncDecl)
				if !ok {
					continue
				}
				if strings.HasSuffix(file, "_test.go") {
					helpers[fn.Name.Name] = fn
				} else {
					prod[fn.Name.Name] = true
				}
			}
		}
		for name := range tests {
			fn := helpers[name]
			if fn == nil {
				return fmt.Errorf("%s: nije pronađeno tijelo testa", name)
			}
			evidence := testEvidence{prod: prod, helpers: helpers, seen: map[string]bool{}}
			evidence.visit(fn)
			if !evidence.called || !evidence.checked {
				return fmt.Errorf("%s.%s: nedostaje poziv implementacije ili stvarna provjera rezultata (poziv=%t, provjera=%t)", p.ImportPath, name, evidence.called, evidence.checked)
			}
			checked++
		}
	}
	if checked < 2 {
		return fmt.Errorf("nisu potvrđena oba izvorna testa")
	}
	return nil
}

type testEvidence struct {
	prod            map[string]bool
	helpers         map[string]*ast.FuncDecl
	seen            map[string]bool
	called, checked bool
}

func meaningful(expr ast.Expr) bool {
	if b, ok := expr.(*ast.BinaryExpr); ok {
		if x, ok := b.X.(*ast.Ident); ok {
			if y, ok := b.Y.(*ast.Ident); ok && x.Name == y.Name {
				return false
			}
		}
	}
	found := false
	ast.Inspect(expr, func(n ast.Node) bool {
		if id, ok := n.(*ast.Ident); ok && id.Name != "true" && id.Name != "false" && id.Name != "nil" {
			found = true
		}
		return !found
	})
	return found
}

func (e *testEvidence) visit(fn *ast.FuncDecl) {
	if fn == nil || fn.Body == nil || e.seen[fn.Name.Name] {
		return
	}
	e.seen[fn.Name.Name] = true
	var stack []ast.Node
	ast.Inspect(fn.Body, func(n ast.Node) bool {
		if n == nil {
			stack = stack[:len(stack)-1]
			return true
		}
		stack = append(stack, n)
		c, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		var name, base string
		switch f := c.Fun.(type) {
		case *ast.Ident:
			name = f.Name
		case *ast.SelectorExpr:
			name = f.Sel.Name
			if id, ok := f.X.(*ast.Ident); ok {
				base = id.Name
			}
		case *ast.IndexExpr:
			if id, ok := f.X.(*ast.Ident); ok {
				name = id.Name
			}
		}
		if e.prod[name] || name == "ServeHTTP" || name == "Do" || name == "CombinedOutput" || name == "Output" || name == "RoundTrip" || base == "http" && (name == "Get" || name == "Post") {
			e.called = true
		}
		if h := e.helpers[name]; h != nil {
			e.visit(h)
		}
		if base == "assert" || base == "require" || base == "is" || name == "Check" || name == "Expect" {
			for _, arg := range c.Args {
				if id, ok := arg.(*ast.Ident); ok && id.Name == "t" {
					continue
				}
				if meaningful(arg) {
					e.checked = true
				}
			}
		}
		switch name {
		case "Fatal", "Fatalf", "Error", "Errorf", "Fail", "FailNow":
			if base == "fmt" || base == "log" || base == "" {
				break
			}
			for _, ancestor := range stack {
				switch v := ancestor.(type) {
				case *ast.IfStmt:
					if meaningful(v.Cond) {
						e.checked = true
					}
				case *ast.SwitchStmt:
					if v.Tag != nil && meaningful(v.Tag) {
						e.checked = true
					}
				case *ast.SelectStmt:
					e.checked = true
				}
			}
		}
		return true
	})
}
