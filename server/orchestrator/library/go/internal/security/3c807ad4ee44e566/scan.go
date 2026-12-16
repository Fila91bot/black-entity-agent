package security

import (
	"fmt"
	"path/filepath"
	"strings"

	"aicoder/internal/project"
	"aicoder/internal/stack"
)

// scannableExts su nastavci datoteka koje ulaze u sigurnosni pregled.
var scannableExts = map[string]bool{
	".go": true, ".js": true, ".jsx": true, ".ts": true, ".tsx": true,
	".mjs": true, ".cjs": true, ".mts": true, ".cts": true,
	".json": true, ".yaml": true, ".yml": true, ".toml": true,
}

// scannable vraća true za datoteke koje ima smisla sigurnosno pregledati.
func scannable(path string) bool {
	base := strings.ToLower(filepath.Base(path))
	if base == ".env" || strings.HasPrefix(base, ".env.") {
		return true
	}
	return scannableExts[strings.ToLower(filepath.Ext(base))]
}

// scanTree obilazi projekt ispod rel i vraća agregirani izvještaj.
func scanTree(t *project.Tree, rel string, opts Options) (*Report, error) {
	if opts.MinSeverity == "" {
		opts.MinSeverity = SeverityLow
	}
	if opts.MaxFileBytes <= 0 {
		opts.MaxFileBytes = DefaultOptions().MaxFileBytes
	}
	info := stack.Detect(t)
	stacks := info.Names()
	report := &Report{Root: t.Root(), Stacks: stacks}
	scanned := 0

	err := t.WalkFiles(rel, func(path string, size int64) error {
		if opts.MaxFiles > 0 && scanned >= opts.MaxFiles {
			return nil
		}
		if !scannable(path) {
			return nil
		}
		if size > opts.MaxFileBytes {
			return nil
		}
		text, err := t.ReadTextFile(path, opts.MaxFileBytes)
		if err != nil {
			return nil // binarne ili nečitljive datoteke se preskaču
		}
		scanned++
		report.Findings = append(report.Findings, scanContent(path, text, stacks, opts)...)
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("sigurnosni pregled: %w", err)
	}
	report.ScannedFiles = scanned
	report.Findings = Filter(report.Findings, opts.MinSeverity)
	report.Sort()
	report.Counts = countBySeverity(report.Findings)
	return report, nil
}

// verifyLLMFinding provjerava LLM nalaz prema stvarnom sadržaju datoteke.
// Nalaz ostaje heuristički (LLM nikad ne "potvrđuje" problem), ali confidence raste
// ako je citirani isječak doslovno prisutan na navedenom retku.
func verifyLLMFinding(t *project.Tree, f Finding) (Finding, bool) {
	f.File = strings.TrimPrefix(filepath.ToSlash(strings.TrimSpace(f.File)), "./")
	if f.File == "" || f.File == "." {
		return f, false
	}
	if !t.Exists(f.File) {
		return f, false
	}
	text, err := t.ReadTextFile(f.File, 1<<20)
	if err != nil {
		return f, false
	}
	lines := strings.Split(text, "\n")
	if f.Line < 1 || f.Line > len(lines) {
		return f, false
	}
	f.Source = SourceLLM
	f.Kind = KindHeuristic
	if f.RuleID == "" {
		f.RuleID = "LLM"
	}
	if _, ok := severityRank[f.Severity]; !ok {
		f.Severity = SeverityMedium
	}
	f.Confidence = 35
	evidence := strings.TrimSpace(f.Evidence)
	if evidence == "" {
		f.Evidence = truncate(strings.TrimSpace(lines[f.Line-1]), 200)
	} else if strings.Contains(lines[f.Line-1], evidence) {
		f.Confidence = 75
	} else {
		// citat nije na navedenom retku - zadrži heuristički nalaz s niskom pouzdanošću
		f.Confidence = 30
	}
	if f.Title == "" {
		f.Title = "LLM nalaz"
	}
	if f.Stack == "" {
		f.Stack = stack.DetectFile(f.File)
	}
	if f.Rationale == "" {
		f.Rationale = "Nalaz je predložio LLM; potrebna je ručna provjera."
	}
	if f.Fix == "" {
		f.Fix = "Provjeri nalaz ručno i primijeni odgovarajući popravak."
	}
	return f, true
}

// reconcile spaja determinističke i LLM nalaze. Duplikat po (datoteka, redak) se
// zadržava u korist determinističkog nalaza.
func reconcile(t *project.Tree, llmFindings, ruleFindings []Finding) []Finding {
	out := make([]Finding, 0, len(ruleFindings)+len(llmFindings))
	locations := map[string]bool{}
	for _, rf := range ruleFindings {
		f := rf
		if f.Source == "" {
			f.Source = SourceRule
		}
		key := fmt.Sprintf("%s|%d", f.File, f.Line)
		if locations[key] {
			continue
		}
		locations[key] = true
		out = append(out, f)
	}
	for _, lf := range llmFindings {
		norm, ok := verifyLLMFinding(t, lf)
		if !ok {
			continue
		}
		key := fmt.Sprintf("%s|%d", norm.File, norm.Line)
		if locations[key] {
			continue
		}
		locations[key] = true
		out = append(out, norm)
	}
	rep := &Report{Findings: out}
	rep.Sort()
	return rep.Findings
}
