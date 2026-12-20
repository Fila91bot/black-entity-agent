package main

import (
	"strings"
	"testing"
)

func TestCommandBoardPersistent(t *testing.T) {
	messages := []ChatMessage{{Role: "user", Content: strPtr("task")}}
	for i := 0; i < 50; i++ {
		out := withCommandBoard(messages)
		if len(out) != 2 || len(messages) != 1 || *out[1].Content != commandBoard() {
			t.Fatal("board missing or accumulated")
		}
	}
	for _, group := range [][]string{goCommands, goModCommands, gofmtCommands, npmCommands, npxCommands, simpleCommands, binaryHelpCommands} {
		for _, cmd := range group {
			if !strings.Contains(commandBoard(), cmd) {
				t.Fatal(cmd)
			}
		}
	}
}
