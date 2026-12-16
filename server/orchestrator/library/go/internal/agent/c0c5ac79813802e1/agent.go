// Package agent vodi LLM petlju s alatima nad projektom.
// Model smije samo čitati datoteke, popisivati direktorije, pokretati deterministički
// sigurnosni pregled i predlagati novi sadržaj datoteke - nikad izvršavati naredbe
// ni mijenjati datoteke bez odobrenja korisnika.
package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"aicoder/internal/config"
	"aicoder/internal/diffutil"
	"aicoder/internal/llm"
	"aicoder/internal/project"
	"aicoder/internal/secrets"
	"aicoder/internal/security"
	"aicoder/internal/stack"
)

const (
	maxSteps           = 12
	maxToolResultChars = 6000
	maxListEntries     = 200
	maxScanFindings    = 40
)

// Result je ishod jedne agentske operacije.
type Result struct {
	Answer   string
	Changes  []diffutil.Change
	Findings []security.Finding
	Report   *security.Report
}

// Session je agentska sesija nad jednim projektom.
type Session struct {
	tree      *project.Tree
	client    llm.Client
	cfg       config.Config
	stackInfo stack.Info
}

// New stvara sesiju i prepoznaje stack projekta.
func New(tree *project.Tree, client llm.Client, cfg config.Config) *Session {
	return &Session{tree: tree, client: client, cfg: cfg, stackInfo: stack.Detect(tree)}
}

// Explain traži od modela objašnjenje koda (bez predlaganja izmjena).
func (s *Session) Explain(ctx context.Context, target string) (*Result, error) {
	user := fmt.Sprintf("Stack projekta:\n%s\n\n%s\n\nZadatak: objasni kako radi %s. Koristi alate list_files i read_file ako trebaš sadržaj, zatim odgovori kratko i konkretno (što datoteka radi, tok podataka, rizici).",
		s.stackInfo.String(), targetLine(target), describeTarget(target))
	return s.run(ctx, systemPromptExplain, user, s.tools(false), false)
}

// Review radi deterministički sigurnosni pregled i LLM pregled koda te spaja nalaze.
func (s *Session) Review(ctx context.Context, target string) (*Result, error) {
	opts := security.DefaultOptions()
	scanRoot := "."
	onlyFile := ""
	if target != "" && target != "." {
		abs, err := s.tree.Resolve(target)
		if err != nil {
			return nil, err
		}
		st, err := os.Stat(abs)
		if err != nil {
			return nil, err
		}
		if st.IsDir() {
			scanRoot = target
		} else {
			scanRoot = filepath.ToSlash(filepath.Dir(target))
			onlyFile = strings.TrimPrefix(filepath.ToSlash(target), "./")
		}
	}
	report, err := security.Scan(s.tree, scanRoot, opts)
	if err != nil {
		return nil, err
	}
	ruleFindings := report.Findings
	if onlyFile != "" {
		filtered := make([]security.Finding, 0, len(ruleFindings))
		for _, f := range ruleFindings {
			if f.File == onlyFile {
				filtered = append(filtered, f)
			}
		}
		ruleFindings = filtered
	}

	user := fmt.Sprintf("Stack projekta:\n%s\n\n%s\n\nZadatak: pregledaj kod na sigurnosne probleme (autentikacija/autorizacija, validacija unosa, injection, izlaganje tajni, nesigurne putanje, opasni API-ji za ovaj stack). Koristi alate za čitanje datoteka i scan_security za deterministički pregled. Na kraju odgovora OBAVEZNO dodaj JSON blok oblika:\n```json\n[{\"file\":\"putanja\",\"line\":12,\"severity\":\"high\",\"title\":\"...\",\"rationale\":\"...\",\"fix\":\"...\",\"evidence\":\"točan isječak retka\"}]\n```\nAko nema nalaza, vrati prazno polje [].",
		s.stackInfo.String(), targetLine(target))

	res, err := s.run(ctx, systemPromptReview, user, s.tools(false), false)
	if err != nil {
		return res, err
	}
	res.Report = report
	res.Findings = security.Reconcile(s.tree, parseLLMFindings(res.Answer), ruleFindings)
	return res, nil
}

// Propose traži prijedlog izmjene (novi sadržaj datoteke) za zadani zadatak.
// Izmjene se NE zapisuju - vraćaju se u Result.Changes i primjenjuju tek nakon odobrenja.
func (s *Session) Propose(ctx context.Context, instruction, target string) (*Result, error) {
	user := fmt.Sprintf("Stack projekta:\n%s\n\n%s\n\nZadatak: %s\n\nPročitaj potrebne datoteke alatom read_file, po potrebi pokreni scan_security, a zatim predloži izmjenu alatom propose_file s POPUNIM novim sadržajem datoteke i kratkim obrazloženjem. Datoteke se ne mijenjaju bez odobrenja korisnika.",
		s.stackInfo.String(), targetLine(target), instruction)
	return s.run(ctx, systemPromptPropose, user, s.tools(true), true)
}

// --- internals ---------------------------------------------------------------------

func targetLine(target string) string {
	if target == "" {
		return "Ciljna datoteka: -"
	}
	return "Ciljna datoteka: " + target
}

func describeTarget(target string) string {
	if target == "" {
		return "ovaj projekt"
	}
	return "datoteka/direktorij " + target
}

func (s *Session) tools(allowPropose bool) []llm.Tool {
	tools := []llm.Tool{
		{Type: "function", Function: llm.Function{
			Name:        llm.ToolListFiles,
			Description: "Prikaži sadržaj direktorija unutar projekta.",
			Parameters: map[string]any{
				"type":       "object",
				"properties": map[string]any{"path": map[string]any{"type": "string", "description": "relativna putanja, zadano \".\""}},
			},
		}},
		{Type: "function", Function: llm.Function{
			Name:        llm.ToolReadFile,
			Description: "Pročitaj tekstualnu datoteku iz projekta (tajne se redaktiraju prije slanja).",
			Parameters: map[string]any{
				"type":       "object",
				"properties": map[string]any{"path": map[string]any{"type": "string", "description": "relativna putanja datoteke"}},
				"required":   []string{"path"},
			},
		}},
		{Type: "function", Function: llm.Function{
			Name:        llm.ToolScanSecurity,
			Description: "Pokreni deterministički sigurnosni pregled datoteke ili direktorija (bez LLM-a).",
			Parameters: map[string]any{
				"type":       "object",
				"properties": map[string]any{"path": map[string]any{"type": "string", "description": "relativna putanja, zadano \".\""}},
			},
		}},
	}
	if allowPropose {
		tools = append(tools, llm.Tool{Type: "function", Function: llm.Function{
			Name:        llm.ToolProposeFile,
			Description: "Predloži novi sadržaj datoteke (puni sadržaj). Zapisuje se samo nakon odobrenja korisnika.",
			Parameters: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"path":    map[string]any{"type": "string", "description": "relativna putanja datoteke"},
					"content": map[string]any{"type": "string", "description": "puni novi sadržaj datoteke"},
					"reason":  map[string]any{"type": "string", "description": "kratko obrazloženje promjene"},
				},
				"required": []string{"path", "content"},
			},
		}})
	}
	return tools
}

// run vodi petlju: pošalji poruke modelu, izvrši tražene alate, ponovi do završnog odgovora.
func (s *Session) run(ctx context.Context, system, user string, tools []llm.Tool, allowPropose bool) (*Result, error) {
	res := &Result{}
	msgs := []llm.Message{
		{Role: llm.RoleSystem, Content: system},
		{Role: llm.RoleUser, Content: secrets.Redact(user)},
	}
	for step := 0; step < maxSteps; step++ {
		resp, err := s.client.Chat(ctx, llm.ChatRequest{
			Model:     s.cfg.Model,
			Messages:  msgs,
			Tools:     tools,
			MaxTokens: s.cfg.MaxTokens,
		})
		if err != nil {
			return res, err
		}
		if len(resp.ToolCalls) == 0 {
			res.Answer = strings.TrimSpace(resp.Content)
			return res, nil
		}
		msgs = append(msgs, llm.Message{Role: llm.RoleAssistant, Content: resp.Content, ToolCalls: resp.ToolCalls})
		for _, call := range resp.ToolCalls {
			out := s.execTool(call, res, allowPropose)
			msgs = append(msgs, llm.Message{
				Role:       llm.RoleTool,
				ToolCallID: call.ID,
				Name:       call.Function.Name,
				Content:    out,
			})
		}
	}
	return res, fmt.Errorf("LLM petlja nije završila u %d koraka", maxSteps)
}

// execTool izvršava jedan sigurni alat. Nepoznati alati se odbijaju.
func (s *Session) execTool(call llm.ToolCall, res *Result, allowPropose bool) string {
	name := call.Function.Name
	args := map[string]any{}
	if raw := strings.TrimSpace(call.Function.Arguments); raw != "" {
		if err := json.Unmarshal([]byte(raw), &args); err != nil {
			return fmt.Sprintf("ERROR: neispravni JSON argumenti za alat %s", name)
		}
	}
	switch name {
	case llm.ToolListFiles:
		entries, err := s.tree.List(argString(args, "path", "."), maxListEntries)
		if err != nil {
			return "ERROR: " + err.Error()
		}
		if len(entries) == 0 {
			return "(prazan direktorij)"
		}
		var sb strings.Builder
		for _, e := range entries {
			fmt.Fprintf(&sb, "%s\n", e.Path)
		}
		return truncateResult(sb.String())
	case llm.ToolReadFile:
		path := argString(args, "path", "")
		if path == "" {
			return "ERROR: nedostaje argument path"
		}
		text, err := s.tree.ReadTextFile(path, s.cfg.MaxFileBytes)
		if err != nil {
			return "ERROR: " + err.Error()
		}
		return truncateResult("FILE " + path + "\n" + secrets.Redact(text))
	case llm.ToolScanSecurity:
		return s.scanTool(argString(args, "path", "."))
	case llm.ToolProposeFile:
		if !allowPropose {
			return fmt.Sprintf("ERROR: alat %q nije dozvoljen u ovoj naredbi", name)
		}
		path := strings.TrimPrefix(filepath.ToSlash(strings.TrimSpace(argString(args, "path", ""))), "./")
		if path == "" {
			return "ERROR: nedostaje argument path"
		}
		if _, err := s.tree.Resolve(path); err != nil {
			return "ERROR: " + err.Error()
		}
		content := argString(args, "content", "")
		if content == "" {
			return "ERROR: nedostaje argument content"
		}
		res.Changes = append(res.Changes, diffutil.Change{
			Path:    path,
			Content: content,
			Reason:  argString(args, "reason", ""),
			IsNew:   !s.tree.Exists(path),
		})
		return "OK: prijedlog zapisan"
	default:
		return fmt.Sprintf("ERROR: alat %q nije dozvoljen (dopušteni su samo list_files, read_file, scan_security, propose_file)", name)
	}
}

// scanTool pokreće deterministički sigurnosni pregled nad datotekom ili direktorijem.
func (s *Session) scanTool(path string) string {
	opts := security.DefaultOptions()
	abs, err := s.tree.Resolve(path)
	if err != nil {
		return "ERROR: " + err.Error()
	}
	st, err := os.Stat(abs)
	if err != nil {
		return "ERROR: " + err.Error()
	}
	var findings []security.Finding
	if st.IsDir() {
		rep, err := security.Scan(s.tree, path, opts)
		if err != nil {
			return "ERROR: " + err.Error()
		}
		findings = rep.Findings
	} else {
		text, err := s.tree.ReadTextFile(path, opts.MaxFileBytes)
		if err != nil {
			return "ERROR: " + err.Error()
		}
		findings = security.ScanContent(path, text, s.stackInfo.Names(), opts)
	}
	if len(findings) == 0 {
		return "Nema nalaza."
	}
	var sb strings.Builder
	for i, f := range findings {
		if i >= maxScanFindings {
			fmt.Fprintf(&sb, "… i još %d nalaza\n", len(findings)-maxScanFindings)
			break
		}
		fmt.Fprintf(&sb, "%s:%d: [%s/%s] %s\n", f.File, f.Line, f.Severity, f.Kind, f.Title)
	}
	return truncateResult(sb.String())
}

func argString(args map[string]any, key, def string) string {
	v, ok := args[key]
	if !ok {
		return def
	}
	if s, ok := v.(string); ok {
		return s
	}
	return def
}

func truncateResult(s string) string {
	r := []rune(s)
	if len(r) <= maxToolResultChars {
		return s
	}
	return string(r[:maxToolResultChars]) + "\n… (skraćeno)"
}

// parseLLMFindings izvlači JSON polje nalaza iz odgovora modela (best-effort).
func parseLLMFindings(answer string) []security.Finding {
	start := strings.Index(answer, "[")
	end := strings.LastIndex(answer, "]")
	if start < 0 || end <= start {
		return nil
	}
	var out []security.Finding
	if err := json.Unmarshal([]byte(answer[start:end+1]), &out); err != nil {
		return nil
	}
	return out
}

const systemPromptBase = `Ti si AI coding asistent za Go, Next.js i Node.js projekte.
Pravila:
- Imaš samo alate list_files, read_file, scan_security (i propose_file kad je dopušteno). Ne možeš izvršavati naredbe ni mijenjati datoteke.
- Oznaka «REDACTED:...» u sadržaju datoteke zamjenjuje tajnu koja je uklonjena prije slanja; nikad ne izmišljaj njezinu vrijednost.
- Reference na kod piši kao datoteka:redak.
- Odgovaraj na hrvatskom, kratko i konkretno.`

const systemPromptExplain = systemPromptBase + `
Zadatak: objasni kod. Ne predlaži izmjene datoteka.`

const systemPromptReview = systemPromptBase + `
Zadatak: sigurnosni pregled koda. Nalaze na kraju sažmi u JSON polje.`

const systemPromptPropose = systemPromptBase + `
Zadatak: predloži konkretan popravak ili novi kod. Izmjenu šalješ isključivo alatom propose_file s punim novim sadržajem datoteke.`
