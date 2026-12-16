package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func TestStudioLogHandler_MissingAndPresent(t *testing.T) {
	tmp := t.TempDir()
	oldLog := logPath
	defer func() { logPath = oldLog }()

	logPath = filepath.Join(tmp, "missing.log")
	req := httptest.NewRequest(http.MethodGet, "/api/studio/log", nil)
	w := httptest.NewRecorder()
	studioLogHandler(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200 for missing log, got %d", w.Code)
	}
	var resp map[string]string
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("invalid json: %v", err)
	}
	if resp["log"] != "" {
		t.Fatalf("expected empty log, got %q", resp["log"])
	}

	logPath = filepath.Join(tmp, "agent.log")
	if err := os.WriteFile(logPath, []byte("Finalna verifikacija: PROŠLA\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	w2 := httptest.NewRecorder()
	studioLogHandler(w2, req)
	if w2.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", w2.Code)
	}
	if err := json.Unmarshal(w2.Body.Bytes(), &resp); err != nil {
		t.Fatalf("invalid json: %v", err)
	}
	if resp["log"] != "Finalna verifikacija: PROŠLA\n" {
		t.Fatalf("unexpected log: %q", resp["log"])
	}
}

func TestStudioFilesHandler_MissingAndNormal(t *testing.T) {
	tmp := t.TempDir()
	oldApp := appDir
	defer func() { appDir = oldApp }()
	appDir = tmp

	req := httptest.NewRequest(http.MethodGet, "/api/studio/files", nil)
	w := httptest.NewRecorder()
	studioFilesHandler(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200 when project dir missing, got %d", w.Code)
	}
	var resp struct {
		Files []struct {
			Path    string `json:"path"`
			Content string `json:"content"`
		} `json:"files"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("invalid json: %v", err)
	}
	if len(resp.Files) != 0 {
		t.Fatalf("expected 0 files, got %d", len(resp.Files))
	}

	proj := filepath.Join(tmp, "workspace", "project")
	if err := os.MkdirAll(filepath.Join(proj, "node_modules", "pkg"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(proj, "main.go"), []byte("package main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(proj, "node_modules", "pkg", "x.js"), []byte("ignored"), 0o644); err != nil {
		t.Fatal(err)
	}

	w2 := httptest.NewRecorder()
	studioFilesHandler(w2, req)
	if w2.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", w2.Code)
	}
	if err := json.Unmarshal(w2.Body.Bytes(), &resp); err != nil {
		t.Fatalf("invalid json: %v", err)
	}
	if len(resp.Files) != 1 || resp.Files[0].Path != "main.go" {
		t.Fatalf("unexpected files: %+v", resp.Files)
	}
}
