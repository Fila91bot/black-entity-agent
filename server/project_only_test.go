package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func inTempWorkspace(t *testing.T) {
	t.Helper()
	old, _ := os.Getwd()
	t.Cleanup(func() { os.Chdir(old) })
	os.Chdir(t.TempDir())
	os.MkdirAll(filepath.Join("workspace", "project"), 0o755)
}

func TestToolPathsAreRelativeToProject(t *testing.T) {
	inTempWorkspace(t)
	for _, p := range []string{"main.go", "./main.go", "project/main.go"} {
		got, err := safeProjectPath(p)
		if err != nil || !strings.HasSuffix(filepath.ToSlash(got), "workspace/project/main.go") {
			t.Fatalf("safeProjectPath(%q) = %q, %v", p, got, err)
		}
	}
	for _, p := range []string{"../x.go", "a/../../x.go", "/etc/passwd", ".orchestrator/../../x", "project/../x"} {
		if got, err := safeProjectPath(p); err == nil {
			t.Fatalf("safeProjectPath(%q) = %q, treba odbiti", p, got)
		}
	}
	if res := runTool("write_file", `{"path":"internal/a.go","content":"package a\n"}`); strings.Contains(res, "Greška") {
		t.Fatal(res)
	}
	if _, err := os.Stat("workspace/project/internal/a.go"); err != nil {
		t.Fatal("datoteka nije u project/:", err)
	}
	if _, err := os.Stat("workspace/internal"); err == nil {
		t.Fatal("datoteka je završila izvan project/")
	}
	if out := runTool("read_file", `{"path":"project/internal/a.go"}`); !strings.Contains(out, "package a") {
		t.Fatalf("read_file: %q", out)
	}
}

func TestMissingFileErrorHidesServerPath(t *testing.T) {
	inTempWorkspace(t)
	out := runTool("read_file", `{"path":"nema.go"}`)
	if strings.Contains(out, "workspace/") || strings.Contains(out, os.TempDir()) || !strings.Contains(out, "ne postoji u project/") {
		t.Fatalf("lošá poruka: %q", out)
	}
}

func TestCommandRejectionExplainsWhy(t *testing.T) {
	cases := []struct {
		args executeCommandArgs
		want string
	}{
		{executeCommandArgs{Program: "go", Args: []string{"run", "."}}, "go run"},
		{executeCommandArgs{Program: "./analyzer", Args: []string{"-t", "./testdata", "-v"}}, "SAMO s jednim argumentom"},
		{executeCommandArgs{Program: "./analyzer", Args: []string{"-t"}}, "t.TempDir()"},
		{executeCommandArgs{Program: "rm", Args: []string{"x"}}, "nije dopušten"},
		{executeCommandArgs{Program: "grep", Args: []string{"a|b", "x"}}, "nije shell"},
	}
	for _, c := range cases {
		got := commandRejection(c.args)
		if !strings.Contains(got, c.want) {
			t.Errorf("commandRejection(%+v) = %q, treba sadržavati %q", c.args, got, c.want)
		}
	}
	if commandRejection(executeCommandArgs{Program: "./app", Args: []string{"--help"}}) != "" {
		t.Error("--help vlastitog programa mora biti dopušten")
	}
	if commandRejection(executeCommandArgs{Program: "go", Args: []string{"test", "./..."}}) != "" {
		t.Error("go test mora biti dopušten")
	}
}

func TestReplaceNoMatchShowsRealContent(t *testing.T) {
	inTempWorkspace(t)
	src := "package a\n\nfunc Zbroji(a, b int) int {\n\treturn a + b\n}\n"
	runTool("write_file", `{"path":"a.go","content":"package a\n\nfunc Zbroji(a, b int) int {\n\treturn a + b\n}\n"}`)
	_ = src
	out := runTool("replace_in_file", `{"path":"a.go","old_text":"func Zbroji(a, b int) int {\n    return a - b\n}","new_text":"x"}`)
	if !strings.Contains(out, "old_text nije pronađen") || !strings.Contains(out, "func Zbroji") || !strings.Contains(out, "\\treturn a + b") {
		t.Fatalf("poruka ne pokazuje stvarni sadržaj:\n%s", out)
	}
	out = runTool("replace_in_file", `{"path":"a.go","old_text":"nepostojeci redak ovdje","new_text":"x"}`)
	if !strings.Contains(out, "Nijedan redak") || !strings.Contains(out, "package a") {
		t.Fatalf("poruka: %s", out)
	}
}

func TestAgentAbortText(t *testing.T) {
	out := agentAbortText(`{"reason":"Zadatak traži 200 koraka"}`)
	if !strings.Contains(out, "ZADATAK PREKINUT (agent): Zadatak traži 200 koraka") || !strings.Contains(out, "Finalna verifikacija: NIJE PROŠLA") {
		t.Fatal(out)
	}
	if !strings.Contains(agentAbortText("{}"), "razlog nije naveden") {
		t.Fatal("prazan razlog")
	}
}

func TestPromptHasNoSkillsAndNoOldPaths(t *testing.T) {
	for _, bad := range []string{"list_skills", "read_skill", "working_dir na \"project\""} {
		if strings.Contains(mainSystemPrompt, bad) {
			t.Errorf("prompt još sadrži %q", bad)
		}
	}
	for _, tool := range toolsSchema() {
		if tool.Function.Name == "list_skills" || tool.Function.Name == "read_skill" {
			t.Errorf("alat %s još postoji", tool.Function.Name)
		}
	}
	for _, tool := range workerToolsSchema() {
		if tool.Function.Name == "abort_task" {
			t.Error("podagent ne smije imati abort_task")
		}
	}
}
