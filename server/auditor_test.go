package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAuditCriteriaLimits(t *testing.T) {
	in := auditInput{Phase: "criteria"}
	for _, c := range [][]string{nil, {"a", "b", "c", "d", "e"}, {"a\nb"}} {
		if validateAudit(in, auditOutput{Criteria: c}) == nil {
			t.Fatalf("accepted invalid criteria %q", c)
		}
	}
	if err := validateAudit(in, auditOutput{Criteria: []string{"Validate input", "Verify requested behavior"}}); err != nil {
		t.Fatal(err)
	}
}
func TestAuditDecisionFailClosed(t *testing.T) {
	in := auditInput{Phase: "review"}
	for _, o := range []auditOutput{{Decision: "OK"}, {Decision: "REJECTED"}, {Decision: "APPROVED", Findings: []string{"bug"}}} {
		if validateAudit(in, o) == nil {
			t.Fatalf("accepted invalid verdict %+v", o)
		}
	}
	if err := validateAudit(in, auditOutput{Decision: "APPROVED"}); err != nil {
		t.Fatal(err)
	}
}
func TestAuditSnapshotChange(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "main.go")
	if err := os.WriteFile(p, []byte("package main"), 0600); err != nil {
		t.Fatal(err)
	}
	_, a, e := auditSnapshot(dir)
	if e != nil {
		t.Fatal(e)
	}
	if err := os.WriteFile(p, []byte("package main // changed"), 0600); err != nil {
		t.Fatal(err)
	}
	_, b, e := auditSnapshot(dir)
	if e != nil || a == b {
		t.Fatal("change not detected", e)
	}
	if err := os.Symlink(p, filepath.Join(dir, "link")); err != nil {
		t.Fatal(err)
	}
	if _, _, e := auditSnapshot(dir); e == nil {
		t.Fatal("symlink accepted")
	}
}

func TestAuditBoardPinned(t *testing.T) {
	old := auditCriteria
	defer func() { auditCriteria = old }()
	auditCriteria = []string{"Provjeri ulaz", "Sačuvaj podatke"}
	history := []ChatMessage{{Role: "user", Content: strPtr("test")}}
	for i := 0; i < 50; i++ {
		compactHistory(history)
		sent := withCommandBoard(history)
		if len(sent) != 2 || len(history) != 1 || !strings.Contains(*sent[1].Content, "go: test") || strings.Count(*sent[1].Content, "2. Sačuvaj podatke") != 1 {
			t.Fatal("board lost")
		}
	}
	if validateAudit(auditInput{Phase: "criteria"}, auditOutput{Criteria: []string{strings.Repeat("x ", 26)}}) == nil {
		t.Fatal("long criterion")
	}
}
