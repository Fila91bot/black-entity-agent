package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestBuildProjectOverview(t *testing.T) {
	dir := t.TempDir()
	os.MkdirAll(filepath.Join(dir, "node_modules", "x"), 0o755)
	os.WriteFile(filepath.Join(dir, "node_modules", "x", "a.go"), []byte("package x\nfunc Skip() {}"), 0o644)
	os.WriteFile(filepath.Join(dir, "types.go"), []byte("package main\n\ntype Finding struct {\n\tPath string\n\tLine int\n}\n\nfunc (f Finding) String() string { return f.Path }\n\nfunc Scan(root string) ([]Finding, error) { return nil, nil }\n"), 0o644)
	os.WriteFile(filepath.Join(dir, "broken.go"), []byte("package main\nfunc Half( {"), 0o644) // ne smije paničariti
	os.WriteFile(filepath.Join(dir, "a.ts"), []byte("export async function hello(x: string) {\n}\nconst hidden = 1\n"), 0o644)

	currentPlan = ""
	defer func() { currentPlan = "" }()
	savePlanTool(map[string]string{"plan": "types.go: Finding; main.go: CLI"})

	ov := buildProjectOverview(dir)
	for _, want := range []string{overviewMarker, "types.go", "type Finding struct{ Path string; Line int }", "func Scan(root string)", "func (f Finding) String() string", "export async function hello", "PLAN", "types.go: Finding; main.go: CLI"} {
		if !strings.Contains(ov, want) {
			t.Errorf("nedostaje %q u pregledu:\n%s", want, ov)
		}
	}
	if strings.Contains(ov, "Skip") || strings.Contains(ov, "hidden") {
		t.Errorf("pregled ne smije sadržavati node_modules ni ne-exportane TS stvari:\n%s", ov)
	}
}

func TestOverviewIsBounded(t *testing.T) {
	dir := t.TempDir()
	for i := 0; i < 200; i++ {
		var sb strings.Builder
		sb.WriteString("package main\n")
		for j := 0; j < 100; j++ {
			sb.WriteString("func F" + strings.Repeat("x", 50) + string(rune('a'+j%26)) + string(rune('a'+i%26)) + string(rune('a'+(i/26)%26)) + string(rune('a'+(j/26)%26)) + "() {}\n")
		}
		os.WriteFile(filepath.Join(dir, "f"+string(rune('a'+i%26))+string(rune('a'+i/26))+".go"), []byte(sb.String()), 0o644)
	}
	if ov := buildProjectOverview(dir); len(ov) > overviewMaxBytes+planMaxBytes+2000 {
		t.Fatalf("pregled prevelik: %d", len(ov))
	}
}

func TestWithOverviewReplacesOld(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "a.go"), []byte("package main\nfunc A() {}\n"), 0o644)
	msgs := []ChatMessage{{Role: "system", Content: strPtr("s")}, {Role: "user", Content: strPtr("cilj")}}
	msgs = withOverview(msgs, dir)
	os.WriteFile(filepath.Join(dir, "b.go"), []byte("package main\nfunc B() {}\n"), 0o644)
	msgs = withOverview(msgs, dir)
	n := 0
	for _, m := range msgs {
		if m.Content != nil && strings.HasPrefix(*m.Content, overviewMarker) {
			n++
			if !strings.Contains(*m.Content, "func B()") {
				t.Error("pregled nije osvježen")
			}
		}
	}
	if n != 1 || len(msgs) != 3 {
		t.Fatalf("očekivan točno 1 pregled na kraju, imam %d (poruka %d)", n, len(msgs))
	}
}

func TestSmartCompactKeepsCode(t *testing.T) {
	code := strings.Repeat("x", 650) // iznad 300, ispod 700: write_file sadržaj ostaje
	wargs, _ := json.Marshal(map[string]string{"path": "a.go", "content": code})
	list := strings.Repeat("l\n", 800)
	read := strings.Repeat("r", 3000)
	msgs := []ChatMessage{{Role: "system", Content: strPtr("s")}, {Role: "user", Content: strPtr("g")}}
	add := func(id, name, args, res string) {
		tc := ToolCall{ID: id}
		tc.Function.Name = name
		tc.Function.Arguments = args
		msgs = append(msgs, ChatMessage{Role: "assistant", Content: strPtr(""), ToolCalls: []ToolCall{tc}})
		msgs = append(msgs, ChatMessage{Role: "tool", ToolCallID: id, Content: strPtr(res)})
	}
	add("1", "write_file", string(wargs), "Zapisano")
	add("2", "list_files", "{}", list)
	add("3", "read_file", `{"path":"a.go"}`, read)
	for i := 0; i < 10; i++ {
		add("n"+string(rune('a'+i)), "list_files", "{}", "ok")
	}
	compactHistory(msgs)
	if !strings.Contains(msgs[2].ToolCalls[0].Function.Arguments, code) {
		t.Error("sadržaj write_file ne smije biti izbrisan")
	}
	if l := len(*msgs[5].Content); l > 400 {
		t.Errorf("list_files treba jako rezati, ima %d", l)
	}
	if l := len(*msgs[7].Content); l < 900 || l > 1400 {
		t.Errorf("read_file treba sažeti, ne obrisati: %d", l)
	}
}
