package main

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestParseStringArgsNumbers(t *testing.T) {
	a, err := parseStringArgs(`{"path":"x.go","offset":500,"limit":20}`)
	if err != nil || a["offset"] != "500" || a["limit"] != "20" || a["path"] != "x.go" {
		t.Fatalf("got %v %v", a, err)
	}
	out := paginateContent(strings.Repeat("l\n", 700), a, 500)
	if !strings.Contains(out, "520") {
		t.Fatalf("pagination not applied: %q", out[len(out)-120:])
	}
}

func TestRetryable(t *testing.T) {
	cases := map[int]bool{401: true, 429: true, 500: true, 503: true, 400: false, 402: false, 404: false}
	for st, want := range cases {
		if got := isRetryableModelError(&modelHTTPError{Status: st}); got != want {
			t.Errorf("%d: got %v", st, got)
		}
	}
	if !isRetryableModelError(errors.New("net")) {
		t.Error("network should retry")
	}
}

func TestCompactHistory(t *testing.T) {
	big := strings.Repeat("ž", 2000)
	argsJSON, _ := json.Marshal(map[string]string{"path": "a.go", "content": big})
	msgs := []ChatMessage{{Role: "system", Content: strPtr(big)}, {Role: "user", Content: strPtr(big)}}
	for i := 0; i < 30; i++ {
		msgs = append(msgs, ChatMessage{Role: "assistant", Content: strPtr(""), ToolCalls: []ToolCall{{ID: "x"}}})
		msgs[len(msgs)-1].ToolCalls[0].Function.Arguments = string(argsJSON)
		msgs = append(msgs, ChatMessage{Role: "tool", ToolCallID: "x", Content: strPtr(big)})
	}
	compactHistory(msgs)
	compactHistory(msgs) // idempotent
	if len(*msgs[0].Content) != len(big) || len(*msgs[1].Content) != len(big) {
		t.Fatal("system/goal must stay")
	}
	if len(*msgs[3].Content) > 700 {
		t.Fatalf("old tool not compacted: %d", len(*msgs[3].Content))
	}
	var parsed map[string]string
	if err := json.Unmarshal([]byte(msgs[2].ToolCalls[0].Function.Arguments), &parsed); err != nil || parsed["path"] != "a.go" {
		t.Fatalf("args broken: %v", err)
	}
	last := msgs[len(msgs)-1]
	if len(*last.Content) != len(big) {
		t.Fatal("recent tool must stay")
	}
	for _, m := range msgs {
		if m.Content != nil && !strings.HasPrefix(*m.Content, "ž") && *m.Content != "" {
			t.Fatal("bad utf8 cut")
		}
	}
}

func TestListFilesSkipsNodeModules(t *testing.T) {
	dir := t.TempDir()
	old, _ := os.Getwd()
	defer os.Chdir(old)
	os.Chdir(dir)
	os.MkdirAll("workspace/project/node_modules/pkg", 0o755)
	os.WriteFile("workspace/project/node_modules/pkg/index.js", []byte("x"), 0o644)
	os.WriteFile("workspace/project/main.go", []byte("x"), 0o644)
	os.MkdirAll("workspace/.skills/a", 0o755)
	os.WriteFile("workspace/.skills/a/SKILL.md", []byte("x"), 0o644)
	out, err := listWorkspaceTree()
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out, "index.js") || !strings.Contains(out, "node_modules/ (sadržaj preskočen)") || !strings.Contains(out, "project/main.go") || !strings.Contains(out, ".skills/a/SKILL.md") {
		t.Fatalf("unexpected:\n%s", out)
	}
}

func TestVerificationEmptyFails(t *testing.T) {
	ok, rep := runVerification(t.TempDir())
	if ok || !strings.Contains(rep, "NIŠTA nije provjereno") {
		t.Fatal("empty project must fail")
	}
}

func TestReadFileNumericOffsetTool(t *testing.T) {
	dir := t.TempDir()
	old, _ := os.Getwd()
	defer os.Chdir(old)
	os.Chdir(dir)
	os.MkdirAll(filepath.Join("workspace", "project"), 0o755)
	os.WriteFile("workspace/project/big.txt", []byte(strings.Repeat("red\n", 800)), 0o644)
	out := runTool("read_file", `{"path":"project/big.txt","offset":500}`)
	if strings.Contains(out, "Greška") || !strings.Contains(out, "Prikazano linije 500-801") && !strings.HasPrefix(out, "red") {
		t.Fatalf("got %q", out[:80])
	}
}

func TestRemoveBuildArtifacts(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "main.go"), []byte("package main\n"), 0o644)
	os.WriteFile(filepath.Join(dir, "run.sh"), []byte("#!/bin/sh\necho hi\n"), 0o755)
	os.WriteFile(filepath.Join(dir, "logo.png"), []byte("\x89PNG\x00\x00data"), 0o644)
	os.WriteFile(filepath.Join(dir, "current-time"), []byte("\x7fELF\x02\x01\x00\x00rest"), 0o755)
	os.MkdirAll(filepath.Join(dir, "bin"), 0o755)
	os.WriteFile(filepath.Join(dir, "bin", "tool"), []byte("abc\x00def"), 0o755)
	removed := removeBuildArtifacts(dir)
	if len(removed) != 2 {
		t.Fatalf("removed %v", removed)
	}
	for _, keep := range []string{"main.go", "run.sh", "logo.png"} {
		if _, err := os.Stat(filepath.Join(dir, keep)); err != nil {
			t.Errorf("%s must stay", keep)
		}
	}
}

func TestExtractModel(t *testing.T) {
	g, m := extractModel("[ORCH_MODEL: anthropic/claude-sonnet-5.5]\nNapravi X")
	if m != "anthropic/claude-sonnet-5.5" || g != "Napravi X" {
		t.Fatalf("%q %q", g, m)
	}
	g, m = extractModel("Izvrši plan.txt:\n\n[ORCH_MODEL:anthropic/claude-opus-5.5] Napravi Y")
	if m != "anthropic/claude-opus-5.5" || strings.Contains(g, "ORCH_MODEL") {
		t.Fatalf("%q %q", g, m)
	}
	if _, m = extractModel("bez oznake"); m != "" {
		t.Fatal(m)
	}
	b, _ := json.Marshal(ChatMessage{Role: "assistant", Content: optionalText("  ")})
	if !strings.Contains(string(b), `"content":null`) {
		t.Fatal(string(b))
	}
}
