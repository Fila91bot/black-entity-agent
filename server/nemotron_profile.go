package main

import (
	"encoding/json"
	"strings"
)

// Run-local feedback; never blocks tools or changes worker behavior.
type nemotronProfile struct {
	goal                           string
	lastName, lastArgs, lastResult string
	repeats                        int
}

func newNemotronProfile(model, goal string) *nemotronProfile {
	if !strings.HasPrefix(model, "nvidia/nemotron-3-ultra-") {
		return nil
	}
	return &nemotronProfile{goal: goal}
}

func (p *nemotronProfile) feedback(name, args, result string) string {
	if p == nil {
		return result
	}
	var parsed any
	if json.Unmarshal([]byte(args), &parsed) == nil {
		if b, err := json.Marshal(parsed); err == nil {
			args = string(b)
		}
	}
	if name == p.lastName && args == p.lastArgs && result == p.lastResult {
		p.repeats++
	} else {
		p.repeats = 0
	}
	p.lastName, p.lastArgs, p.lastResult = name, args, result
	if p.repeats > 0 {
		result += "\n[HARNESS] Identical tool call and result repeated. Use the existing result and choose a different next action; if blocked, consider a worker."
	}
	if name == "save_plan" || name == "workflow_checkpoint" {
		result += "\n[HARNESS] Verify that the plan and deliverable match the original user goal, not an example application or a related task. Original goal:\n" + p.goal
	}
	return result
}
