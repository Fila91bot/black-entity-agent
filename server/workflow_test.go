package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestWorkflowPreparation(t *testing.T) {
	w := workflow{root: t.TempDir()}
	if w.gate("delegate_task", "{}") == "" {
		t.Fatal("missing module accepted")
	}
	if w.gate("write_file", "{}") != "" {
		t.Fatal("preparation blocked")
	}
	if ok, _ := w.verify(); ok {
		t.Fatal("missing README accepted")
	}
}
func TestWorkflowRequiresExecutedTests(t *testing.T) {
	d := t.TempDir()
	os.WriteFile(filepath.Join(d, "go.mod"), []byte("module example.com/test\n\ngo 1.22\n"), 0600)
	os.WriteFile(filepath.Join(d, "main.go"), []byte("package sample\nfunc Value() int{return 1}\n"), 0600)
	if requiredGoTests(d, "").Passed {
		t.Fatal("no tests accepted")
	}
	os.WriteFile(filepath.Join(d, "main_test.go"), []byte("package sample\nimport \"testing\"\nfunc TestFlow(t *testing.T){if Value()!=1{t.Fatal(\"bad\")}}\nfunc TestFunctions(t *testing.T){if Value()!=1{t.Fatal(\"bad\")}}\n"), 0600)
	if v := requiredGoTests(d, ""); !v.Passed {
		t.Fatal(v.Output)
	}
}
