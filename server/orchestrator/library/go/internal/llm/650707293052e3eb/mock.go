package llm

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
)

// Nazivi alata koje agent nudi modelu.
const (
	ToolListFiles    = "list_files"
	ToolReadFile     = "read_file"
	ToolScanSecurity = "scan_security"
	ToolProposeFile  = "propose_file"
)

// MockClient je offline LLM provider: deterministican, bez mreže i bez troškova.
// Ponašanje je opisano u dokumentaciji paketa (types.go).
type MockClient struct {
	calls int
}

// NewMock stvara novi mock klijent.
func NewMock() *MockClient { return &MockClient{} }

// Chat implementira deterministicnu skriptu opisanu u dokumentaciji paketa.
func (m *MockClient) Chat(ctx context.Context, req ChatRequest) (Message, error) {
	if err := ctx.Err(); err != nil {
		return Message{}, err
	}
	hasTool := func(name string) bool {
		for _, t := range req.Tools {
			if t.Function.Name == name {
				return true
			}
		}
		return false
	}

	toolCount := 0
	lastTool := ""
	lastToolContent := ""
	for _, msg := range req.Messages {
		if msg.Role == RoleTool {
			toolCount++
			lastTool = msg.Name
			lastToolContent = msg.Content
		}
	}
	userText := ""
	for i := len(req.Messages) - 1; i >= 0; i-- {
		if req.Messages[i].Role == RoleUser {
			userText = req.Messages[i].Content
			break
		}
	}
	target := mockTargetPath(req.Messages)

	// 1) prvi korak: popis datoteka
	if toolCount == 0 && len(req.Tools) > 0 && hasTool(ToolListFiles) {
		return m.toolCall(ToolListFiles, map[string]any{"path": "."}), nil
	}
	// 2) nakon popisa: pročitaj ciljnu datoteku
	if lastTool == ToolListFiles && target != "" && hasTool(ToolReadFile) {
		return m.toolCall(ToolReadFile, map[string]any{"path": target}), nil
	}
	// 3) nakon čitanja: predloži izmjenu ako korisnik traži promjenu
	if lastTool == ToolReadFile && target != "" && hasTool(ToolProposeFile) && containsChangeVerb(userText) {
		content := mockContentFromReadResult(lastToolContent) + "\n// aicoder mock: predložena izmjena\n"
		return m.toolCall(ToolProposeFile, map[string]any{
			"path":    target,
			"content": content,
			"reason":  "mock predlog",
		}), nil
	}
	// 4) i 5) završni tekst
	return mockFinalMessage(req), nil
}

func (m *MockClient) toolCall(name string, args map[string]any) Message {
	m.calls++
	payload, _ := json.Marshal(args)
	return Message{
		Role: RoleAssistant,
		ToolCalls: []ToolCall{{
			ID:       fmt.Sprintf("mock-call-%d", m.calls),
			Type:     "function",
			Function: FunctionCall{Name: name, Arguments: string(payload)},
		}},
	}
}

// mockTargetPath traži ciljnu datoteku u zadnjoj korisničkoj poruci.
func mockTargetPath(messages []Message) string {
	for i := len(messages) - 1; i >= 0; i-- {
		if messages[i].Role != RoleUser {
			continue
		}
		for _, line := range strings.Split(messages[i].Content, "\n") {
			trimmed := strings.TrimSpace(line)
			if strings.HasPrefix(trimmed, "Ciljna datoteka:") {
				p := strings.TrimSpace(strings.TrimPrefix(trimmed, "Ciljna datoteka:"))
				if p != "" && p != "-" {
					return p
				}
				return ""
			}
		}
		for _, f := range strings.Fields(messages[i].Content) {
			f = strings.Trim(f, "\"'`,;:()")
			if strings.Contains(f, "/") || strings.Contains(f, ".") {
				return f
			}
		}
		return ""
	}
	return ""
}

var changeVerbs = []string{
	"popravi", "ispravi", "fix", "generiraj", "generate", "dodaj", "kreiraj",
	"create", "refactor", "preuredi", "napiši", "prepravi", "dopuni",
}

func containsChangeVerb(s string) bool {
	lower := strings.ToLower(s)
	for _, kw := range changeVerbs {
		if strings.Contains(lower, kw) {
			return true
		}
	}
	return false
}

// mockContentFromReadResult vadi sadržaj iz read_file rezultata ("FILE <putanja>\n<sadržaj>").
func mockContentFromReadResult(result string) string {
	if strings.HasPrefix(result, "FILE ") {
		if idx := strings.Index(result, "\n"); idx >= 0 {
			return result[idx+1:]
		}
		return ""
	}
	return "// aicoder mock: novi sadržaj\n"
}

func mockFinalMessage(req ChatRequest) Message {
	var sb strings.Builder
	toolCount := 0
	var toolLines []string
	for _, msg := range req.Messages {
		if msg.Role != RoleTool {
			continue
		}
		toolCount++
		first := msg.Content
		if idx := strings.Index(first, "\n"); idx >= 0 {
			first = first[:idx]
		}
		r := []rune(strings.TrimSpace(first))
		if len(r) > 120 {
			r = r[:120]
		}
		toolLines = append(toolLines, fmt.Sprintf("tool %s: %s", msg.Name, string(r)))
	}
	lastUser := ""
	for i := len(req.Messages) - 1; i >= 0; i-- {
		if req.Messages[i].Role == RoleUser {
			lastUser = strings.Join(strings.Fields(req.Messages[i].Content), " ")
			break
		}
	}
	if r := []rune(lastUser); len(r) > 200 {
		lastUser = string(r[:200])
	}
	fmt.Fprintf(&sb, "MOCK LLM (bez mreže)\nmodel: %s\nprimljeno poruka: %d\ntool rezultata: %d\n",
		req.Model, len(req.Messages), toolCount)
	for _, l := range toolLines {
		sb.WriteString(l)
		sb.WriteString("\n")
	}
	fmt.Fprintf(&sb, "zaključak: %s\n", lastUser)
	return Message{Role: RoleAssistant, Content: sb.String()}
}
