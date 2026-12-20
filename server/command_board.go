package main

import "strings"

var (
	goCommands         = []string{"test", "build", "vet", "fmt", "list"}
	goModCommands      = []string{"tidy", "download", "verify"}
	gofmtCommands      = []string{"-l", "-d", "."}
	npmCommands        = []string{"install", "ci", "run", "run-script", "test", "list", "ls", "outdated", "audit", "view", "--version"}
	npxCommands        = []string{"next", "tsc", "jest", "playwright", "eslint", "prettier", "--version"}
	simpleCommands     = []string{"ls", "cat", "grep", "wc", "find", "echo"}
	binaryHelpCommands = []string{"--help", "-h", "--version", "-v"}
)

func commandMember(list []string, value string) bool {
	for _, item := range list {
		if item == value {
			return true
		}
	}
	return false
}

func commandBoard() string {
	board := strings.Join([]string{
		"[TASK BOARD - AVAILABLE COMMANDS]",
		"go: " + strings.Join(goCommands, ", "),
		"go mod: " + strings.Join(goModCommands, ", "),
		"gofmt: " + strings.Join(gofmtCommands, ", "),
		"npm: " + strings.Join(npmCommands, ", "),
		"npx: " + strings.Join(npxCommands, ", "),
		"mkdir: -p, <path>",
		strings.Join(simpleCommands, ", "),
		"<relative binary>: " + strings.Join(binaryHelpCommands, ", "),
	}, "\n")
	if a := auditBoard(); a != "" {
		board += "\n" + a
	}
	return board
}

// Request-only board: no history accumulation, no agent-editable storage.
func withCommandBoard(messages []ChatMessage) []ChatMessage {
	out := append([]ChatMessage(nil), messages...)
	out = append(out, ChatMessage{Role: "user", Content: strPtr(commandBoard())})
	return out
}
