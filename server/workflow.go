package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

type workflow struct {
	stage      int
	spec       [32]byte
	research   bool
	delegated  bool
	violations int
	root       string
}

func (w *workflow) status() string {
	return "[WORKFLOW] Priprema → plan → delegiranje → kontrola → isporuka. Finalni review obavezan."
}
func (w *workflow) specHash() ([32]byte, error) {
	b, e := os.ReadFile(filepath.Join(w.root, "README.md"))
	if e == nil && len(strings.TrimSpace(string(b))) < 40 {
		e = fmt.Errorf("README je prazan ili prekratak")
	}
	return sha256.Sum256(b), e
}
func (w *workflow) checkpoint(raw string) string {
	a, e := parseStringArgs(raw)
	if e != nil || strings.TrimSpace(a["reason"]) == "" {
		return "Greška: navedi razlog."
	}
	return "Zabilježeno: " + a["reason"]
}
func (w *workflow) gate(name, raw string) string {
	if strings.HasPrefix(name, "library_") {
		if currentPlan == "" {
			return "Prvo spremi plan (save_plan)."
		}
		if _, err := w.specHash(); err != nil {
			return "Prvo napiši README i arhitekturu."
		}
	}
	if name == "delegate_task" {
		g, n := findProjectRoots(w.root)
		if len(g)+len(n) == 0 {
			return "Pripremi go.mod ili package.json prije delegiranja."
		}
	}
	return ""
}
func (w *workflow) verify() (bool, string) {
	if _, e := w.specHash(); e != nil {
		return false, "Nedostaje README: " + e.Error()
	}
	return runVerification(w.root)
}
func requiredGoTests(root, prefix string) verifyStepResult {
	ctx, cancel := context.WithTimeout(context.Background(), verificationStepTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "go", "test", "-json", "-count=1", "./...")
	cmd.Dir = root
	out, e := cmd.CombinedOutput()
	flow, functions := false, false
	for _, line := range strings.Split(string(out), "\n") {
		var event struct{ Action, Test string }
		if json.Unmarshal([]byte(line), &event) == nil && event.Action == "pass" && !strings.Contains(event.Test, "/") {
			flow = flow || strings.HasPrefix(event.Test, "TestFlow")
			functions = functions || strings.HasPrefix(event.Test, "TestFunctions")
		}
	}
	ok := e == nil && flow && functions
	status := "FAIL"
	if ok {
		status = "OK"
	}
	return verifyStepResult{Passed: ok, Output: fmt.Sprintf("--- %sgo test (obavezni testovi: %s) ---\nTestFlow=%t TestFunctions=%t\n%s", prefix, status, flow, functions, shorten(string(out), 5000))}
}
func workflowTool() ToolDef {
	return ToolDef{Type: "function", Function: ToolFunctionDef{Name: "workflow_checkpoint", Description: "Opcionalno zabilježi napredak ili odluku; reason je obavezan.", Parameters: map[string]any{"type": "object", "properties": map[string]any{"stage": map[string]any{"type": "integer"}, "reason": map[string]any{"type": "string"}}, "required": []string{"reason"}}}}
}
