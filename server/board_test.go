package main

import (
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func withTempWorkspace(t *testing.T) {
	t.Helper()
	oldDir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	tempDir := t.TempDir()
	if err := os.Chdir(tempDir); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(workspaceDir, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = os.Chdir(oldDir)
	})
}

func TestRunBoardToolCreateListAndUpdate(t *testing.T) {
	withTempWorkspace(t)

	if err := os.MkdirAll(filepath.Join(workspaceDir, "src"), 0755); err != nil {
		t.Fatal(err)
	}
	created := runTool("create_task", `{"id":"task-1","role":"coder","goal":"Implementirati validaciju","scope":["src/"],"allowed_commands":["go test ./..."],"working_dir":".","acceptance":["testovi prolaze"]}`)
	if !strings.Contains(created, "dodan") {
		t.Fatalf("create_task = %q", created)
	}

	listed := runTool("list_tasks", `{}`)
	if !strings.Contains(listed, "task-1 | ready | coder | Implementirati validaciju") {
		t.Fatalf("list_tasks = %q", listed)
	}

	updated := runTool("update_task", `{"id":"task-1","status":"done","owner":"lightning","attempt":1,"result":"Implementirano"}`)
	if !strings.Contains(updated, "ažuriran") {
		t.Fatalf("update_task = %q", updated)
	}

	tasks, err := loadTasks()
	if err != nil {
		t.Fatal(err)
	}
	if len(tasks) != 1 {
		t.Fatalf("broj zadataka = %d", len(tasks))
	}
	if tasks[0].Status != TaskStatusDone || tasks[0].Owner != "lightning" || tasks[0].Attempt != 1 {
		t.Fatalf("zadatak nije ažuriran: %+v", tasks[0])
	}
}

func TestRunBoardToolRejectsInvalidTask(t *testing.T) {
	withTempWorkspace(t)

	result := runTool("create_task", `{"id":"","role":"coder","goal":"Test"}`)
	if !strings.Contains(result, "obavezni") {
		t.Fatalf("create_task = %q", result)
	}
}

func TestCommandAllowlistUsesSafeArguments(t *testing.T) {
	tests := []struct {
		name string
		args executeCommandArgs
		want bool
	}{
		{name: "go test", args: executeCommandArgs{Program: "go", Args: []string{"test", "./..."}}, want: true},
		{name: "shell metacharacter", args: executeCommandArgs{Program: "go", Args: []string{"test", "./...\necho unsafe"}}, want: false},
		{name: "shell command is not a program", args: executeCommandArgs{Program: "sh", Args: []string{"-c", "echo unsafe"}}, want: false},
		{name: "go run is not allowed", args: executeCommandArgs{Program: "go", Args: []string{"run", "."}}, want: false},
		{name: "parent path", args: executeCommandArgs{Program: "cat", Args: []string{"../outside"}}, want: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := isCommandAllowed(tt.args); got != tt.want {
				t.Fatalf("isCommandAllowed(%+v) = %t, want %t", tt.args, got, tt.want)
			}
		})
	}
}

func TestPathInTaskScope(t *testing.T) {
	withTempWorkspace(t)
	tests := []struct {
		path  string
		scope []string
		want  bool
	}{
		{path: "src/handler.go", scope: []string{"src"}, want: true},
		{path: "src/handler.go", scope: []string{"README.md"}, want: false},
		{path: "../outside", scope: []string{"."}, want: false},
	}
	for _, tt := range tests {
		if got := pathInTaskScope(tt.path, tt.scope); got != tt.want {
			t.Errorf("pathInTaskScope(%q, %v) = %t, want %t", tt.path, tt.scope, got, tt.want)
		}
	}
}

func TestListAndReadSkills(t *testing.T) {
	withTempWorkspace(t)
	skillPath := filepath.Join(workspaceDir, ".skills", "go-tests", "SKILL.md")
	if err := os.MkdirAll(filepath.Dir(skillPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(skillPath, []byte("# Go tests\nRun focused tests first.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	listed, err := listSkills()
	if err != nil || listed != "go-tests" {
		t.Fatalf("listSkills() = %q, %v", listed, err)
	}
	content, err := readSkill("go-tests")
	if err != nil || !strings.Contains(content, "Run focused tests first.") {
		t.Fatalf("readSkill() = %q, %v", content, err)
	}
	if _, err := readSkill("../outside"); err == nil {
		t.Fatal("readSkill accepted a path traversal")
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func TestDelegateTaskRunsAndCompletes(t *testing.T) {
	withTempWorkspace(t)
	if err := os.MkdirAll(filepath.Join(workspaceDir, "project"), 0755); err != nil {
		t.Fatal(err)
	}
	created := runTool("create_task", `{"id":"task-1","role":"tester","goal":"Run tests","scope":["project"],"allowed_commands":["go test ./..."],"working_dir":".","acceptance":["Report test result"]}`)
	if !strings.Contains(created, "dodan") {
		t.Fatalf("create_task = %q", created)
	}

	client := &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		body := `{"choices":[{"message":{"role":"assistant","content":"Tests passed."}}]}`
		return &http.Response{
			StatusCode: http.StatusOK,
			Body:       io.NopCloser(strings.NewReader(body)),
			Header:     make(http.Header),
		}, nil
	})}
	result := executeDelegatedTask(client, "test-key", `{"id":"task-1"}`)
	if !strings.Contains(result, "Tests passed.") {
		t.Fatalf("delegate_task = %q", result)
	}
	tasks, err := loadTasks()
	if err != nil {
		t.Fatal(err)
	}
	if len(tasks) != 1 || tasks[0].Status != TaskStatusDone || tasks[0].Attempt != 1 {
		t.Fatalf("delegated task state = %+v", tasks)
	}
}

func TestDelegateTaskRequiresCompletedDependencies(t *testing.T) {
	withTempWorkspace(t)
	runTool("create_task", `{"id":"dep","role":"coder","goal":"Implement code","scope":["src"],"allowed_commands":["go test ./..."],"working_dir":".","acceptance":["Code exists"]}`)
	runTool("create_task", `{"id":"task","role":"tester","goal":"Test code","scope":["test"],"dependencies":["dep"],"allowed_commands":["go test ./..."],"working_dir":".","acceptance":["Tests pass"]}`)
	client := &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		t.Fatal("model call should not occur before dependency completion")
		return nil, fmt.Errorf("unexpected model call")
	})}
	result := executeDelegatedTask(client, "test-key", `{"id":"task"}`)
	if !strings.Contains(result, "nije dovršena") {
		t.Fatalf("delegate_task = %q", result)
	}
}
