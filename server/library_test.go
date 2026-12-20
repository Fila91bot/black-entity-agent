package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLibraryAccess(t *testing.T) {
	old := libraryDir
	libraryDir = t.TempDir()
	defer func() { libraryDir = old }()
	if e := libraryInit(); e != nil {
		t.Fatal(e)
	}
	if e := os.WriteFile(filepath.Join(libraryDir, "go", "example.go"), []byte("package example"), 0644); e != nil {
		t.Fatal(e)
	}
	if r := libraryTool("library_cat", `{"path":"go/example.go"}`, true); !strings.Contains(r, "package example") {
		t.Fatal(r)
	}
	if r := libraryTool("library_import", `{"path":"go/example.go","destination":"project/example.go"}`, true); !strings.Contains(r, "Greška") {
		t.Fatal(r)
	}
	if r := libraryTool("library_cat", `{"path":"../main.go"}`, true); !strings.Contains(r, "Greška") {
		t.Fatal(r)
	}
	if e := os.Symlink("/etc/passwd", filepath.Join(libraryDir, "escape")); e != nil {
		t.Fatal(e)
	}
	if r := libraryTool("library_cat", `{"path":"escape"}`, true); !strings.Contains(r, "Greška") {
		t.Fatal(r)
	}
	for _, tool := range workerToolsSchema() {
		if tool.Function.Name == "library_import" {
			t.Fatal("worker import exposed")
		}
	}
}
func TestLibraryArchive(t *testing.T) {
	old := libraryDir
	libraryDir = t.TempDir()
	defer func() { libraryDir = old }()
	p := t.TempDir()
	for n, b := range map[string]string{"go.mod": "module example", "main.go": "package main", "main_test.go": "package main", "README.md": "readme", ".env": "SECRET"} {
		if e := os.WriteFile(filepath.Join(p, n), []byte(b), 0644); e != nil {
			t.Fatal(e)
		}
	}
	if e := libraryArchive(p, "[LIBRARY_INELIGIBLE]"); e == nil {
		t.Fatal("accepted failed review")
	}
	if e := libraryArchive(p, "OK"); e != nil {
		t.Fatal(e)
	}
	if e := libraryArchive(p, "OK"); e != nil {
		t.Fatal(e)
	}
	b, e := os.ReadFile(filepath.Join(libraryDir, "catalog.json"))
	if e != nil {
		t.Fatal(e)
	}
	if strings.Count(string(b), "main.go") != 1 || strings.Contains(string(b), "test.go") || strings.Contains(string(b), "README") || strings.Contains(string(b), ".env") {
		t.Fatal(string(b))
	}
}

func TestLibraryCapacity(t *testing.T) {
	old := libraryDir
	libraryDir = t.TempDir()
	defer func() { libraryDir = old }()
	t.Setenv("ORCH_LIBRARY_MAX_BYTES", "100")
	p := t.TempDir()
	if e := os.WriteFile(filepath.Join(p, "go.mod"), []byte("module example"), 0644); e != nil {
		t.Fatal(e)
	}
	if e := os.WriteFile(filepath.Join(p, "main.go"), []byte(strings.Repeat("x", 200)), 0644); e != nil {
		t.Fatal(e)
	}
	if e := libraryArchive(p, "OK"); e == nil {
		t.Fatal("expected capacity rejection")
	}
	used, e := libraryUsage()
	if e != nil || used > 100 {
		t.Fatalf("usage %d: %v", used, e)
	}
	t.Setenv("ORCH_LIBRARY_MAX_BYTES", "")
	if libraryLimit() != 3000000000 {
		t.Fatal("wrong default")
	}
}

func TestLibraryModuleMarker(t *testing.T) {
	old := libraryDir
	libraryDir = t.TempDir()
	defer func() { libraryDir = old }()
	if err := os.WriteFile(filepath.Join(libraryDir, "go.mod"), []byte("module archive\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := libraryInit(); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(libraryDir, "catalog.json"))
	if err != nil || strings.Contains(string(data), "go.mod") {
		t.Fatalf("catalog: %s, error: %v", data, err)
	}
	got := libraryTool("library_import", `{"path":"go.mod","destination":"project/go.mod"}`, false)
	if !strings.Contains(got, "nije komponenta") {
		t.Fatal(got)
	}
}
