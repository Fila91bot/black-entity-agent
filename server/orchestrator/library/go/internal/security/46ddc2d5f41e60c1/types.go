// Package security provodi deterministički sigurnosni pregled koda (bez LLM-a)
// i spaja ga s nalazima LLM-a razlikujući potvrđene od heurističkih nalaza.
package security

import (
	"fmt"
	"sort"
	"strings"

	"aicoder/internal/project"
)

// Severity je ozbiljnost nalaza.
type Severity string

const (
	SeverityLow      Severity = "low"
	SeverityMedium   Severity = "medium"
	SeverityHigh     Severity = "high"
	SeverityCritical Severity = "critical"
)

// Kind razlikuje potvrđen problem od heurističkog nalaza.
type Kind string

const (
	KindConfirmed Kind = "confirmed"
	KindHeuristic Kind = "heuristic"
)

// Izvor nalaza.
const (
	SourceRule = "rule"
	SourceLLM  = "llm"
)

var severityRank = map[Severity]int{
	SeverityLow:      1,
	SeverityMedium:   2,
	SeverityHigh:     3,
	SeverityCritical: 4,
}

// Rank vraća brojčanu vrijednost ozbiljnosti (veće = ozbiljnije).
func (s Severity) Rank() int { return severityRank[s] }

// ParseSeverity parsira naziv ozbiljnosti.
func ParseSeverity(in string) (Severity, error) {
	s := Severity(strings.ToLower(strings.TrimSpace(in)))
	if _, ok := severityRank[s]; !ok {
		return "", fmt.Errorf("nepoznata ozbiljnost %q (dozvoljeno: low, medium, high, critical)", in)
	}
	return s, nil
}

// Finding je jedan sigurnosni nalaz.
type Finding struct {
	RuleID     string   `json:"rule_id"`
	Title      string   `json:"title"`
	File       string   `json:"file"`
	Line       int      `json:"line"`
	Severity   Severity `json:"severity"`
	Kind       Kind     `json:"kind"`
	Confidence int      `json:"confidence"`
	Source     string   `json:"source"`
	Evidence   string   `json:"evidence"`
	Rationale  string   `json:"rationale"`
	Fix        string   `json:"fix"`
	Stack      string   `json:"stack"`
}

// Options kontrolira opseg i filtriranje pregleda.
type Options struct {
	MinSeverity  Severity
	MaxFileBytes int64
	MaxFiles     int
}

// DefaultOptions vraća razumne zadane vrijednosti.
func DefaultOptions() Options {
	return Options{MinSeverity: SeverityLow, MaxFileBytes: 512 * 1024, MaxFiles: 5000}
}

// Report je rezultat sigurnosnog pregleda.
type Report struct {
	Root         string         `json:"root"`
	ScannedFiles int            `json:"scanned_files"`
	Stacks       []string       `json:"stacks"`
	Findings     []Finding      `json:"findings"`
	Counts       map[string]int `json:"counts"`
}

// Sort sortira nalaze po ozbiljnosti (silazno), datoteci i retku.
func (r *Report) Sort() {
	sort.SliceStable(r.Findings, func(i, j int) bool {
		a, b := r.Findings[i], r.Findings[j]
		if a.Severity.Rank() != b.Severity.Rank() {
			return a.Severity.Rank() > b.Severity.Rank()
		}
		if a.File != b.File {
			return a.File < b.File
		}
		return a.Line < b.Line
	})
}

// Filter vraća nalaze čija je ozbiljnost najmanje min.
func Filter(findings []Finding, min Severity) []Finding {
	out := make([]Finding, 0, len(findings))
	for _, f := range findings {
		if f.Severity.Rank() >= min.Rank() {
			out = append(out, f)
		}
	}
	return out
}

// HasAtLeast vraća true ako postoji nalaz ozbiljnosti min ili veće.
func (r *Report) HasAtLeast(min Severity) bool {
	for _, f := range r.Findings {
		if f.Severity.Rank() >= min.Rank() {
			return true
		}
	}
	return false
}

// FormatFinding vraća čitljiv višeredni prikaz jednog nalaza.
func FormatFinding(f Finding) string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "%s:%d [%s/%s] %s (%s)\n", f.File, f.Line, f.Severity, f.Kind, f.Title, f.RuleID)
	if f.Evidence != "" {
		fmt.Fprintf(&sb, "  kod: %s\n", f.Evidence)
	}
	if f.Rationale != "" {
		fmt.Fprintf(&sb, "  zašto: %s\n", f.Rationale)
	}
	if f.Fix != "" {
		fmt.Fprintf(&sb, "  popravak: %s\n", f.Fix)
	}
	return sb.String()
}

// Text vraća čitljiv izvještaj za terminal.
func (r *Report) Text() string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "Pregledano datoteka: %d\n", r.ScannedFiles)
	if len(r.Stacks) > 0 {
		fmt.Fprintf(&sb, "Stackovi: %s\n", strings.Join(r.Stacks, ", "))
	}
	if len(r.Findings) == 0 {
		sb.WriteString("Nema nalaza.\n")
		return sb.String()
	}
	fmt.Fprintf(&sb, "Nalazi: %d (critical=%d, high=%d, medium=%d, low=%d)\n\n",
		len(r.Findings), r.Counts["critical"], r.Counts["high"], r.Counts["medium"], r.Counts["low"])
	for _, f := range r.Findings {
		sb.WriteString(FormatFinding(f))
		sb.WriteString("\n")
	}
	return sb.String()
}

// countBySeverity vraća broj nalaza po ozbiljnosti.
func countBySeverity(findings []Finding) map[string]int {
	counts := map[string]int{"critical": 0, "high": 0, "medium": 0, "low": 0}
	for _, f := range findings {
		counts[string(f.Severity)]++
	}
	return counts
}

// Scan provodi deterministički sigurnosni pregled projekta ispod rel (u korijenu t).
func Scan(t *project.Tree, rel string, opts Options) (*Report, error) {
	return scanTree(t, rel, opts)
}

// ScanContent provodi pravila nad jednim sadržajem datoteke.
func ScanContent(rel, content string, stacks []string, opts Options) []Finding {
	return scanContent(rel, content, stacks, opts)
}

// Reconcile spaja LLM nalaze s determinističkim nalazima:
//   - LLM nalog se odbacuje ako datoteka ili redak ne postoje,
//   - LLM nalog ostaje heuristički (KindHeuristic, Source=llm); confidence je 75 ako je
//     njegov evidence doslovno na navedenom retku, 30 ako nije, odnosno 35 bez citata,
//   - duplikati po (datoteka, redak) se spajaju u korist determinističkog nalaza.
func Reconcile(t *project.Tree, llmFindings, ruleFindings []Finding) []Finding {
	return reconcile(t, llmFindings, ruleFindings)
}
