// Package stack prepoznaje tehnološki stack projekta (Go, Next.js, Node.js).
package stack

import (
	"fmt"
	"path/filepath"
	"strings"

	"aicoder/internal/project"
)

const (
	NameGo     = "go"
	NameNextJS = "nextjs"
	NameNodeJS = "nodejs"
	NameAny    = "unknown"
)

// Stack je prepoznati stack s dokazima.
type Stack struct {
	Name       string   `json:"name"`
	Confidence int      `json:"confidence"`
	Evidence   []string `json:"evidence"`
}

// Info je rezultat detekcije stacka.
type Info struct {
	Stacks  []Stack `json:"stacks"`
	Primary string  `json:"primary"`
}

// Names vraća nazive svih prepoznatih stackova.
func (i Info) Names() []string {
	names := make([]string, 0, len(i.Stacks))
	for _, s := range i.Stacks {
		names = append(names, s.Name)
	}
	return names
}

// String vraća čitljiv opis detekcije za CLI ispis.
func (i Info) String() string {
	if len(i.Stacks) == 0 {
		return "stack: nije prepoznat (nema go.mod ni package.json)"
	}
	parts := make([]string, 0, len(i.Stacks))
	for _, s := range i.Stacks {
		ev := strings.Join(s.Evidence, ", ")
		if ev == "" {
			ev = "-"
		}
		parts = append(parts, fmt.Sprintf("%s (%d%%, dokaz: %s)", s.Name, s.Confidence, ev))
	}
	return fmt.Sprintf("primarni stack: %s\nstackovi: %s", i.Primary, strings.Join(parts, "; "))
}

// Detect prepoznaje stack projekta na temelju go.mod, package.json i next konfiguracije.
func Detect(t *project.Tree) Info {
	var goEv, nodeEv, nextEv []string
	seen := 0
	_ = t.WalkFiles(".", func(rel string, size int64) error {
		seen++
		if seen > 2000 {
			return nil
		}
		if strings.Count(rel, "/") > 2 {
			return nil
		}
		switch filepath.Base(rel) {
		case "go.mod":
			goEv = append(goEv, rel)
		case "package.json":
			data, err := t.ReadFile(rel)
			nodeEv = append(nodeEv, rel)
			if err == nil && strings.Contains(string(data), `"next"`) {
				nextEv = append(nextEv, rel+" (ovisnost next)")
			}
		case "next.config.js", "next.config.mjs", "next.config.ts", "next.config.cjs":
			nextEv = append(nextEv, rel)
		}
		return nil
	})

	var stacks []Stack
	if len(goEv) > 0 {
		stacks = append(stacks, Stack{Name: NameGo, Confidence: 95, Evidence: goEv})
	}
	if len(nextEv) > 0 && len(nodeEv) == 0 {
		nodeEv = append(nodeEv, nextEv...)
	}
	if len(nodeEv) > 0 {
		conf := 90
		if len(nextEv) > 0 {
			conf = 60
		}
		stacks = append(stacks, Stack{Name: NameNodeJS, Confidence: conf, Evidence: nodeEv})
	}
	if len(nextEv) > 0 {
		stacks = append(stacks, Stack{Name: NameNextJS, Confidence: 85, Evidence: nextEv})
	}

	info := Info{Stacks: stacks}
	best := 0
	for _, s := range stacks {
		if s.Confidence > best {
			best = s.Confidence
			info.Primary = s.Name
		}
	}
	if info.Primary == "" {
		info.Primary = NameAny
	}
	return info
}

// DetectFile određuje stack na temelju putanje datoteke.
func DetectFile(rel string) string {
	p := strings.ToLower(filepath.ToSlash(rel))
	switch filepath.Ext(p) {
	case ".go":
		return NameGo
	case ".tsx", ".jsx":
		return NameNextJS
	case ".js", ".mjs", ".cjs", ".ts", ".mts", ".cts":
		if strings.HasPrefix(p, "app/") || strings.Contains(p, "/app/") ||
			strings.HasPrefix(p, "pages/") || strings.Contains(p, "/pages/") ||
			strings.Contains(p, "/components/") || strings.HasPrefix(p, "components/") {
			return NameNextJS
		}
		return NameNodeJS
	}
	return NameAny
}
