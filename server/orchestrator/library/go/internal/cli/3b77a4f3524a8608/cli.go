// Package cli implementira naredbe alata aicoder.
package cli

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strings"

	"aicoder/internal/agent"
	"aicoder/internal/config"
	"aicoder/internal/diffutil"
	"aicoder/internal/llm"
	"aicoder/internal/project"
	"aicoder/internal/secrets"
	"aicoder/internal/security"
	"aicoder/internal/stack"
)

// Version je verzija alata.
const Version = "0.1.0"

type options struct {
	dir         string
	provider    string
	model       string
	minSeverity string
	failOn      string
	jsonOut     bool
	yes         bool
	help        bool
}

// Run izvršava naredbu i vraća izlazni kod: 0 = uspjeh, 1 = greška ili nalazi, 2 = pogrešna upotreba.
func Run(args []string, stdout, stderr io.Writer, stdin io.Reader) int {
	if len(args) == 0 {
		printHelp(stderr)
		return 2
	}
	switch args[0] {
	case "help", "-h", "--help":
		if len(args) > 1 {
			printCommandHelp(stdout, args[1])
		} else {
			printHelp(stdout)
		}
		return 0
	case "version", "--version", "-v":
		fmt.Fprintf(stdout, "aicoder %s\n", Version)
		return 0
	}

	cmd := args[0]
	opts, positional, err := parseArgs(args[1:])
	if err != nil {
		fmt.Fprintf(stderr, "greška: %v\n\n", err)
		printHelp(stderr)
		return 2
	}
	if opts.help {
		printCommandHelp(stdout, cmd)
		return 0
	}
	switch cmd {
	case "config":
		return runConfig(opts, stdout, stderr)
	case "stack":
		return runStack(opts, stdout, stderr)
	case "scan":
		return runScan(opts, positional, stdout, stderr)
	case "explain":
		return runAnalysis("explain", opts, positional, stdout, stderr)
	case "review":
		return runAnalysis("review", opts, positional, stdout, stderr)
	case "fix", "generate":
		return runPropose(opts, positional, stdout, stderr, stdin)
	default:
		fmt.Fprintf(stderr, "greška: nepoznata naredba %q\n\n", cmd)
		printHelp(stderr)
		return 2
	}
}

// flagValue vraća vrijednost zastavice iz argumenta ili sljedećeg elementa.
func flagValue(args []string, i *int, name, inline string, hasInline bool) (string, error) {
	if hasInline {
		return inline, nil
	}
	if *i+1 >= len(args) {
		return "", fmt.Errorf("zastavica --%s zahtijeva vrijednost", name)
	}
	*i++
	return args[*i], nil
}

// parseArgs razdvaja zastavice od pozicijskih argumenata.
func parseArgs(args []string) (options, []string, error) {
	opts := options{}
	var positional []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			positional = append(positional, args[i+1:]...)
			break
		}
		if !strings.HasPrefix(a, "-") || a == "-" {
			positional = append(positional, a)
			continue
		}
		name := strings.TrimLeft(a, "-")
		inline := ""
		hasInline := false
		if idx := strings.Index(name, "="); idx >= 0 {
			inline, name, hasInline = name[idx+1:], name[:idx], true
		}
		var err error
		switch name {
		case "h", "help":
			opts.help = true
		case "json":
			opts.jsonOut = true
		case "yes", "y":
			opts.yes = true
		case "dir":
			opts.dir, err = flagValue(args, &i, name, inline, hasInline)
		case "provider":
			opts.provider, err = flagValue(args, &i, name, inline, hasInline)
		case "model":
			opts.model, err = flagValue(args, &i, name, inline, hasInline)
		case "min-severity":
			opts.minSeverity, err = flagValue(args, &i, name, inline, hasInline)
		case "fail-on":
			opts.failOn, err = flagValue(args, &i, name, inline, hasInline)
		default:
			return opts, nil, fmt.Errorf("nepoznata zastavica %q", a)
		}
		if err != nil {
			return opts, nil, err
		}
	}
	return opts, positional, nil
}

func dirOrDot(dir string) string {
	if strings.TrimSpace(dir) == "" {
		return "."
	}
	return dir
}

// loadConfig učitava konfiguraciju i primjenjuje CLI nadjačavanja.
func loadConfig(opts options) (config.Config, error) {
	cfg, err := config.Load(dirOrDot(opts.dir))
	if err != nil {
		return cfg, err
	}
	if opts.provider != "" {
		cfg.Provider = strings.ToLower(strings.TrimSpace(opts.provider))
	}
	if opts.model != "" {
		cfg.Model = opts.model
	}
	return cfg, nil
}

// sessionClient otvara projekt, učitava konfiguraciju i stvara LLM klijent.
func sessionClient(opts options) (*project.Tree, config.Config, llm.Client, error) {
	tree, err := project.Open(dirOrDot(opts.dir))
	if err != nil {
		return nil, config.Config{}, nil, err
	}
	cfg, err := loadConfig(opts)
	if err != nil {
		return nil, cfg, nil, err
	}
	if err := cfg.Validate(); err != nil {
		return nil, cfg, nil, err
	}
	client, err := llm.New(cfg, nil)
	if err != nil {
		return nil, cfg, nil, err
	}
	return tree, cfg, client, nil
}

func runConfig(opts options, stdout, stderr io.Writer) int {
	cfg, err := loadConfig(opts)
	if err != nil {
		fmt.Fprintf(stderr, "greška: %v\n", err)
		return 1
	}
	fmt.Fprint(stdout, cfg.Describe())
	return 0
}

func runStack(opts options, stdout, stderr io.Writer) int {
	tree, err := project.Open(dirOrDot(opts.dir))
	if err != nil {
		fmt.Fprintf(stderr, "greška: %v\n", err)
		return 1
	}
	info := stack.Detect(tree)
	if opts.jsonOut {
		if err := writeJSON(stdout, info); err != nil {
			fmt.Fprintf(stderr, "greška: %v\n", err)
			return 1
		}
		return 0
	}
	fmt.Fprintln(stdout, info.String())
	return 0
}

func runScan(opts options, positional []string, stdout, stderr io.Writer) int {
	tree, err := project.Open(dirOrDot(opts.dir))
	if err != nil {
		fmt.Fprintf(stderr, "greška: %v\n", err)
		return 1
	}
	secOpts := security.DefaultOptions()
	if opts.minSeverity != "" {
		sev, err := security.ParseSeverity(opts.minSeverity)
		if err != nil {
			fmt.Fprintf(stderr, "greška: %v\n", err)
			return 2
		}
		secOpts.MinSeverity = sev
	}
	target := "."
	if len(positional) > 0 {
		target = positional[0]
	}
	report, err := security.Scan(tree, target, secOpts)
	if err != nil {
		fmt.Fprintf(stderr, "greška: %v\n", err)
		return 1
	}
	if opts.jsonOut {
		if err := writeJSON(stdout, report); err != nil {
			fmt.Fprintf(stderr, "greška: %v\n", err)
			return 1
		}
	} else {
		fmt.Fprint(stdout, report.Text())
	}
	if opts.failOn != "" {
		sev, err := security.ParseSeverity(opts.failOn)
		if err != nil {
			fmt.Fprintf(stderr, "greška: %v\n", err)
			return 2
		}
		if report.HasAtLeast(sev) {
			return 1
		}
	}
	return 0
}

// runAnalysis izvršava "explain" i "review" naredbe.
func runAnalysis(kind string, opts options, positional []string, stdout, stderr io.Writer) int {
	target := ""
	if len(positional) > 0 {
		target = positional[0]
	}
	tree, cfg, client, err := sessionClient(opts)
	if err != nil {
		fmt.Fprintf(stderr, "greška: %v\n", err)
		return 1
	}
	ctx := context.Background()
	sess := agent.New(tree, client, cfg)
	var res *agent.Result
	if kind == "explain" {
		res, err = sess.Explain(ctx, target)
	} else {
		res, err = sess.Review(ctx, target)
	}
	if err != nil {
		fmt.Fprintf(stderr, "greška: %v\n", err)
		return 1
	}
	if kind == "explain" {
		fmt.Fprintln(stdout, res.Answer)
		if opts.jsonOut {
			return 0
		}
		return 0
	}
	if opts.jsonOut {
		payload := struct {
			Answer   string             `json:"answer"`
			Findings []security.Finding `json:"findings"`
			Scanned  int                `json:"scanned_files"`
			Stacks   []string           `json:"stacks"`
		}{Answer: res.Answer, Findings: res.Findings}
		if res.Report != nil {
			payload.Scanned = res.Report.ScannedFiles
			payload.Stacks = res.Report.Stacks
		}
		if err := writeJSON(stdout, payload); err != nil {
			fmt.Fprintf(stderr, "greška: %v\n", err)
			return 1
		}
		return 0
	}
	if res.Answer != "" {
		fmt.Fprintf(stdout, "=== LLM pregled ===\n%s\n\n", res.Answer)
	}
	printFindings(stdout, "=== Sigurnosni nalazi (deterministički + LLM) ===", res.Findings)
	return 0
}

// runPropose izvršava "fix" i "generate": predloži izmjene, prikaži diff, traži odobrenje.
func runPropose(opts options, positional []string, stdout, stderr io.Writer, stdin io.Reader) int {
	if len(positional) == 0 {
		fmt.Fprintln(stderr, "greška: potreban je opis zadatka")
		fmt.Fprintln(stderr)
		printCommandHelp(stderr, "fix")
		return 2
	}
	instruction := positional[0]
	target := ""
	if len(positional) > 1 {
		target = positional[1]
	}
	tree, cfg, client, err := sessionClient(opts)
	if err != nil {
		fmt.Fprintf(stderr, "greška: %v\n", err)
		return 1
	}
	sess := agent.New(tree, client, cfg)
	res, err := sess.Propose(context.Background(), instruction, target)
	if err != nil {
		fmt.Fprintf(stderr, "greška: %v\n", err)
		return 1
	}
	if len(res.Changes) == 0 {
		if res.Answer != "" {
			fmt.Fprintln(stdout, res.Answer)
		}
		fmt.Fprintln(stdout, "Nema predloženih izmjena.")
		return 0
	}
	if res.Answer != "" {
		fmt.Fprintln(stdout, res.Answer)
		fmt.Fprintln(stdout)
	}
	preview, err := diffutil.Preview(tree, res.Changes)
	if err != nil {
		fmt.Fprintf(stderr, "greška: %v\n", err)
		return 1
	}
	if preview == "" {
		fmt.Fprintln(stdout, "Predložene izmjene ne mijenjaju sadržaj datoteka.")
		return 0
	}
	fmt.Fprint(stdout, preview)

	safe := make([]diffutil.Change, 0, len(res.Changes))
	for _, ch := range res.Changes {
		if strings.Contains(ch.Content, secrets.RedactedPrefix) {
			fmt.Fprintf(stderr, "upozorenje: predloženi sadržaj za %s sadrži oznaku «REDACTED:…» - izmjena se ne primjenjuje jer bi uništila tajnu u datoteci.\n", ch.Path)
			continue
		}
		safe = append(safe, ch)
	}
	if len(safe) == 0 {
		fmt.Fprintln(stderr, "nijedna izmjena nije primijenjena.")
		return 1
	}
	if !opts.yes && !confirm(stdin, stdout, safe) {
		fmt.Fprintln(stdout, "Izmjene nisu primijenjene (izvorni kod je nepromijenjen).")
		return 0
	}
	written, err := diffutil.Apply(tree, safe)
	if err != nil {
		fmt.Fprintf(stderr, "greška: %v\n", err)
		return 1
	}
	fmt.Fprintf(stdout, "Primijenjeno izmjena: %d (%s)\n", len(written), strings.Join(written, ", "))
	return 0
}

// confirm pita korisnika za odobrenje primjene izmjena.
func confirm(stdin io.Reader, stdout io.Writer, changes []diffutil.Change) bool {
	fmt.Fprintf(stdout, "\nPrimijeniti %d izmjena? [y/N] ", len(changes))
	line, err := bufio.NewReader(stdin).ReadString('\n')
	if err != nil && line == "" {
		return false
	}
	switch strings.ToLower(strings.TrimSpace(line)) {
	case "y", "yes", "da", "d":
		return true
	}
	return false
}

func printFindings(stdout io.Writer, title string, findings []security.Finding) {
	fmt.Fprintln(stdout, title)
	if len(findings) == 0 {
		fmt.Fprintln(stdout, "Nema nalaza.")
		return
	}
	fmt.Fprintf(stdout, "Ukupno nalaza: %d\n\n", len(findings))
	for _, f := range findings {
		fmt.Fprint(stdout, security.FormatFinding(f))
		fmt.Fprintln(stdout)
	}
}

func writeJSON(stdout io.Writer, v any) error {
	enc := json.NewEncoder(stdout)
	enc.SetIndent("", "  ")
	enc.SetEscapeHTML(false)
	return enc.Encode(v)
}

func printHelp(w io.Writer) {
	fmt.Fprint(w, helpText)
}

func printCommandHelp(w io.Writer, cmd string) {
	if text, ok := commandHelp[cmd]; ok {
		fmt.Fprint(w, text)
		return
	}
	printHelp(w)
}

const helpText = `aicoder ` + Version + ` - CLI AI coding agent za Go, Next.js i Node.js

UPOTREBA
  aicoder <naredba> [opcije] [argumenti]

NAREDBE
  help [naredba]              prikaži pomoć (ili pomoć za naredbu)
  version                     prikaži verziju
  config                      prikaži efektivnu konfiguraciju (ključ je maskiran)
  stack                       prepoznaj stack projekta (Go, Next.js, Node.js)
  scan [putanja]              sigurnosni pregled BEZ LLM-a (radi offline)
  explain [putanja]           objasni kod pomoću LLM-a
  review [putanja]            sigurnosni pregled: deterministička pravila + LLM
  fix <opis> [putanja]        predloži popravak (diff + odobrenje prije zapisa)
  generate <opis> [putanja]   generiraj novi kod (diff + odobrenje prije zapisa)

OPCIJE
  --dir DIR                   korijen projekta (zadano: .)
  --provider openai|mock      LLM provider; "mock" radi offline bez troškova
  --model NAME                naziv modela (nadjačava AICODER_MODEL)
  --json                      strojno čitljiv izlaz (scan, stack, review)
  --yes                       odobri primjenu predloženih izmjena bez pitanja
  --min-severity SEV          scan: low|medium|high|critical (zadano: low)
  --fail-on SEV               scan: izlazni kod 1 ako postoji nalaz >= SEV
  -h, --help                  prikaži pomoć

OKRUŽENJE
  AICODER_API_KEY (ili OPENAI_API_KEY)   API ključ (obavezan za provider openai)
  AICODER_BASE_URL (ili OPENAI_BASE_URL) OpenAI-compatible base URL
  AICODER_MODEL, AICODER_PROVIDER, AICODER_MAX_TOKENS,
  AICODER_TIMEOUT_SECONDS, AICODER_MAX_FILE_BYTES

SIGURNOST
  * Tajne se redaktiraju prije slanja modelu («REDACTED:vrsta»).
  * Pristup datotekama je ograničen na korijen projekta (symlink bijeg je odbijen).
  * Model ne može izvršavati naredbe; smije samo čitati, skenirati i predložiti izmjenu.
  * Izvorni kod se mijenja isključivo nakon izričitog odobrenja (--yes ili "y").

IZLAZNI KODOVI
  0 uspjeh, 1 greška ili nalazi iznad --fail-on, 2 pogrešna upotreba
`

var commandHelp = map[string]string{
	"scan": `aicoder scan [putanja] [opcije]

Deterministički sigurnosni pregled bez LLM-a. Pokriva autentikaciju/autorizaciju,
validaciju unosa, injection, izlaganje tajni, nesigurne putanje i opasne API-je
za Go, Next.js i Node.js. Svaki nalaz sadrži datoteku, redak, ozbiljnost,
vrstu (confirmed|heuristic), obrazloženje i prijedlog popravka.

Opcije:
  --dir DIR              korijen projekta (zadano: .)
  --min-severity SEV     low|medium|high|critical (zadano: low)
  --fail-on SEV          izlazni kod 1 ako postoji nalaz >= SEV
  --json                 JSON izlaz

Primjeri:
  aicoder scan
  aicoder scan src/api --min-severity high
  aicoder scan --json --fail-on high
`,
	"explain": `aicoder explain [putanja] [opcije]

Objašnjava kod pomoću LLM-a. Model čita datoteke alatima read_file/list_files,
a tajne se prije slanja redaktiraju.

Opcije: --dir DIR, --provider openai|mock, --model NAME
`,
	"review": `aicoder review [putanja] [opcije]

Sigurnosni pregled: deterministička pravila + LLM analiza. LLM nalazi su uvijek
označeni kao heuristic; potvrđeni su samo nalazi determinističkih pravila.

Opcije: --dir DIR, --provider openai|mock, --model NAME, --json
`,
	"fix": `aicoder fix <opis> [putanja] [opcije]

Predlaže popravak i prikazuje unified diff. Datoteke se mijenjaju samo nakon
odobrenja (interaktivni "y" ili --yes).

Opcije: --dir DIR, --provider openai|mock, --model NAME, --yes
`,
	"generate": `aicoder generate <opis> [putanja] [opcije]

Generira novi kod ili novu datoteku i prikazuje unified diff. Zapis samo nakon
odobrenja (interaktivni "y" ili --yes).

Opcije: --dir DIR, --provider openai|mock, --model NAME, --yes
`,
	"stack": `aicoder stack [opcije]

Prepoznaje stack projekta na temelju go.mod, package.json i next konfiguracije.
Opcije: --dir DIR, --json
`,
	"config": `aicoder config [opcije]

Prikazuje efektivnu konfiguraciju (API ključ je maskiran).
Opcije: --dir DIR, --provider openai|mock, --model NAME
`,
}
