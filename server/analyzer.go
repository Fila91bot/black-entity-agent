package main

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

// analyzeTask is owned by the orchestrator; it never executes generated tests.
func analyzeTask(task Task) (bool, string) {
	files := map[string]bool{}
	for _, scope := range task.Scope {
		path, err := safeWorkspacePath(scope)
		if err != nil {
			return false, err.Error()
		}
		err = filepath.WalkDir(path, func(p string, d os.DirEntry, e error) error {
			if e != nil {
				return e
			}
			if d.IsDir() && skipDirName(d.Name()) {
				return filepath.SkipDir
			}
			if d.Type()&os.ModeSymlink == 0 && !d.IsDir() && strings.HasSuffix(p, ".go") {
				files[p] = true
			}
			return nil
		})
		if err != nil {
			return false, fmt.Sprintf("Scope %s: %v", scope, err)
		}
	}
	if len(files) == 0 {
		return true, "Analyzer: N/A (nema Go datoteka u scopeu)"
	}
	var paths []string
	for p := range files {
		paths = append(paths, p)
	}
	sort.Strings(paths)
	dirs := map[string]bool{}
	var issues []string
	for _, p := range paths {
		fset := token.NewFileSet()
		f, err := parser.ParseFile(fset, p, nil, parser.AllErrors)
		if err != nil {
			issues = append(issues, err.Error())
			continue
		}
		dirs[filepath.Dir(p)] = true
		if strings.HasSuffix(p, "_test.go") {
			issues = append(issues, analyzeTestSafety(fset, f)...)
		}
	}
	if len(issues) > 0 {
		return false, "Analyzer FAIL:\n" + strings.Join(issues, "\n")
	}
	var packages []string
	for d := range dirs {
		packages = append(packages, d)
	}
	sort.Strings(packages)
	for _, d := range packages {
		// Compile tests without running init or TestMain.
		tmp, err := os.MkdirTemp("", "worker-analyzer-")
		if err != nil {
			return false, err.Error()
		}
		r := runVerificationStep(d, "Analyzer compile", "go", false, "test", "-c", "-o", filepath.Join(tmp, "test.bin"), ".")
		os.RemoveAll(tmp)
		if !r.Passed {
			return false, r.Output
		}
	}
	return true, fmt.Sprintf("Analyzer PASS: syntax, test safety patterns, package/test compilation (%d Go files)", len(paths))
}

func analyzeTestSafety(fset *token.FileSet, f *ast.File) []string {
	var issues []string
	aliases := map[string]string{}
	for _, i := range f.Imports {
		p, _ := strconv.Unquote(i.Path.Value)
		if p != "os" && p != "path/filepath" {
			continue
		}
		name := filepath.Base(p)
		if i.Name != nil {
			name = i.Name.Name
		}
		aliases[name] = p
	}
	ast.Inspect(f, func(n ast.Node) bool {
		c, ok := n.(*ast.CallExpr)
		if !ok || len(c.Args) == 0 {
			return true
		}
		s, ok := c.Fun.(*ast.SelectorExpr)
		if !ok {
			return true
		}
		id, ok := s.X.(*ast.Ident)
		if !ok || aliases[id.Name] != "os" {
			return true
		}
		switch s.Sel.Name {
		case "WriteFile", "Create", "Mkdir", "MkdirAll", "Remove", "RemoveAll", "Rename", "OpenFile", "Chmod", "Chown", "Chtimes", "Truncate":
		default:
			return true
		}
		for _, arg := range c.Args {
			if lit, ok := arg.(*ast.BasicLit); ok && lit.Kind == token.STRING {
				v, _ := strconv.Unquote(lit.Value)
				if filepath.IsAbs(v) {
					issues = append(issues, fmt.Sprintf("%s: test mutation uses absolute path %q; use t.TempDir()", fset.Position(c.Pos()), v))
				}
			}
		}
		if s.Sel.Name == "RemoveAll" {
			if inner, ok := c.Args[0].(*ast.CallExpr); ok {
				if sel, ok := inner.Fun.(*ast.SelectorExpr); ok {
					if pkg, ok := sel.X.(*ast.Ident); ok && aliases[pkg.Name] == "path/filepath" && sel.Sel.Name == "Dir" {
						issues = append(issues, fmt.Sprintf("%s: RemoveAll(filepath.Dir(...)) risks deleting shared directories; use t.TempDir()", fset.Position(c.Pos())))
					}
				}
			}
		}
		return true
	})
	return issues
}
