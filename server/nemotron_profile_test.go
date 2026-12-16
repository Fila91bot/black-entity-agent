package main

import (
	"strings"
	"testing"
)

func TestNemotronProfileFeedback(t *testing.T) {
	p := newNemotronProfile("nvidia/nemotron-3-ultra-test", "Build an audit CLI")
	if got := p.feedback("list_files", `{}`, "files"); got != "files" {
		t.Fatal(got)
	}
	if got := p.feedback("list_files", `{ }`, "files"); !strings.Contains(got, "Identical") {
		t.Fatal(got)
	}
	if got := p.feedback("list_files", `{}`, "changed"); got != "changed" {
		t.Fatal(got)
	}
	if got := p.feedback("save_plan", `{}`, "ok"); !strings.Contains(got, "Build an audit CLI") {
		t.Fatal(got)
	}
	q := newNemotronProfile("deepseek/test", "goal")
	if q != nil || q.feedback("save_plan", "{}", "ok") != "ok" {
		t.Fatal("other model affected")
	}
}
