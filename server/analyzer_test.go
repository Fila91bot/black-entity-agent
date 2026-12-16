package main

import (
	"go/parser"
	"go/token"
	"testing"
)

func TestAnalyzerSafety(t *testing.T) {
	for _, tc := range []struct {
		body string
		bad  bool
	}{
		{`os.WriteFile("/etc/passwd",nil,0600)`, true},
		{`os.RemoveAll(filepath.Dir(p))`, true},
		{`os.WriteFile(filepath.Join(t.TempDir(),"file"),nil,0600)`, false},
	} {
		fs := token.NewFileSet()
		f, e := parser.ParseFile(fs, "sample_test.go", "package x; import (\"os\"; \"path/filepath\"); func test(){"+tc.body+"}", 0)
		if e != nil {
			t.Fatal(e)
		}
		if got := len(analyzeTestSafety(fs, f)) > 0; got != tc.bad {
			t.Fatalf("%s: got %v", tc.body, got)
		}
	}
}
