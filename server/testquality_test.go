package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestReviewRejectsEmptyOrFakeTests(t *testing.T) {
	d := t.TempDir()
	writeFiles(t, d, map[string]string{"go.mod": "module example\n\ngo 1.22\n", "value.go": "package example\nfunc Value()int{return 2}\n", "README.md": "Value should return one. This is a regression test for final verification."})
	for _, tc := range []struct {
		body string
		ok   bool
	}{
		{"", false}, {"_ = Value()", false}, {"if 1!=1{t.Fatal()}", false}, {"x:=2;if x!=2{t.Fatal()}", false}, {"x:=Value();if x!=x{t.Fatal()}", false}, {"checkValue(t)", true},
	} {
		src := "package example\nimport \"testing\"\nfunc checkValue(t *testing.T){t.Helper();if Value()!=2{t.Fatal()}}\nfunc TestFlow(t *testing.T){" + tc.body + "}\nfunc TestFunctions(t *testing.T){checkValue(t)}"
		if e := os.WriteFile(filepath.Join(d, "value_test.go"), []byte(src), 0600); e != nil {
			t.Fatal(e)
		}
		r := requiredGoTests(d, "")
		if r.Passed != tc.ok || (!tc.ok && !strings.Contains(r.Output, "AST:")) {
			t.Fatalf("%q %s", tc.body, r.Output)
		}
	}
}
