package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// --- safeWorkspacePath ---

func TestSafeWorkspacePath_Valid(t *testing.T) {
	_, err := safeWorkspacePath("src/main.go")
	if err != nil {
		t.Errorf("očekivano ok, dobiveno: %v", err)
	}
}

func TestSafeWorkspacePath_DotDot(t *testing.T) {
	_, err := safeWorkspacePath("../etc/passwd")
	if err == nil {
		t.Error("očekivana greška za ../etc/passwd")
	}
}

func TestSafeWorkspacePath_Absolute(t *testing.T) {
	_, err := safeWorkspacePath("/etc/passwd")
	if err == nil {
		t.Error("očekivana greška za apsolutnu putanju")
	}
}

func TestSafeWorkspacePath_Empty(t *testing.T) {
	_, err := safeWorkspacePath(".")
	if err == nil {
		t.Error("očekivana greška za '.'")
	}
}

func TestSafeWorkspacePath_Symlink(t *testing.T) {
	// Stvori privremeni workspace s symlinkm koji pokazuje van
	tmp := t.TempDir()
	wsDir := filepath.Join(tmp, "workspace")
	if err := os.MkdirAll(wsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(tmp, "secret.txt")
	if err := os.WriteFile(outside, []byte("tajno"), 0o644); err != nil {
		t.Fatal(err)
	}
	linkPath := filepath.Join(wsDir, "escape")
	if err := os.Symlink(outside, linkPath); err != nil {
		t.Skip("symlink nije podržan na ovom sustavu")
	}

	// Privremeno zamijeni workspaceDir
	origWd, _ := os.Getwd()
	if err := os.Chdir(tmp); err != nil {
		t.Fatal(err)
	}
	defer os.Chdir(origWd)

	_, err := safeWorkspacePath("escape")
	if err == nil {
		t.Error("symlink escape trebao biti blokiran")
	}
}

// --- isCommandAllowed ---

func TestIsCommandAllowed_GoTest(t *testing.T) {
	if !isCommandAllowed(executeCommandArgs{Program: "go", Args: []string{"test", "./..."}}) {
		t.Error("go test ./... treba biti dozvoljen")
	}
}

func TestIsCommandAllowed_GoRun(t *testing.T) {
	if isCommandAllowed(executeCommandArgs{Program: "go", Args: []string{"run", "main.go"}}) {
		t.Error("go run treba biti zabranjen")
	}
}

func TestIsCommandAllowed_GoExecFlag(t *testing.T) {
	if isCommandAllowed(executeCommandArgs{Program: "go", Args: []string{"test", "-exec", "evil"}}) {
		t.Error("go test -exec treba biti zabranjen")
	}
}

func TestIsCommandAllowed_ShellMeta(t *testing.T) {
	if isCommandAllowed(executeCommandArgs{Program: "cat", Args: []string{"file; rm -rf /"}}) {
		t.Error("shell metachar treba biti zabranjen")
	}
}

func TestIsCommandAllowed_AbsolutePath(t *testing.T) {
	if isCommandAllowed(executeCommandArgs{Program: "cat", Args: []string{"/etc/passwd"}}) {
		t.Error("apsolutna putanja treba biti zabranjena")
	}
}

func TestIsCommandAllowed_DotDotArg(t *testing.T) {
	if isCommandAllowed(executeCommandArgs{Program: "cat", Args: []string{"../../etc/passwd"}}) {
		t.Error("../.. u argumentu treba biti zabranjen")
	}
}

func TestIsCommandAllowed_FindDelete(t *testing.T) {
	if isCommandAllowed(executeCommandArgs{Program: "find", Args: []string{".", "-delete"}}) {
		t.Error("find -delete treba biti zabranjen")
	}
}

func TestIsCommandAllowed_UnknownProgram(t *testing.T) {
	if isCommandAllowed(executeCommandArgs{Program: "curl", Args: []string{"http://evil.com"}}) {
		t.Error("curl treba biti zabranjen")
	}
}

// --- pathInTaskScope ---

func setupWorkspace(t *testing.T) (cleanup func()) {
	t.Helper()
	tmp := t.TempDir()
	wsDir := filepath.Join(tmp, "workspace")
	if err := os.MkdirAll(wsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	origWd, _ := os.Getwd()
	if err := os.Chdir(tmp); err != nil {
		t.Fatal(err)
	}
	return func() { os.Chdir(origWd) }
}

func TestPathInTaskScope_InScope(t *testing.T) {
	defer setupWorkspace(t)()
	if err := os.MkdirAll("workspace/src", 0o755); err != nil {
		t.Fatal(err)
	}
	if !pathInTaskScope("src/main.go", []string{"src"}) {
		t.Error("src/main.go treba biti unutar scopea src/")
	}
}

func TestPathInTaskScope_OutOfScope(t *testing.T) {
	defer setupWorkspace(t)()
	if err := os.MkdirAll("workspace/src", 0o755); err != nil {
		t.Fatal(err)
	}
	if pathInTaskScope("other/file.go", []string{"src"}) {
		t.Error("other/file.go ne treba biti unutar scopea src/")
	}
}

// --- runWorkerTool: blokada .orchestrator ---

func TestRunWorkerTool_BlocksOrchestratorWrite(t *testing.T) {
	res := runWorkerTool("write_file", `{"path":".orchestrator/tasks.jsonl","content":"inject"}`, []string{".orchestrator"})
	if !strings.Contains(res, "Greška") {
		t.Errorf("zapis u .orchestrator trebao biti blokiran, dobiveno: %s", res)
	}
}

func TestRunWorkerTool_BlocksOrchestratorSubpath(t *testing.T) {
	res := runWorkerTool("write_file", `{"path":".orchestrator/evil.json","content":"x"}`, []string{".orchestrator"})
	if !strings.Contains(res, "Greška") {
		t.Errorf("zapis u .orchestrator/ trebao biti blokiran, dobiveno: %s", res)
	}
}

// --- modelForRole ---

func TestModelForRole_KnownRoles(t *testing.T) {
	for _, role := range []string{"architect", "coder", "reviewer", "tester"} {
		m := modelForRole(role)
		if m == "" {
			t.Errorf("model za ulogu %q ne smije biti prazan", role)
		}
	}
}

func TestModelForRole_UnknownFallback(t *testing.T) {
	if modelForRole("unknown") != "deepseek/deepseek-v4.1-flash-1017" {
		t.Error("nepoznata uloga treba vratiti worker model")
	}
}

func TestSafeWorkspacePath_NestedSymlink(t *testing.T) {
	tmp := t.TempDir()
	wsDir := filepath.Join(tmp, "workspace")
	outside := filepath.Join(tmp, "outside")
	if err := os.MkdirAll(wsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(outside, 0o755); err != nil {
		t.Fatal(err)
	}
	linkPath := filepath.Join(wsDir, "escape")
	if err := os.Symlink(outside, linkPath); err != nil {
		t.Skip("symlink nije podržan na ovom sustavu")
	}
	origWd, _ := os.Getwd()
	if err := os.Chdir(tmp); err != nil {
		t.Fatal(err)
	}
	defer os.Chdir(origWd)

	_, err := safeWorkspacePath("escape/newsubdir/secret.txt")
	if err == nil {
		t.Error("ugniježđeni symlink escape trebao biti blokiran")
	}
}

func TestIsCommandAllowed_GoEqualsFlags(t *testing.T) {
	for _, args := range [][]string{
		{"test", "-exec=evil"},
		{"test", "--exec=evil"},
		{"build", "-C=/etc"},
		{"vet", "-toolexec=evil"},
		{"build", "-overlay=evil.json"},
	} {
		if isCommandAllowed(executeCommandArgs{Program: "go", Args: args}) {
			t.Errorf("go %v treba biti zabranjen", args)
		}
	}
}

func TestIsCommandAllowed_FindSymlinkFollow(t *testing.T) {
	for _, flag := range []string{"-L", "-H", "-follow", "-fprint0", "-fls"} {
		if isCommandAllowed(executeCommandArgs{Program: "find", Args: []string{flag, "."}}) {
			t.Errorf("find %s treba biti zabranjen", flag)
		}
	}
}

func TestTruncateCommandOutput(t *testing.T) {
	var lines []string
	for i := 0; i < 300; i++ {
		lines = append(lines, "line")
	}
	out := truncateCommandOutput(strings.Join(lines, "\n"), 80, 120)
	if strings.Contains(out, "offset=200") {
		t.Error("ne smije nuditi offset=200 za execute_command")
	}
	if !strings.Contains(out, "preskočeno 100") {
		t.Errorf("neočekivan izlaz: %s", out)
	}
}

func TestHybridWorkerRouting(t *testing.T) {
	old := modelName
	defer func() { modelName = old }()
	for _, agent := range []string{defaultModel, "anthropic/claude-sonnet-5.5", "anthropic/claude-opus-5.5", "nvidia/nemotron-3.5-lightning:free", "deepseek/deepseek-v4.1-flash-1017"} {
		modelName = agent
		want := "deepseek/deepseek-v4.1-flash-1017"
		if agent == want {
			want = "openai/gpt-oss-120b"
		}
		if got := modelForRole("coder"); got != want {
			t.Fatalf("%s: got %s want %s", agent, got, want)
		}
	}
}
