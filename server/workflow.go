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
	executed := map[string]map[string]bool{}
	flow, functions := false, false
	for _, line := range strings.Split(string(out), "\n") {
		var event struct{ Action, Test, Package string }
		if json.Unmarshal([]byte(line), &event) == nil && event.Action == "pass" && !strings.Contains(event.Test, "/") {
			if strings.HasPrefix(event.Test, "TestFlow") || strings.HasPrefix(event.Test, "TestFunctions") {
				if executed[event.Package] == nil {
					executed[event.Package] = map[string]bool{}
				}
				executed[event.Package][event.Test] = true
			}
			flow = flow || strings.HasPrefix(event.Test, "TestFlow")
			functions = functions || strings.HasPrefix(event.Test, "TestFunctions")
		}
	}
	ok := e == nil && flow && functions
	if ok {
		if err := checkTestBodies(ctx, root, executed); err != nil {
			ok = false
			out = append([]byte("AST: "+err.Error()+"\n"), out...)
		}
	}
	status := "FAIL"
	if ok {
		status = "OK"
	}
	return verifyStepResult{Passed: ok, Output: fmt.Sprintf("--- %sgo test (obavezni testovi: %s) ---\nTestFlow=%t TestFunctions=%t\n%s", prefix, status, flow, functions, goTestSummary(out, e, ok))}
}
func workflowTool() ToolDef {
	return ToolDef{Type: "function", Function: ToolFunctionDef{Name: "workflow_checkpoint", Description: "Opcionalno zabilježi napredak ili odluku; reason je obavezan.", Parameters: map[string]any{"type": "object", "properties": map[string]any{"stage": map[string]any{"type": "integer"}, "reason": map[string]any{"type": "string"}}, "required": []string{"reason"}}}}
}

// Keep diagnostics from failing tests even when successful packages fill the log.
func goTestSummary(out []byte, runErr error, ok bool) string {
	type event struct{ Action, Package, Test, Output string }
	var events []event
	failed := map[string]bool{}
	var notes, details, raw strings.Builder
	if runErr != nil {
		fmt.Fprintln(&notes, runErr)
	}
	count := 0
	for _, line := range strings.Split(string(out), "\n") {
		var e event
		if json.Unmarshal([]byte(line), &e) != nil {
			if strings.TrimSpace(line) != "" {
				fmt.Fprintln(&raw, line)
			}
			continue
		}
		if e.Action == "pass" && e.Test != "" && !strings.Contains(e.Test, "/") {
			count++
		}
		if e.Action == "fail" || e.Action == "build-fail" {
			failed[e.Package+"\n"+e.Test] = true
			fmt.Fprintln(&notes, "FAIL", e.Package, e.Test)
		}
		if e.Output != "" {
			events = append(events, e)
		}
	}
	if ok {
		return fmt.Sprintf("Prošlo testova (bez podtestova): %d", count)
	}
	for _, e := range events {
		if e.Action == "build-output" || failed[e.Package+"\n"+e.Test] {
			details.WriteString(e.Output)
		}
	}
	return shorten(notes.String(), 800) + shorten(raw.String(), 1200) + shorten(truncateCommandOutput(details.String(), 30, 15), 5000)
}
