package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"io/fs"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	// defaultModel je besplatni model koji se koristi kad zadatak ne traži drugi.
	defaultModel   = "nvidia/nemotron-3-ultra-550b-a55b:free"
	workspaceDir   = "./workspace"
	maxSteps       = 90
	maxWorkerSteps = 30

	// verificationReserveSteps - koliko zadnjih koraka glavne petlje je
	// rezervirano za prisilnu finalnu verifikaciju, umjesto da model sam
	// odluči kad (ili uopće) pokrenuti build/test prije isteka koraka.
	verificationReserveSteps = 15
	// finishWarningSteps - kad preostane ovoliko koraka, model dobije jasno
	// upozorenje da procijeni koliko mu treba do kraja i, ako ne stane,
	// hitno nađe rješenje koje stane (bez mijenjanja smisla i funkcionalnosti).
	finishWarningSteps = 25
	// isto za podagente (30 koraka) - proporcionalno manje
	workerFinishWarningSteps = 8
	// repairStepsPerRound - dodatni koraci po krugu popravka kad se
	// potroše svi koraci, a provjera ne prolazi.
	repairStepsPerRound = 6
	// maxRepairRounds - koliko puta orchestrator da modelu priliku da
	// popravi kod nakon što je neovisna verifikacija pala, prije nego
	// zadatak proglasi neuspjelim umjesto "gotovim".
	maxRepairRounds = 3
	// verificationStepTimeout - vremensko ograničenje za svaku pojedinu
	// build/test naredbu unutar finalne verifikacije (npm install zna
	// potrajati dulje od uobičajenih 60s koje ima execute_command).
	verificationStepTimeout = 300 * time.Second
)

// apiEndpoint se može promijeniti env varijablom ORCH_API_ENDPOINT (samo za
// testiranje s lažnim serverom); inače je uvijek OpenRouter.
var apiEndpoint = func() string {
	if v := os.Getenv("ORCH_API_ENDPOINT"); v != "" {
		return v
	}
	return "https://openrouter.ai/api/v1/chat/completions"
}()

// ─── Odabir modela ──────────────────────────────────────────────────────────
// Model se bira po zadatku: Next.js app u cilj (goal) stavi oznaku
// [ORCH_MODEL: <openrouter-id>], a orchestrator je ovdje pročita i makne iz
// cilja. Bez oznake (ili s ORCH_MODEL env varijablom) radi kao prije.
// Pravila (system prompt, dopuštene naredbe, verifikacija, skillovi) su ISTA
// za sve modele - mijenja se samo tko piše kod.
//
// allowedModels je popis modela koje server smije koristiti - da netko kroz
// Build tab ne može pokrenuti neki skupi model koji nisi odobrio. Dodaj ovdje
// novi model ako ga želiš omogućiti.
var allowedModels = map[string]bool{
	defaultModel:                  true,
	"anthropic/claude-sonnet-5.5": true,
	"anthropic/claude-opus-5.5":   true,
}

// modelName je model koji se koristi u ovom pokretanju (glavni agent i podagenti).
var modelName = defaultModel

var modelMarkerRe = regexp.MustCompile(`\[ORCH_MODEL:\s*([^\]\s]+)\s*\]`)

// extractModel pronalazi i uklanja oznaku modela iz cilja. Vraća očišćeni
// cilj i odabrani model ("" ako oznake nema).
func extractModel(goal string) (string, string) {
	m := modelMarkerRe.FindStringSubmatch(goal)
	if m == nil {
		return goal, ""
	}
	return strings.TrimSpace(modelMarkerRe.ReplaceAllString(goal, "")), m[1]
}

// Svi podagenti koriste isti model kao glavni agent.
func modelForRole(role string) string {
	return modelName
}

type ToolFunctionDef struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	Parameters  map[string]any `json:"parameters"`
}

type ToolDef struct {
	Type     string          `json:"type"`
	Function ToolFunctionDef `json:"function"`
}

type ToolCall struct {
	ID       string `json:"id"`
	Type     string `json:"type"`
	Function struct {
		Name      string `json:"name"`
		Arguments string `json:"arguments"`
	} `json:"function"`
}

type ChatMessage struct {
	Role       string     `json:"role"`
	Content    *string    `json:"content"`
	ToolCallID string     `json:"tool_call_id,omitempty"`
	ToolCalls  []ToolCall `json:"tool_calls,omitempty"`
}

func strPtr(s string) *string { return &s }

type ChatRequest struct {
	Model               string        `json:"model"`
	Messages            []ChatMessage `json:"messages"`
	Tools               []ToolDef     `json:"tools,omitempty"`
	MaxCompletionTokens int           `json:"max_completion_tokens"`
}

type ChatResponse struct {
	Choices []struct {
		FinishReason string `json:"finish_reason"`
		Message      struct {
			Role      string     `json:"role"`
			Content   string     `json:"content"`
			ToolCalls []ToolCall `json:"tool_calls"`
		} `json:"message"`
	} `json:"choices"`
}

type TaskStatus string

const (
	TaskStatusReady    TaskStatus = "ready"
	TaskStatusBlocked  TaskStatus = "blocked"
	TaskStatusAssigned TaskStatus = "assigned"
	TaskStatusDone     TaskStatus = "done"
	TaskStatusReview   TaskStatus = "review"
)

type Task struct {
	ID           string     `json:"id"`
	ParentID     string     `json:"parent_id,omitempty"`
	Status       TaskStatus `json:"status"`
	Role         string     `json:"role"`
	Goal         string     `json:"goal"`
	Reason       string     `json:"reason,omitempty"`
	Scope        []string   `json:"scope,omitempty"`
	ContextRefs  []string   `json:"context_refs,omitempty"`
	Dependencies []string   `json:"dependencies,omitempty"`
	Acceptance   []string   `json:"acceptance,omitempty"`
	Owner        string     `json:"owner,omitempty"`
	Attempt      int        `json:"attempt"`
	Result       string     `json:"result,omitempty"`
	CreatedAt    time.Time  `json:"created_at"`
	UpdatedAt    time.Time  `json:"updated_at"`
}

const boardFile = ".orchestrator/tasks.jsonl"

func loadTasks() ([]Task, error) {
	p, err := safeWorkspacePath(boardFile)
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(p)
	if os.IsNotExist(err) {
		return []Task{}, nil
	}
	if err != nil {
		return nil, err
	}

	tasks := []Task{}
	for i, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		var task Task
		if err := json.Unmarshal([]byte(line), &task); err != nil {
			return nil, fmt.Errorf("neispravan zapis na liniji %d: %w", i+1, err)
		}
		tasks = append(tasks, task)
	}
	return tasks, nil
}

func saveTasks(tasks []Task) error {
	p, err := safeWorkspacePath(boardFile)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}

	var data strings.Builder
	encoder := json.NewEncoder(&data)
	for _, task := range tasks {
		if err := encoder.Encode(task); err != nil {
			return err
		}
	}

	tmp := p + ".tmp"
	if err := os.WriteFile(tmp, []byte(data.String()), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, p)
}

func findTask(tasks []Task, id string) (int, error) {
	for i := range tasks {
		if tasks[i].ID == id {
			return i, nil
		}
	}
	return -1, fmt.Errorf("zadatak %q nije pronađen", id)
}

func taskSummary(tasks []Task) string {
	if len(tasks) == 0 {
		return "(ploča je prazna)"
	}
	lines := make([]string, 0, len(tasks))
	for _, task := range tasks {
		line := fmt.Sprintf("%s | %s | %s | %s", task.ID, task.Status, task.Role, task.Goal)
		if task.Owner != "" {
			line += " | owner=" + task.Owner
		}
		if task.Result != "" {
			line += " | result=" + task.Result
		}
		lines = append(lines, line)
	}
	return strings.Join(lines, "\n")
}

type createTaskArgs struct {
	ID           string   `json:"id"`
	ParentID     string   `json:"parent_id,omitempty"`
	Role         string   `json:"role"`
	Goal         string   `json:"goal"`
	Reason       string   `json:"reason,omitempty"`
	Scope        []string `json:"scope,omitempty"`
	ContextRefs  []string `json:"context_refs,omitempty"`
	Dependencies []string `json:"dependencies,omitempty"`
	Acceptance   []string `json:"acceptance,omitempty"`
	Owner        string   `json:"owner,omitempty"`
}

type updateTaskArgs struct {
	ID      string `json:"id"`
	Status  string `json:"status,omitempty"`
	Owner   string `json:"owner,omitempty"`
	Result  string `json:"result,omitempty"`
	Attempt int    `json:"attempt,omitempty"`
}

func runBoardTool(name string, rawArgs string) (string, bool) {
	switch name {
	case "create_task", "list_tasks", "update_task":
	default:
		return "", false
	}

	tasks, err := loadTasks()
	if err != nil {
		return "Greška ploče: " + err.Error(), true
	}

	switch name {
	case "list_tasks":
		return taskSummary(tasks), true

	case "create_task":
		var args createTaskArgs
		if err := json.Unmarshal([]byte(rawArgs), &args); err != nil {
			return "Greška parsiranja argumenata alata: " + err.Error(), true
		}
		if strings.TrimSpace(args.ID) == "" || strings.TrimSpace(args.Role) == "" || strings.TrimSpace(args.Goal) == "" || len(args.Scope) == 0 || len(args.Acceptance) == 0 {
			return "Greška: id, role, goal, scope i acceptance su obavezni.", true
		}
		if _, err := findTask(tasks, args.ID); err == nil {
			return "Greška: zadatak " + args.ID + " već postoji.", true
		}
		now := time.Now().UTC()
		tasks = append(tasks, Task{
			ID: args.ID, ParentID: args.ParentID, Status: TaskStatusReady,
			Role: args.Role, Goal: args.Goal, Reason: args.Reason,
			Scope: args.Scope, ContextRefs: args.ContextRefs,
			Dependencies: args.Dependencies, Acceptance: args.Acceptance,
			Owner: args.Owner, Attempt: 0, CreatedAt: now, UpdatedAt: now,
		})
		if err := saveTasks(tasks); err != nil {
			return "Greška zapisivanja ploče: " + err.Error(), true
		}
		return "Zadatak " + args.ID + " dodan na ploču.", true

	case "update_task":
		var args updateTaskArgs
		if err := json.Unmarshal([]byte(rawArgs), &args); err != nil {
			return "Greška parsiranja argumenata alata: " + err.Error(), true
		}
		i, err := findTask(tasks, args.ID)
		if err != nil {
			return "Greška ploče: " + err.Error(), true
		}
		if args.Status != "" {
			status := TaskStatus(args.Status)
			switch status {
			case TaskStatusReady, TaskStatusBlocked, TaskStatusAssigned, TaskStatusDone, TaskStatusReview:
				tasks[i].Status = status
			default:
				return "Greška: nepoznat status " + args.Status, true
			}
		}
		if args.Owner != "" {
			tasks[i].Owner = args.Owner
		}
		if args.Result != "" {
			tasks[i].Result = args.Result
		}
		if args.Attempt > 0 {
			tasks[i].Attempt = args.Attempt
		}
		tasks[i].UpdatedAt = time.Now().UTC()
		if err := saveTasks(tasks); err != nil {
			return "Greška zapisivanja ploče: " + err.Error(), true
		}
		return "Zadatak " + args.ID + " ažuriran.", true
	}
	return "", true
}

// evalPathWithMissing razrješava symlinke idući uz stablo dok ne pronađe postojeći roditelj.
func evalPathWithMissing(targetAbs string) (string, error) {
	cur := targetAbs
	var missing []string
	for {
		resolved, err := filepath.EvalSymlinks(cur)
		if err == nil {
			for i := len(missing) - 1; i >= 0; i-- {
				resolved = filepath.Join(resolved, missing[i])
			}
			return resolved, nil
		}
		if !os.IsNotExist(err) {
			return "", err
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return targetAbs, nil
		}
		missing = append(missing, filepath.Base(cur))
		cur = parent
	}
}

// safeWorkspacePath razrješava symlinke kako bi spriječio escape iz workspacea.
func safeWorkspacePath(relPath string) (string, error) {
	baseAbs, err := filepath.Abs(workspaceDir)
	if err != nil {
		return "", err
	}
	// Razriješi symlinke na bazi (workspace mora postojati)
	if resolved, err := filepath.EvalSymlinks(baseAbs); err == nil {
		baseAbs = resolved
	}

	cleaned := filepath.Clean(relPath)
	if cleaned == "." || cleaned == "" {
		return "", fmt.Errorf("prazna ili korijenska putanja nije dozvoljena")
	}
	if filepath.IsAbs(cleaned) {
		return "", fmt.Errorf("apsolutne putanje nisu dozvoljene: %s", relPath)
	}

	targetAbs := filepath.Join(baseAbs, cleaned)

	resolved, err := evalPathWithMissing(targetAbs)
	if err != nil {
		return "", err
	}
	targetAbs = resolved

	if targetAbs != baseAbs && !strings.HasPrefix(targetAbs, baseAbs+string(os.PathSeparator)) {
		return "", fmt.Errorf("putanja izlazi iz project/: %s", relPath)
	}
	return targetAbs, nil
}

// projectSubdir je jedina radna ploha agenta: sve putanje alata su relativne
// na workspace/project/.
const projectSubdir = "project"

// stripProjectPrefix normalizira putanju iz alata: "./main.go", "main.go" i
// (iz navike) "project/main.go" znače isto - datoteku main.go u project/.
func stripProjectPrefix(rel string) string {
	p := filepath.ToSlash(strings.TrimSpace(rel))
	p = strings.TrimPrefix(p, "./")
	if p == projectSubdir {
		return "."
	}
	return strings.TrimPrefix(p, projectSubdir+"/")
}

// safeProjectPath razrješava putanju iz alata unutar project/. Putanja izvan
// project/ (..) se odbija, a symlinkovi ne smiju izaći iz workspacea.
func safeProjectPath(relPath string) (string, error) {
	p := stripProjectPrefix(relPath)
	if filepath.IsAbs(p) {
		return "", fmt.Errorf("apsolutne putanje nisu dozvoljene: %s (koristi putanju relativnu na project/, npr. main.go)", relPath)
	}
	for _, part := range strings.Split(filepath.ToSlash(filepath.Clean(p)), "/") {
		if part == ".." {
			return "", fmt.Errorf("putanja izlazi iz project/: %s (sve putanje su relativne na project/, npr. main.go ili internal/x/y.go)", relPath)
		}
	}
	return safeWorkspacePath(filepath.Join(projectSubdir, p))
}

const maxListFilesItems = 300

// listProjectTree ispisuje sadržaj project/ (putanje relativne na project/,
// točno onako kako ih treba upisati u alate).
func listProjectTree() (string, error) {
	baseAbs, err := filepath.Abs(filepath.Join(workspaceDir, projectSubdir))
	if err != nil {
		return "", err
	}
	var items []string
	err = filepath.WalkDir(baseAbs, func(p string, d os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if p == baseAbs {
			return nil
		}
		rel, err := filepath.Rel(baseAbs, p)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if d.IsDir() {
			// node_modules, .git, build mape i sl. imaju tisuće datoteka koje
			// modelu ništa ne znače, a pune mu razgovor - samo ih navedi.
			if skipDirName(d.Name()) {
				items = append(items, rel+"/ (sadržaj preskočen)")
				return filepath.SkipDir
			}
			items = append(items, rel+"/")
		} else {
			items = append(items, rel)
		}
		return nil
	})
	if err != nil {
		return "", err
	}
	if len(items) == 0 {
		return "(project/ je prazan)", nil
	}
	if len(items) > maxListFilesItems {
		extra := len(items) - maxListFilesItems
		items = append(items[:maxListFilesItems], fmt.Sprintf("... i još %d stavki (popis skraćen)", extra))
	}
	return strings.Join(items, "\n"), nil
}

type executeCommandArgs struct {
	Program    string   `json:"program"`
	Args       []string `json:"args"`
	WorkingDir string   `json:"working_dir"`
}

// projectBaseAbs vraća apsolutnu putanju mape project/ (symlinkovi razriješeni).
func projectBaseAbs() (string, error) {
	baseAbs, err := filepath.Abs(filepath.Join(workspaceDir, projectSubdir))
	if err != nil {
		return "", err
	}
	if resolved, err := filepath.EvalSymlinks(baseAbs); err == nil {
		baseAbs = resolved
	}
	return baseAbs, nil
}

// resolveWorkingDir validira working_dir za execute_command. Sve se događa
// unutar project/: prazno ili "." znači korijen project/, a svaka druga
// vrijednost mora biti postojeća mapa unutar njega.
func resolveWorkingDir(relPath string) (string, error) {
	baseAbs, err := projectBaseAbs()
	if err != nil {
		return "", err
	}

	cleaned := filepath.Clean(stripProjectPrefix(relPath))
	if cleaned == "" || cleaned == "." {
		return baseAbs, nil
	}
	if filepath.IsAbs(cleaned) {
		return "", fmt.Errorf("apsolutne putanje nisu dozvoljene: %s", relPath)
	}
	for _, part := range strings.Split(filepath.ToSlash(cleaned), "/") {
		if part == ".." {
			return "", fmt.Errorf("putanja izlazi iz project/: %s", relPath)
		}
	}

	targetAbs := filepath.Join(baseAbs, cleaned)
	resolved, err := evalPathWithMissing(targetAbs)
	if err != nil {
		return "", fmt.Errorf("greška putanje: %v", err)
	}
	targetAbs = resolved

	if targetAbs != baseAbs && !strings.HasPrefix(targetAbs, baseAbs+string(os.PathSeparator)) {
		return "", fmt.Errorf("putanja izlazi iz project/: %s", relPath)
	}
	info, err := os.Stat(targetAbs)
	if err != nil {
		return "", fmt.Errorf("mapa ne postoji: %s", relPath)
	}
	if !info.IsDir() {
		return "", fmt.Errorf("putanja nije mapa: %s", relPath)
	}
	return targetAbs, nil
}

// ─── Neovisna finalna verifikacija ──────────────────────────────────────────
// Skillovi i system prompt SAMO govore modelu da treba pokrenuti build/test
// prije "gotovo" — to je molba koju model može ignorirati ili zaboraviti kad
// mu ponestane koraka. Ovo je obrnuto: orchestrator SAM, neovisno o modelu,
// stvarno pokreće build/test na cijelom project/ stablu i ne dopušta da se
// rezultat vrati kao "gotov" dok provjere stvarno ne prođu. Ovo rješava i
// slučaj kad worker padne pa glavni agent preuzme — provjera uvijek gleda
// CIJELO project/ stablo na kraju, bez obzira tko je što pisao.

// skipDirName vraća true za mape koje nikad ne sadrže izvorni kod projekta
// nego samo instalirane ovisnosti ili build artefakte - ulazak u njih je
// skup (tisuće datoteka) i besmislen (ne tražimo go.mod/package.json tamo,
// sami ti alati ih tamo mogu imati kao dio svojih paketa pa bi lažno
// prijavili dodatni "projekt" koji ne postoji).
func skipDirName(name string) bool {
	switch name {
	case "node_modules", ".git", ".next", "dist", "build", "out", "vendor", ".orchestrator", ".skills":
		return true
	}
	return false
}

// findProjectRoots rekurzivno (do findRootsMaxDepth razina duboko) pronalazi
// SVE mape unutar projectDir koje sadrže go.mod i/ili package.json - ne samo
// projectDir sam. Bez ovoga, projekt koji ima backend/ i frontend/ podmape
// (vrlo čest raspored za fullstack zadatak) prolazi kroz runVerification bez
// ijedne stvarne provjere, jer go.mod/package.json fizički ne postoje u
// korijenu project/ nego tek u podmapama.
const findRootsMaxDepth = 3

func findProjectRoots(projectDir string) (goRoots, nodeRoots []string) {
	rootDepth := strings.Count(filepath.Clean(projectDir), string(os.PathSeparator))
	_ = filepath.WalkDir(projectDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil // nepristupačna podmapa/datoteka - preskoči, ne prekidaj cijelu pretragu
		}
		if !d.IsDir() {
			return nil
		}
		if path != projectDir {
			depth := strings.Count(filepath.Clean(path), string(os.PathSeparator)) - rootDepth
			if skipDirName(d.Name()) {
				return filepath.SkipDir
			}
			if depth > findRootsMaxDepth {
				return filepath.SkipDir
			}
		}
		if _, err := os.Stat(filepath.Join(path, "go.mod")); err == nil {
			goRoots = append(goRoots, path)
		}
		if _, err := os.Stat(filepath.Join(path, "package.json")); err == nil {
			nodeRoots = append(nodeRoots, path)
		}
		return nil
	})
	return
}

func nodeScriptExists(projectDir, script string) bool {
	data, err := os.ReadFile(filepath.Join(projectDir, "package.json"))
	if err != nil {
		return false
	}
	var pkg struct {
		Scripts map[string]string `json:"scripts"`
	}
	if err := json.Unmarshal(data, &pkg); err != nil {
		return false
	}
	_, ok := pkg.Scripts[script]
	return ok
}

type verifyStepResult struct {
	Passed bool
	Soft   bool // ako true, neuspjeh se samo bilježi kao upozorenje i ne blokira isporuku (npr. gofmt -l)
	Output string
}

func runVerificationStep(dir, label, program string, soft bool, args ...string) verifyStepResult {
	ctx, cancel := context.WithTimeout(context.Background(), verificationStepTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, program, args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()

	status := "OK"
	passed := true
	if ctx.Err() == context.DeadlineExceeded {
		status = "TIMEOUT"
		passed = false
	} else if err != nil {
		status = "FAIL"
		passed = false
	}
	return verifyStepResult{
		Passed: passed,
		Soft:   soft,
		Output: fmt.Sprintf("--- %s (%s) ---\n%s", label, status, strings.TrimSpace(string(out))),
	}
}

// nodeInstallCommand bira npm ci ili npm install ovisno o tome postoji li
// već package-lock.json. npm ci je stroži - instalira TOČNO ono što piše u
// lock fileu i puca ako package.json/lock nisu usklađeni (umjesto da install
// tiho prepiše lock i sakrije nekonzistentnost). Ali ci zahtijeva da lock
// file već postoji, pa ga koristimo samo ako ga ima - inače (prvi put, nov
// projekt) install mora prvi stvoriti lock file.
func nodeInstallCommand(projectDir string) []string {
	if _, err := os.Stat(filepath.Join(projectDir, "package-lock.json")); err == nil {
		return []string{"ci"}
	}
	return []string{"install"}
}

// runVerification pokreće stvarne build/test provjere na cijelom projectDir
// stablu (ne na onome što je worker/glavni agent TVRDIO da je napravio, nego
// na stvarnom stanju diska). Vraća (prošlo li sve obavezne provjere, čitljiv
// izvještaj za model i za log).
func runVerification(projectDir string) (bool, string) {
	goRoots, nodeRoots := findProjectRoots(projectDir)
	if len(goRoots) == 0 && len(nodeRoots) == 0 {
		// Prije je ovo vraćalo "PROŠLA" iako ništa nije provjereno (npr. model
		// zaboravi go.mod ili napiše projekt u jeziku koji ovdje ne znamo
		// provjeriti). Sad je to neuspjeh s jasnim objašnjenjem.
		return false, "(Nema go.mod ni package.json nigdje u project/ stablu — orchestrator zna provjeriti samo Go i Node projekte, pa NIŠTA nije provjereno. Dodaj go.mod (Go) ili package.json (Node).)"
	}

	// label prefiksiramo relativnom putanjom kad ima više od jednog modula
	// (npr. "backend") da izvještaj jasno pokaže KOJI dio projekta je
	// provjeren - inače je "go build ./..." dvosmislen kad ih ima nekoliko.
	relLabel := func(root string) string {
		rel, err := filepath.Rel(projectDir, root)
		if err != nil || rel == "." {
			return ""
		}
		return "[" + rel + "] "
	}

	var results []verifyStepResult
	for _, root := range goRoots {
		p := relLabel(root)
		// -o os.DevNull: provjera builda ne ostavlja binarku u project/
		// (go build ./... s jednim main paketom inače zapiše izvršnu datoteku).
		results = append(results, runVerificationStep(root, p+"go build ./...", "go", false, "build", "-o", os.DevNull, "./..."))
		results = append(results, runVerificationStep(root, p+"go vet ./...", "go", false, "vet", "./..."))
		results = append(results, autoGofmtStep(root, p))
		// go test: testovi NISU obavezni, ali ako postoje, moraju proći
		// (bez test datoteka go test samo javi "no test files" i prođe).
		results = append(results, runVerificationStep(root, p+"go test ./...", "go", false, "test", "./..."))
		// pokretanje programa s --help + nekorištene funkcije
		results = append(results, extraGoChecks(root, p)...)
	}
	for _, root := range nodeRoots {
		p := relLabel(root)
		installArgs := nodeInstallCommand(root)
		results = append(
			results,
			runVerificationStep(
				root,
				p+"npm "+strings.Join(installArgs, " "),
				"npm",
				false,
				installArgs...,
			),
		)
		results = append(
			results,
			runVerificationStep(root, p+"npm run build", "npm", false, "run", "build"),
		)
		if nodeScriptExists(root, "lint") {
			results = append(
				results,
				runVerificationStep(root, p+"npm run lint", "npm", true, "run", "lint"),
			)
		}
		if nodeScriptExists(root, "test") {
			results = append(
				results,
				runVerificationStep(root, p+"npm test", "npm", true, "test"),
			)
		}
	}

	// putanje iz README/.md — za sve jezike
	results = append(results, checkDocPathsStep(projectDir, append(append([]string{}, goRoots...), nodeRoots...)))

	passed := true
	var report strings.Builder
	for _, r := range results {
		report.WriteString(r.Output)
		report.WriteString("\n\n")
		if !r.Passed && !r.Soft {
			passed = false
		}
	}
	return passed, strings.TrimSpace(report.String())
}

// isSelfBuiltBinaryProgram vraća true ako program IZGLEDA kao relativna
// putanja do izvršne datoteke unutar workspacea (npr. "./file-organizer",
// "cmd/file-organizer") - nikad apsolutna putanja, nikad s ".." komponentom.
// Traži barem jednu kosu crtu da se ne pobrka s golim imenom alata (koje bi
// os/exec tražio po PATH-u) - svaki self-built binary ovdje mora biti
// referenciran putanjom. Ovo je samo brza provjera oblika stringa; stvarna
// provjera da putanja stvarno postoji, ostaje unutar workspacea i da je
// izvršna datoteka radi se tek u runCommandTool, neposredno prije izvršavanja.
func isSelfBuiltBinaryProgram(program string) bool {
	if program == "" || filepath.IsAbs(program) {
		return false
	}
	if !strings.Contains(program, "/") {
		return false
	}
	cleaned := filepath.ToSlash(filepath.Clean(program))
	for _, part := range strings.Split(cleaned, "/") {
		if part == ".." {
			return false
		}
	}
	return true
}

func isBlockedGoFlag(arg string) bool {
	if !strings.HasPrefix(arg, "-") {
		return false
	}
	trimmed := strings.TrimLeft(arg, "-")
	name, _, _ := strings.Cut(trimmed, "=")
	switch name {
	case "exec", "toolexec", "overlay", "C":
		return true
	}
	return false
}

func isBlockedNpmFlag(arg string) bool {
	if !strings.HasPrefix(arg, "-") {
		return false
	}
	trimmed := strings.TrimLeft(arg, "-")
	name, _, _ := strings.Cut(trimmed, "=")
	return name == "script-shell"
}

func truncateCommandOutput(content string, headLines, tailLines int) string {
	lines := strings.Split(content, "\n")
	total := len(lines)
	if total <= headLines+tailLines {
		return content
	}
	head := strings.Join(lines[:headLines], "\n")
	tail := strings.Join(lines[total-tailLines:], "\n")
	return fmt.Sprintf("%s\n\n...(preskočeno %d srednjih linija od ukupno %d)...\n\n%s", head, total-headLines-tailLines, total, tail)
}

func isCommandAllowed(args executeCommandArgs) bool {
	return commandRejection(args) == ""
}

const allowedCommandsHint = "Dopušteno: go (build, test, vet, fmt, list, mod tidy|download|verify), gofmt (-l, -d, .), npm (install, ci, run, test, list...), npx (next, tsc, jest, playwright, eslint, prettier), mkdir -p, ls, cat, grep, wc, find, echo. Vlastiti program smije se pokrenuti samo s jednim argumentom: --help, -h, --version ili -v."

const behaviourTestHint = " Ponašanje programa provjeri testom: napiši go test koji poziva funkcije programa, a datoteke i mape za test stvori u t.TempDir()."

// commandRejection vraća "" ako je naredba dopuštena, inače TOČAN razlog
// odbijanja (to ide izravno modelu, da ne mora nagađati što je krivo).
func commandRejection(args executeCommandArgs) string {
	switch args.Program {
	case "go":
		if len(args.Args) == 0 {
			return "'go' bez podnaredbe nije dopušteno. Dopuštene podnaredbe: build, test, vet, fmt, list, mod tidy|download|verify."
		}
		switch args.Args[0] {
		case "test", "build", "vet", "fmt":
		case "list":
			// Čisto čitanje (ne mijenja ništa na disku ni u modulu) - modelu
			// treba da provjeri koje verzije paketa STVARNO postoje prije
			// nego ih upiše u go.mod.
		case "mod":
			// go mod tidy/download popravljaju go.sum za vanjske pakete.
			if len(args.Args) < 2 {
				return "'go mod' traži podnaredbu: tidy, download ili verify."
			}
			switch args.Args[1] {
			case "tidy", "download", "verify":
			default:
				return fmt.Sprintf("'go mod %s' nije dopušteno. Dopušteno: go mod tidy, download, verify.", args.Args[1])
			}
		case "run":
			return "'go run' nije dopušteno (program se ne pokreće ručno)." + behaviourTestHint
		default:
			return fmt.Sprintf("'go %s' nije dopušteno. Dopušteno: go build, test, vet, fmt, list, mod tidy|download|verify.", args.Args[0])
		}
		for _, arg := range args.Args[1:] {
			if isBlockedGoFlag(arg) {
				return fmt.Sprintf("go zastavica %q je zabranjena.", arg)
			}
		}
	case "gofmt":
		for _, arg := range args.Args {
			if arg != "-l" && arg != "-d" && arg != "." {
				return fmt.Sprintf("gofmt argument %q nije dopušten (samo -l, -d i .). Formatiranje ionako radi orchestrator na kraju.", arg)
			}
		}
	case "npm":
		if len(args.Args) == 0 {
			return "'npm' bez podnaredbe nije dopušteno. Dopušteno: install, ci, run, run-script, test, list, ls, outdated, audit, view, --version."
		}
		switch args.Args[0] {
		case "install", "ci", "run", "run-script", "test", "list", "ls", "outdated", "audit", "view", "--version":
		default:
			return fmt.Sprintf("'npm %s' nije dopušteno. Dopušteno: install, ci, run, run-script, test, list, ls, outdated, audit, view, --version.", args.Args[0])
		}
		for _, arg := range args.Args[1:] {
			if isBlockedNpmFlag(arg) {
				return fmt.Sprintf("npm zastavica %q je zabranjena.", arg)
			}
		}
	case "npx":
		if len(args.Args) == 0 {
			return "'npx' bez podnaredbe nije dopušteno. Dopušteno: next, tsc, jest, playwright, eslint, prettier, --version."
		}
		switch args.Args[0] {
		case "next", "tsc", "jest", "playwright", "eslint", "prettier", "--version":
		default:
			return fmt.Sprintf("'npx %s' nije dopušteno. Dopušteno: next, tsc, jest, playwright, eslint, prettier, --version.", args.Args[0])
		}
	case "mkdir":
		if len(args.Args) == 0 {
			return "mkdir traži barem jednu mapu (mkdir -p mapa)."
		}
		for _, arg := range args.Args {
			if strings.HasPrefix(arg, "-") && arg != "-p" {
				return fmt.Sprintf("mkdir zastavica %q nije dopuštena (samo -p). Napomena: write_file sam stvara potrebne mape.", arg)
			}
		}
	case "ls", "cat", "grep", "wc", "find", "echo":
	default:
		// Jedini dopušteni "vlastiti program" je relativna putanja s "/" (npr.
		// ./app), i to samo s jednim smoke-test argumentom.
		if !isSelfBuiltBinaryProgram(args.Program) {
			return fmt.Sprintf("program %q nije dopušten. %s", args.Program, allowedCommandsHint)
		}
		if len(args.Args) != 1 {
			return fmt.Sprintf("Vlastiti program (%s) smije se pokrenuti SAMO s jednim argumentom: --help, -h, --version ili -v; broj dobivenih argumenata: %d.%s", args.Program, len(args.Args), behaviourTestHint)
		}
		switch args.Args[0] {
		case "--help", "-h", "--version", "-v":
		default:
			return fmt.Sprintf("Vlastiti program (%s) smije se pokrenuti SAMO s --help, -h, --version ili -v, ne s %q.%s", args.Program, args.Args[0], behaviourTestHint)
		}
	}

	for _, arg := range args.Args {
		if strings.ContainsAny(arg, ";&|`$><\n\r") {
			return fmt.Sprintf("argument %q sadrži znak koji nije dopušten (; & | ` $ > <) - execute_command nije shell, svaka naredba ide zasebnim pozivom.", arg)
		}
		if filepath.IsAbs(arg) {
			return fmt.Sprintf("apsolutna putanja %q nije dopuštena; koristi putanje relativne na project/.", arg)
		}
		for _, part := range strings.Split(filepath.ToSlash(arg), "/") {
			if part == ".." {
				return fmt.Sprintf("putanja %q izlazi iz project/ (..) - nije dopušteno.", arg)
			}
		}
		if args.Program == "find" {
			switch arg {
			case "-delete", "-exec", "-execdir", "-ok", "-okdir", "-fprint", "-fprintf", "-fprint0", "-fls", "-L", "-H", "-follow":
				return fmt.Sprintf("find zastavica %q nije dopuštena.", arg)
			}
		}
	}
	return ""
}

func runCommandTool(rawArgs string) string {
	var args executeCommandArgs
	if err := json.Unmarshal([]byte(rawArgs), &args); err != nil {
		return "Greška parsiranja argumenata alata: " + err.Error()
	}
	if reason := commandRejection(args); reason != "" {
		return fmt.Sprintf("Greška: naredba odbijena (%s %s). Razlog: %s", args.Program, strings.Join(args.Args, " "), reason)
	}
	workAbs, err := resolveWorkingDir(args.WorkingDir)
	if err != nil {
		return "Greška working_dir: " + err.Error()
	}

	program := args.Program
	if isSelfBuiltBinaryProgram(program) {
		// Program je relativna putanja prema vlastitom izgrađenom binary-ju.
		// Sami je razriješimo na apsolutnu putanju unutar workAbs umjesto da
		// se oslonimo na to kako os/exec kombinira relativan Path s Dir (ta
		// kombinacija zna biti dvosmislena ovisno o verziji/platformi).
		// Dodatno provjeravamo da razriješena putanja stvarno ostaje unutar
		// workspacea (ne izlazi kroz symlink) i da je regularna izvršna
		// datoteka, ne mapa i ne nešto izvan sandboxa.
		baseAbs, err := projectBaseAbs()
		if err != nil {
			return "Greška project/: " + err.Error()
		}
		abs := filepath.Join(workAbs, filepath.Clean(stripProjectPrefix(program)))
		if resolved, err := filepath.EvalSymlinks(abs); err == nil {
			abs = resolved
		}
		if abs != baseAbs && !strings.HasPrefix(abs, baseAbs+string(os.PathSeparator)) {
			return "Greška: putanja programa izlazi iz project/."
		}
		info, err := os.Stat(abs)
		if err != nil {
			return "Greška: program " + args.Program + " ne postoji u project/ (prvo ga izgradi: go build ./... ne stvara binarku; vlastiti program ionako smiješ pokrenuti samo s --help)."
		}
		if info.IsDir() || info.Mode()&0o111 == 0 {
			return "Greška: program nije izvršna datoteka."
		}
		program = abs
	}

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, program, args.Args...)
	cmd.Dir = workAbs
	out, err := cmd.CombinedOutput()
	if ctx.Err() == context.DeadlineExceeded {
		return "Greška: naredba prekinuta (timeout 60s)."
	}
	if err != nil {
		return "Greška izvršavanja (" + err.Error() + "): " + string(out)
	}
	return truncateCommandOutput(string(out), 80, 120)
}

// ─── search_web alat ─────────────────────────────────────────────────────────
// Pretražuje web preko Tavily API-ja (isto kao web pretraga u chatu). Ako u
// okruženju postoji TAVILY_API_KEY, koristi se taj ključ; inače radi
// "keyless" način (besplatno, ali s nižim limitom). Koristi se kad agent nije
// siguran u točan naziv paketa, API poziv ili sintaksu neke biblioteke —
// provjeri PRIJE pisanja koda, umjesto da nagađa/izmišlja.

// tavilyEndpoint je varijabla (a ne konstanta) samo zato da ga test može
// preusmjeriti na lokalni httptest server.
var tavilyEndpoint = "https://api.tavily.com/search"

const (
	searchMaxResults    = 5
	searchSnippetMaxLen = 500
)

type searchWebArgs struct {
	Query string `json:"query"`
}

type tavilyRequest struct {
	Query         string `json:"query"`
	MaxResults    int    `json:"max_results"`
	SearchDepth   string `json:"search_depth"`
	Topic         string `json:"topic"`
	IncludeAnswer string `json:"include_answer"`
}

type tavilyResponse struct {
	Answer  string `json:"answer"`
	Results []struct {
		Title   string `json:"title"`
		URL     string `json:"url"`
		Content string `json:"content"`
	} `json:"results"`
}

// formatTavilyResults pretvara Tavily odgovor u kratak tekst za model:
// sažetak (ako postoji) pa numerirani popis naslov / URL / isječak.
func formatTavilyResults(data tavilyResponse) string {
	var out []string
	if answer := strings.TrimSpace(data.Answer); answer != "" {
		out = append(out, "Sažetak: "+answer)
	}
	for i, r := range data.Results {
		if i >= searchMaxResults {
			break
		}
		line := fmt.Sprintf("%d. %s\n   %s", i+1, strings.TrimSpace(r.Title), r.URL)
		if snippet := strings.TrimSpace(r.Content); snippet != "" {
			line += "\n   " + truncateUTF8(snippet, searchSnippetMaxLen)
		}
		out = append(out, line)
	}
	if len(data.Results) == 0 {
		out = append(out, "(nema rezultata pretrage)")
	}
	return strings.Join(out, "\n\n")
}

// ─── Limit pretraga ─────────────────────────────────────────────────────────
// Model (osobito Nemotron) zna napraviti 8+ gotovo istih pretraga zaredom i
// tako potrošiti korake. Pravilo: najviše searchMaxPerTopic pretraga za istu
// stvar (slični upiti = puno zajedničkih ključnih riječi) i najviše
// searchMaxTotal ukupno po zadatku. Iznad toga alat odbija pretragu i kaže
// modelu da nastavi sa svojim znanjem.
const (
	searchMaxPerTopic = 2
	searchMaxTotal    = 12
)

var searchStopwords = map[string]bool{
	"the": true, "and": true, "for": true, "how": true, "with": true, "what": true, "from": true, "into": true,
	"use": true, "using": true, "example": true, "examples": true, "best": true, "way": true, "does": true, "can": true,
	"kako": true, "što": true, "sto": true, "koji": true, "koja": true, "koje": true, "primjer": true, "za": true,
	"golang": true, "library": true, "docs": true, "documentation": true, "tutorial": true, "package": true, "in": true, "to": true, "of": true, "a": true, "an": true, "is": true, "on": true,
}

// searchKeywords: mala slova, riječi od barem 3 znaka (ili s brojkom), bez čestih riječi.
func searchKeywords(q string) map[string]bool {
	words := strings.FieldsFunc(strings.ToLower(q), func(r rune) bool {
		return !(unicode.IsLetter(r) || unicode.IsDigit(r) || r == '.' || r == '_' || r == '-' || r == '/')
	})
	kw := map[string]bool{}
	for _, w := range words {
		w = strings.Trim(w, ".-_/")
		if w == "" || searchStopwords[w] {
			continue
		}
		if utf8.RuneCountInString(w) < 3 && !strings.ContainsAny(w, "0123456789") {
			continue
		}
		kw[w] = true
	}
	return kw
}

// similarQueries: isti upit, ili barem 2 zajedničke ključne riječi koje čine
// barem 2/3 kraćeg upita.
func similarQueries(a, b map[string]bool) bool {
	if len(a) == 0 || len(b) == 0 {
		return false
	}
	common := 0
	for w := range a {
		if b[w] {
			common++
		}
	}
	small := len(a)
	if len(b) < small {
		small = len(b)
	}
	if common == small && small > 0 {
		return true
	}
	return common >= 2 && common*3 >= small*2
}

type searchHistory struct {
	mu      sync.Mutex
	queries []map[string]bool
	topic   []int       // indeks teme za svaki prethodni upit
	counts  map[int]int // broj pretraga po temi
}

var searchLimiter = &searchHistory{counts: map[int]int{}}

func resetSearchLimiter() { searchLimiter = &searchHistory{counts: map[int]int{}} }

// allow vraća "" ako je pretraga dopuštena (i zabilježi je), inače poruku odbijanja.
func (h *searchHistory) allow(query string) string {
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.queries) >= searchMaxTotal {
		return fmt.Sprintf("PRETRAGA ODBIJENA: već si napravio %d pretraga u ovom zadatku (maksimum). Dosta pretraga — nastavi sa svojim znanjem i piši kod.", searchMaxTotal)
	}
	kw := searchKeywords(query)
	topic := -1
	for i, prev := range h.queries {
		if similarQueries(kw, prev) {
			topic = h.topic[i]
			break
		}
	}
	if topic >= 0 && h.counts[topic] >= searchMaxPerTopic {
		return fmt.Sprintf("PRETRAGA ODBIJENA: već si %d puta pretraživao istu stvar. Dosta pretraga za ovo — nastavi sa svojim znanjem. Ako nisi siguran u API, napiši najjednostavniju ispravnu verziju koju znaš i provjeri je s go build / go vet / testom.", searchMaxPerTopic)
	}
	if topic < 0 {
		topic = len(h.queries)
	}
	h.queries = append(h.queries, kw)
	h.topic = append(h.topic, topic)
	h.counts[topic]++
	return ""
}

func searchWebTool(rawArgs string) string {
	var args searchWebArgs
	if err := json.Unmarshal([]byte(rawArgs), &args); err != nil {
		return "Greška parsiranja argumenata alata: " + err.Error()
	}
	query := strings.TrimSpace(args.Query)
	if query == "" {
		return "Greška: query ne može biti prazan."
	}
	if refusal := searchLimiter.allow(query); refusal != "" {
		return refusal
	}

	payload, err := json.Marshal(tavilyRequest{
		Query:         query,
		MaxResults:    searchMaxResults,
		SearchDepth:   "basic",
		Topic:         "general",
		IncludeAnswer: "basic",
	})
	if err != nil {
		return "Greška izrade zahtjeva: " + err.Error()
	}

	req, err := http.NewRequest("POST", tavilyEndpoint, bytes.NewReader(payload))
	if err != nil {
		return "Greška izrade zahtjeva: " + err.Error()
	}
	req.Header.Set("Content-Type", "application/json")
	if key := strings.TrimSpace(os.Getenv("TAVILY_API_KEY")); key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	} else {
		req.Header.Set("X-Tavily-Access-Mode", "keyless")
	}

	client := &http.Client{Timeout: 20 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return "Greška pretrage: " + err.Error()
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if err != nil {
		return "Greška čitanja odgovora pretrage: " + err.Error()
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Sprintf("Greška pretrage: Tavily HTTP %d: %s", resp.StatusCode, truncateUTF8(strings.TrimSpace(string(body)), 300))
	}

	var data tavilyResponse
	if err := json.Unmarshal(body, &data); err != nil {
		return "Greška čitanja odgovora pretrage (neispravan JSON): " + err.Error()
	}
	return formatTavilyResults(data)
}

// fileOpError vraća grešku operacije nad datotekom BEZ apsolutne putanje
// servera i s jasnim uputama kad datoteka ne postoji.
func fileOpError(op, path string, err error) string {
	if os.IsNotExist(err) {
		return fmt.Sprintf("Greška %s: datoteka %q ne postoji u project/. Putanje su relativne na project/ (npr. main.go, internal/x/y.go) - provjeri točan naziv u PREGLEDU PROJEKTA.", op, path)
	}
	if errors.Is(err, syscall.EISDIR) {
		return fmt.Sprintf("Greška %s: %q je mapa, a ne datoteka.", op, path)
	}
	return fmt.Sprintf("Greška %s %s: %v", op, path, err)
}

// describeNoMatch objašnjava zašto replace_in_file nije našao old_text i
// pokazuje STVARNI sadržaj datoteke oko najbliže sličnog retka, da model
// može napisati točan old_text (ili ga uopće ne treba pogađati).
func describeNoMatch(path, content, oldText string) string {
	lines := strings.Split(content, "\n")
	var b strings.Builder
	fmt.Fprintf(&b, "Greška: old_text nije pronađen u %s (datoteka ima %d redaka). old_text mora biti TOČAN odlomak datoteke, znak po znak (uvlake u Go-u su TABOVI, ne razmaci).", path, len(lines))

	// traži redak koji liči na neki redak iz old_text (usporedba bez razmaka)
	norm := func(x string) string { return strings.Join(strings.Fields(x), " ") }
	match := -1
	for _, ol := range strings.Split(oldText, "\n") {
		key := norm(ol)
		if len(key) < 4 {
			continue
		}
		for i, l := range lines {
			if norm(l) == key {
				match = i
				break
			}
		}
		if match >= 0 {
			break
		}
	}
	from, to := 0, len(lines)
	if match >= 0 {
		from, to = match-3, match+9
		fmt.Fprintf(&b, "\nNajsličniji redak je na %d. retku; stvarni sadržaj oko njega:", match+1)
	} else {
		to = 40
		fmt.Fprintf(&b, "\nNijedan redak iz old_text ne postoji u datoteci. Početak stvarnog sadržaja:")
	}
	if from < 0 {
		from = 0
	}
	if to > len(lines) {
		to = len(lines)
	}
	var snippet strings.Builder
	for i := from; i < to; i++ {
		fmt.Fprintf(&snippet, "\n%4d| %s", i+1, strings.ReplaceAll(lines[i], "\t", "\\t"))
	}
	b.WriteString(truncateUTF8(snippet.String(), 1800))
	b.WriteString("\n(\\t označava TAB.) Alternativa: read_file pa prepiši datoteku cijelu s write_file.")
	return b.String()
}

func paginateContent(content string, args map[string]string, defaultLimit int) string {
	nl := "\n"
	lines := strings.Split(content, nl)
	total := len(lines)

	offset := 0
	if v, ok := args["offset"]; ok && v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			offset = n
		}
	}
	limit := defaultLimit
	if v, ok := args["limit"]; ok && v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			limit = n
		}
	}

	if offset >= total {
		return fmt.Sprintf("(nema sadrzaja - offset %d je iza kraja, ukupno %d linija)", offset, total)
	}

	end := offset + limit
	if end > total {
		end = total
	}

	selected := strings.Join(lines[offset:end], nl)

	if end < total {
		note := fmt.Sprintf("(Prikazano linije %d-%d od ukupno %d. Za nastavak pozovi ponovno s offset=%d.)", offset, end, total, end)
		return selected + nl + nl + note
	}
	return selected
}

// parseStringArgs parsira argumente alata u map[string]string, ali prihvaća
// i brojeve i true/false (model često pošalje "offset": 500 kao broj, a ne
// kao tekst "500" - prije je to rušilo cijeli poziv alata).
func parseStringArgs(rawArgs string) (map[string]string, error) {
	args := map[string]string{}
	if strings.TrimSpace(rawArgs) == "" {
		return args, nil
	}
	var raw map[string]any
	if err := json.Unmarshal([]byte(rawArgs), &raw); err != nil {
		return nil, err
	}
	for k, v := range raw {
		switch val := v.(type) {
		case nil:
			args[k] = ""
		case string:
			args[k] = val
		case float64:
			args[k] = strconv.FormatFloat(val, 'f', -1, 64)
		case bool:
			args[k] = strconv.FormatBool(val)
		default:
			return nil, fmt.Errorf("argument %q mora biti tekst ili broj", k)
		}
	}
	return args, nil
}

func runTool(name string, rawArgs string) string {
	if res, handled := runBoardTool(name, rawArgs); handled {
		return res
	}
	if name == "execute_command" {
		return runCommandTool(rawArgs)
	}
	if name == "search_web" {
		return searchWebTool(rawArgs)
	}
	args, err := parseStringArgs(rawArgs)
	if err != nil {
		return "Greška parsiranja argumenata alata: " + err.Error()
	}

	switch name {
	case "save_plan":
		return savePlanTool(args)

	case "list_files":
		out, err := listProjectTree()
		if err != nil {
			return "Greška pri listanju: " + err.Error()
		}
		return out

	case "read_file":
		p, err := safeProjectPath(args["path"])
		if err != nil {
			return "Greška putanje: " + err.Error()
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return fileOpError("čitanja", args["path"], err)
		}
		return paginateContent(string(data), args, 500)

	case "write_file":
		p, err := safeProjectPath(args["path"])
		if err != nil {
			return "Greška putanje: " + err.Error()
		}
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			return "Greška kreiranja mape: " + err.Error()
		}
		if err := os.WriteFile(p, []byte(args["content"]), 0o644); err != nil {
			return "Greška pisanja: " + err.Error()
		}
		return "Zapisano u " + args["path"]

	case "append_file":
		p, err := safeProjectPath(args["path"])
		if err != nil {
			return "Greška putanje: " + err.Error()
		}
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			return "Greška kreiranja mape: " + err.Error()
		}
		f, err := os.OpenFile(p, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
		if err != nil {
			return "Greška otvaranja: " + err.Error()
		}
		defer f.Close()
		if _, err := f.WriteString(args["content"]); err != nil {
			return "Greška dopisivanja: " + err.Error()
		}
		return "Dopisano u " + args["path"]

	case "replace_in_file":
		p, err := safeProjectPath(args["path"])
		if err != nil {
			return "Greška putanje: " + err.Error()
		}
		oldText := args["old_text"]
		if oldText == "" {
			return "Greška: old_text ne može biti prazan."
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return fileOpError("čitanja", args["path"], err)
		}
		content := string(data)
		count := strings.Count(content, oldText)
		if count == 0 {
			return describeNoMatch(args["path"], content, oldText)
		}
		if count > 1 {
			return fmt.Sprintf("Greška: old_text se pojavljuje %d puta u %s; daj precizniji blok.", count, args["path"])
		}
		updated := strings.Replace(content, oldText, args["new_text"], 1)
		if err := os.WriteFile(p, []byte(updated), 0o644); err != nil {
			return "Greška pisanja: " + err.Error()
		}
		return "Ažurirano u " + args["path"]

	case "delete_file":
		p, err := safeProjectPath(args["path"])
		if err != nil {
			return "Greška putanje: " + err.Error()
		}
		if err := os.Remove(p); err != nil {
			return fileOpError("brisanja", args["path"], err)
		}
		return "Obrisano " + args["path"]

	case "abort_task":
		return "Greška: abort_task je dostupan samo glavnom agentu."

	default:
		return "Nepoznat alat: " + name
	}
}

func toolsSchema() []ToolDef {
	return []ToolDef{
		{
			Type: "function",
			Function: ToolFunctionDef{
				Name:        "create_task",
				Description: "Dodaje strukturiran zadatak na internu orkestratorsku ploču.",
				Parameters: map[string]any{
					"type": "object",
					"properties": map[string]any{
						"id":           map[string]any{"type": "string", "description": "Jedinstven ID zadatka"},
						"parent_id":    map[string]any{"type": "string", "description": "ID nadređenog zadatka"},
						"role":         map[string]any{"type": "string", "description": "Uloga koja obavlja zadatak: architect, coder, reviewer ili tester"},
						"goal":         map[string]any{"type": "string", "description": "Jedan konkretan i mjerljiv ishod"},
						"reason":       map[string]any{"type": "string", "description": "Zašto je zadatak potreban"},
						"scope":        map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "minItems": 1},
						"context_refs": map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
						"dependencies": map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
						"acceptance":   map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "minItems": 1},
						"owner":        map[string]any{"type": "string", "description": "Model ili agent koji je dodijeljen zadatku"},
					},
					"required": []string{"id", "role", "goal", "scope", "acceptance"},
				},
			},
		},
		{
			Type: "function",
			Function: ToolFunctionDef{
				Name:        "delegate_task",
				Description: "Izvršava postojeći spreman zadatak kao podagent. Model se bira prema ulozi zadatka. Ovisnosti moraju biti dovršene.",
				Parameters: map[string]any{
					"type": "object",
					"properties": map[string]any{
						"id": map[string]any{"type": "string", "description": "ID zadatka na internoj ploči"},
					},
					"required": []string{"id"},
				},
			},
		},
		{
			Type: "function",
			Function: ToolFunctionDef{
				Name:        "update_task",
				Description: "Mijenja status, vlasnika, pokušaj ili rezultat postojećeg zadatka.",
				Parameters: map[string]any{
					"type": "object",
					"properties": map[string]any{
						"id":      map[string]any{"type": "string"},
						"status":  map[string]any{"type": "string", "enum": []string{"ready", "blocked", "assigned", "done", "review"}},
						"owner":   map[string]any{"type": "string"},
						"result":  map[string]any{"type": "string"},
						"attempt": map[string]any{"type": "integer", "minimum": 1},
					},
					"required": []string{"id"},
				},
			},
		},
		{
			Type: "function",
			Function: ToolFunctionDef{
				Name:        "list_tasks",
				Description: "Prikazuje sažetak svih zadataka na internoj ploči bez punih poruka.",
				Parameters: map[string]any{
					"type":       "object",
					"properties": map[string]any{},
				},
			},
		},
		{
			Type: "function",
			Function: ToolFunctionDef{
				Name:        "list_files",
				Description: "Ispisuje datoteke i mape u project/ (putanje relativne na project/, točno onako kako ih upisuješ u ostale alate).",
				Parameters: map[string]any{
					"type":       "object",
					"properties": map[string]any{},
				},
			},
		},
		{
			Type: "function",
			Function: ToolFunctionDef{
				Name:        "read_file",
				Description: "Čita sadržaj datoteke unutar project/ (najviše 500 redaka odjednom; za nastavak pošalji offset).",
				Parameters: map[string]any{
					"type": "object",
					"properties": map[string]any{
						"path":   map[string]any{"type": "string", "description": "Putanja relativna na project/, npr. main.go ili internal/x/y.go"},
						"offset": map[string]any{"type": "integer", "description": "Od kojeg retka čitati (0 = početak)"},
						"limit":  map[string]any{"type": "integer", "description": "Koliko redaka vratiti (zadano 500)"},
					},
					"required": []string{"path"},
				},
			},
		},
		{
			Type: "function",
			Function: ToolFunctionDef{
				Name:        "write_file",
				Description: "Piše (ili prepisuje) puni sadržaj datoteke unutar project/.",
				Parameters: map[string]any{
					"type": "object",
					"properties": map[string]any{
						"path":    map[string]any{"type": "string", "description": "Putanja relativna na project/, npr. main.go ili internal/x/y.go"},
						"content": map[string]any{"type": "string", "description": "Puni tekstualni sadržaj datoteke"},
					},
					"required": []string{"path", "content"},
				},
			},
		},
		{
			Type: "function",
			Function: ToolFunctionDef{
				Name:        "append_file",
				Description: "Dodaje tekst na kraj datoteke unutar project/.",
				Parameters: map[string]any{
					"type": "object",
					"properties": map[string]any{
						"path":    map[string]any{"type": "string", "description": "Putanja relativna na project/, npr. main.go ili internal/x/y.go"},
						"content": map[string]any{"type": "string", "description": "Tekst koji se dodaje na kraj"},
					},
					"required": []string{"path", "content"},
				},
			},
		},
		{
			Type: "function",
			Function: ToolFunctionDef{
				Name:        "replace_in_file",
				Description: "Zamjenjuje točno jedan jedinstveni postojeći tekstualni blok u datoteci unutar project/.",
				Parameters: map[string]any{
					"type": "object",
					"properties": map[string]any{
						"path":     map[string]any{"type": "string", "description": "Putanja relativna na project/, npr. main.go ili internal/x/y.go"},
						"old_text": map[string]any{"type": "string", "description": "Točan postojeći blok teksta"},
						"new_text": map[string]any{"type": "string", "description": "Novi tekst kojim se zamjenjuje"},
					},
					"required": []string{"path", "old_text", "new_text"},
				},
			},
		},
		{
			Type: "function",
			Function: ToolFunctionDef{
				Name:        "delete_file",
				Description: "Briše datoteku unutar project/.",
				Parameters: map[string]any{
					"type": "object",
					"properties": map[string]any{
						"path": map[string]any{"type": "string", "description": "Putanja relativna na project/, npr. main.go ili internal/x/y.go"},
					},
					"required": []string{"path"},
				},
			},
		},
		{
			Type: "function",
			Function: ToolFunctionDef{
				Name:        "execute_command",
				Description: "Izvršava dopušteni program u project/ (nije shell; jedna naredba po pozivu). Go: build, test, vet, fmt, list, mod tidy|download|verify. npm: install, ci, run, run-script, test, list, ls, outdated, audit, view. npx: next, tsc, jest, playwright, eslint, prettier. Uz to mkdir -p, ls, cat, grep, wc, find, echo. Vlastiti program smije se pokrenuti SAMO s jednim argumentom: --help, -h, --version ili -v. Zabranjeno: go run, rm, cp, mv, curl, sh. Radna mapa je project/; working_dir je potreban samo za podmapu s drugim go.mod/package.json.",
				Parameters: map[string]any{
					"type": "object",
					"properties": map[string]any{
						"program":     map[string]any{"type": "string", "enum": []string{"go", "gofmt", "npm", "npx", "mkdir", "ls", "cat", "grep", "wc", "find", "echo"}},
						"args":        map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
						"working_dir": map[string]any{"type": "string", "description": "Podmapa project/ u kojoj se naredba izvršava. Izostavi za korijen project/."},
					},
					"required": []string{"program", "args"},
				},
			},
		},
		{
			Type: "function",
			Function: ToolFunctionDef{
				Name:        "save_plan",
				Description: "Sprema tvoj plan (popis datoteka, glavni tipovi i funkcije, redoslijed). Orchestrator ga prikazuje u svakom koraku i nikad ne skraćuje. Pozovi ga PRVI, prije pisanja koda; ažuriraj ako promijeniš strukturu.",
				Parameters: map[string]any{
					"type": "object",
					"properties": map[string]any{
						"plan": map[string]any{"type": "string", "description": "Kratki plan, najviše 2500 znakova"},
					},
					"required": []string{"plan"},
				},
			},
		},
		{
			Type: "function",
			Function: ToolFunctionDef{
				Name:        "abort_task",
				Description: "Odmah prekida rad kad zadatak NE MOŽEŠ napraviti dobro i u cijelosti unutar preostalih koraka (ili ga ne možeš planirati). Zadatak se tada bilježi kao neuspješan i ne troši se više koraka. Koristi samo kad je to stvarno istina; poluproizvod se ne isporučuje.",
				Parameters: map[string]any{
					"type": "object",
					"properties": map[string]any{
						"reason": map[string]any{"type": "string", "description": "Jasno objašnjenje zašto se zadatak ne može izvršiti u cijelosti"},
					},
					"required": []string{"reason"},
				},
			},
		},
		{
			Type: "function",
			Function: ToolFunctionDef{
				Name:        "search_web",
				Description: "Pretražuje web (Tavily) i vraća kratki sažetak, naslove, URL-ove i kratke isječke za dani upit. Koristi PRIJE pisanja koda kad nisi 100% siguran u točan naziv paketa, API poziv ili sintaksu neke biblioteke — ne izmišljaj, provjeri.",
				Parameters: map[string]any{
					"type": "object",
					"properties": map[string]any{
						"query": map[string]any{"type": "string", "description": "Tekst pretrage, npr. 'vercel ai sdk tool() inputSchema example'"},
					},
					"required": []string{"query"},
				},
			},
		},
	}
}

func workerToolsSchema() []ToolDef {
	var tools []ToolDef
	for _, tool := range toolsSchema() {
		switch tool.Function.Name {
		case "create_task", "update_task", "list_tasks", "delegate_task", "save_plan", "abort_task":
			continue
		default:
			tools = append(tools, tool)
		}
	}
	return tools
}

func pathInTaskScope(path string, scope []string) bool {
	target, err := safeWorkspacePath(path)
	if err != nil {
		return false
	}
	for _, entry := range scope {
		scopePath, err := safeWorkspacePath(entry)
		if err != nil {
			continue
		}
		rel, err := filepath.Rel(scopePath, target)
		if err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(os.PathSeparator)) && !filepath.IsAbs(rel) {
			return true
		}
	}
	return false
}

func runWorkerTool(name, rawArgs string, scope []string) string {
	switch name {
	case "write_file", "append_file", "replace_in_file", "delete_file":
		var args struct {
			Path string `json:"path"`
		}
		if err := json.Unmarshal([]byte(rawArgs), &args); err != nil {
			return "Greška parsiranja argumenata alata: " + err.Error()
		}
		// Zabrankuj direktan pristup task boardu
		cleanedSlash := filepath.ToSlash(filepath.Clean(args.Path))
		if cleanedSlash == ".orchestrator" || strings.HasPrefix(cleanedSlash, ".orchestrator/") {
			return "Greška: worker ne smije mijenjati .orchestrator/."
		}
		if !pathInTaskScope(args.Path, scope) {
			return "Greška: izmjena odbijena; putanja nije unutar scopea delegiranog zadatka."
		}
	}
	return runTool(name, rawArgs)
}

func finishDelegatedTask(taskID string, status TaskStatus, result string) error {
	tasks, err := loadTasks()
	if err != nil {
		return err
	}
	i, err := findTask(tasks, taskID)
	if err != nil {
		return err
	}
	tasks[i].Status = status
	tasks[i].Result = result
	tasks[i].UpdatedAt = time.Now().UTC()
	return saveTasks(tasks)
}

func failDelegatedTask(taskID, result string) string {
	if err := finishDelegatedTask(taskID, TaskStatusBlocked, result); err != nil {
		return result + " Greška spremanja blokiranog statusa: " + err.Error()
	}
	return result
}

func executeDelegatedTask(client *http.Client, apiKey, rawArgs string) string {
	var args struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal([]byte(rawArgs), &args); err != nil || strings.TrimSpace(args.ID) == "" {
		return "Greška: delegate_task zahtijeva valjani id."
	}
	tasks, err := loadTasks()
	if err != nil {
		return "Greška čitanja ploče: " + err.Error()
	}
	i, err := findTask(tasks, args.ID)
	if err != nil {
		return "Greška delegiranja: " + err.Error()
	}
	task := tasks[i]
	if task.Status != TaskStatusReady {
		return fmt.Sprintf("Greška delegiranja: zadatak %q nije spreman (status %s).", task.ID, task.Status)
	}
	for _, dependency := range task.Dependencies {
		depIndex, err := findTask(tasks, dependency)
		if err != nil {
			return fmt.Sprintf("Greška delegiranja: ovisnost %q ne postoji.", dependency)
		}
		if tasks[depIndex].Status != TaskStatusDone {
			return fmt.Sprintf("Greška delegiranja: ovisnost %q nije dovršena.", dependency)
		}
	}

	workerModel := modelForRole(task.Role)

	tasks[i].Status = TaskStatusAssigned
	tasks[i].Owner = "subagent:" + task.Role + "(" + workerModel + ")"
	tasks[i].Attempt++
	tasks[i].UpdatedAt = time.Now().UTC()
	if err := saveTasks(tasks); err != nil {
		return "Greška dodjele zadatka: " + err.Error()
	}

	task = tasks[i]
	taskData, err := json.Marshal(task)
	if err != nil {
		result := failDelegatedTask(task.ID, "Neuspješno serijaliziranje zadatka.")
		return result + " " + err.Error()
	}
	messages := []ChatMessage{
		{
			Role: "system",
			Content: strPtr(`Ti si podagent za jedan konkretan zadatak. Radi samo cilj iz zapisa zadatka.

Postupak (slijedi ovim redom):
1. Odmah pozovi write_file da stvoriš potrebne datoteke (npr. utils/greet.go i utils/greet_test.go). write_file SAM stvara sve potrebne mape - NE provjeravaj prvo ls/execute_command postoji li mapa, samo piši datoteku izravno kao prvi korak.
2. Tek nakon što su datoteke napisane, koristi execute_command (npr. go build ./... ili go test ./...) da provjeriš da kod radi.
3. Ako provjera ne uspije, popravi kod pomoću write_file ili replace_in_file i provjeri ponovno.
4. Nikad ne ponavljaj identičnu provjeru dva puta zaredom - ako već znaš rezultat, prijeđi na sljedeći korak.

Dostupne izmjene ograničene su scopeom, a alati će odbiti izmjene izvan njega. Ne delegiraj dalje i ne mijenjaj orkestratorsku ploču. Završni odgovor sažeto navodi izmjene, provjere i preostale rizike.



` + toolRules + `

` + codeStandard),
		},
		{Role: "user", Content: strPtr("Izvrši ovaj zadatak:\n" + string(taskData))},
	}

	var result string
	for step := 1; step <= maxWorkerSteps; step++ {
		if step == maxWorkerSteps-workerFinishWarningSteps {
			messages = append(messages, ChatMessage{Role: "user", Content: strPtr(finishWarningText(maxWorkerSteps-step, maxWorkerSteps-step-stepsSafetyReserve))})
		}
		compactHistory(messages)
		resp, err := callModelWithRetry(client, apiKey, workerModel, messages, workerToolsSchema(), fmt.Sprintf("Podagent %s korak %d", task.ID, step))
		if err != nil {
			return failDelegatedTask(task.ID, "Poziv podagenta nije uspio: "+shorten(err.Error(), 600))
		}
		msg := resp.Choices[0].Message
		if len(msg.ToolCalls) == 0 {
			if strings.TrimSpace(msg.Content) == "" {
				messages = append(messages, ChatMessage{Role: "user", Content: strPtr("Napiši završni sažetak izmjena, provjera i preostalih rizika.")})
				continue
			}
			if err := finishDelegatedTask(task.ID, TaskStatusDone, msg.Content); err != nil {
				return "Zadatak je izvršen, ali spremanje rezultata nije uspjelo: " + err.Error()
			}
			return fmt.Sprintf("Zadatak %s dovršen [%s]:\n%s", task.ID, workerModel, msg.Content)
		}
		messages = append(messages, ChatMessage{Role: "assistant", Content: optionalText(msg.Content), ToolCalls: msg.ToolCalls})
		for _, call := range msg.ToolCalls {
			toolResult := runWorkerTool(call.Function.Name, call.Function.Arguments, task.Scope)
			fmt.Printf("    [worker %s/%s step %d] %s -> %s\n", task.ID, task.Role, step, call.Function.Name, strings.ReplaceAll(toolResult, "\n", " | "))
			messages = append(messages, ChatMessage{Role: "tool", ToolCallID: call.ID, Content: strPtr(nonEmpty(toolResult))})
		}
		addStepsLeftNote(messages, step, maxWorkerSteps, workerFinishWarningSteps)
	}
	result = fmt.Sprintf("Podagent je dosegnuo ograničenje od %d koraka.", maxWorkerSteps)
	if err := finishDelegatedTask(task.ID, TaskStatusBlocked, result); err != nil {
		return result + " Greška spremanja statusa: " + err.Error()
	}
	return result
}

// optionalText vraća nil (JSON null) za prazan tekst. Claude modeli preko
// OpenRoutera odbijaju poruke s praznim tekstom, a null uz tool_calls je
// standardni OpenAI format koji prihvaćaju svi modeli.
func optionalText(s string) *string {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil
	}
	return &s
}

func nonEmpty(s string) string {
	if strings.TrimSpace(s) == "" {
		return "(prazan rezultat)"
	}
	return s
}

// toolRules: jedino mjesto gdje se modelu kaže što execute_command STVARNO
// dopušta (vidi commandRejection). Ako mijenjaš commandRejection, promijeni i ovo.
const toolRules = `NAREDBE: execute_command nije shell. Program ide u polje "program", argumenti u "args", jedna naredba po pozivu, bez &&, ; ili |. Dopušteno: go (build, test, vet, fmt, list, mod tidy|download|verify), gofmt, npm, npx (next, tsc, jest, playwright, eslint, prettier), mkdir -p, ls, cat, grep, wc, find, echo. Zabranjeno: go run, go build -o, rm, cp, mv, curl, sh. Vlastiti program smiješ pokrenuti samo s --help; ponašanje programa provjeravaš testom koji poziva njegove funkcije, s datotekama u t.TempDir(). Datoteke brišeš samo alatom delete_file.`

// codeStandard je jedini "skill": kratak standard koda, ugrađen u prompt da ga
// razgovor nikad ne skrati.
const codeStandard = `STANDARD KODA: greške vraćaj kao error, u bibliotečnom kodu ne panikiraj i nikad ne ignoriraj error. Zatvaraj resurse (defer Close). Imena neka su konačna i jasna, bez privremenih imena i zaostalih debug ispisa. Pokrij rubne slučajeve (prazan ulaz, nil, granice). Datoteke i mape za testove stvaraj u t.TempDir(), nikad kao stvarne mape u project/.`

const mainSystemPrompt = `Ti si inženjer koji gradi traženi program u mapi project/. Izvršavaj zapovijedi točno.

ZAPOVIJEDI
1. PLAN PRVI. Prvi korak je save_plan: datoteke, glavni tipovi i funkcije te procjena koraka. Imaš ih 90, a zadnjih 15 je rezerva za završnu provjeru. Plan se drži u svakom koraku.
2. PREKINI AKO NE MOŽEŠ. Ako ne možeš napraviti dobar plan i izvršiti ga u cijelosti unutar koraka, odmah pozovi abort_task s jasnim razlogom. Prekid je ispravan ishod; poluproizvod nije.
3. SAMO project/. Sve putanje u alatima su relativne na project/ (main.go, internal/x/y.go), a naredbe se izvršavaju u project/. Izvan njega ne postoji ništa.
4. TOČAN OPSEG. Napravi ono što je traženo, ni manje ni više, i strukturu iz plana ne mijenjaj bez nužde. delegate_task koristi samo za jasno odvojene dijelove; inače radi sam.
5. PIŠI CIJELO. Svaku datoteku napiši jednom, potpuno, bez TODO-a i lažnih implementacija. Svaka funkcija mora biti pozvana iz programa, svaka opcija i tvrdnja u README-u mora stvarno raditi, a sve što README spominje mora postojati. Program mora krenuti s --help bez pada.
6. PROVJERI. Zatim redom, svaku zasebno: go build ./..., go vet ./..., go test ./... (ili npm run build, npm test). Testove piši gdje trebaju; moraju proći. Popravljaj prema stvarnom izlazu greške i ne ponavljaj naredbu koja je pala bez izmjene koda.
7. MIJENJAJ TOČNO. Postojeći kod mijenjaš alatom replace_in_file s točnim tekstom iz datoteke (Go koristi tabove) ili ponovnim write_file. Potpise već imaš u PREGLEDU PROJEKTA; ne listaj i ne čitaj ono što pregled već pokazuje.
8. PRETRAGA. search_web samo za API ili paket koji stvarno ne poznaješ; najviše 2 po temi i 12 ukupno.
9. GREŠKE SE NE TOLERIRAJU. Na kraju orchestrator SAM pokreće build, vet, test, pokretanje s --help, provjeru putanja iz README-a i nekorištenih funkcija; što ne prođe, zadatak je neuspješan. Kod formatira on (gofmt). Na UPOZORENJE O KORACIMA odmah pojednostavi rješenje ili prekini s abort_task.
10. IZVJEŠTAJ. Završi kratkim izvještajem na hrvatskom: što je napravljeno i što je provjereno.

` + toolRules + `

` + codeStandard

// modelHTTPError je greška kad OpenRouter vrati HTTP status različit od 200.
type modelHTTPError struct {
	Status int
	Body   string
}

func (e *modelHTTPError) Error() string {
	return fmt.Sprintf("HTTP %d: %s", e.Status, e.Body)
}

// isRetryableModelError: ima li smisla isti zahtjev poslati ponovno?
// 429 (previše zahtjeva), 401 (OpenRouter/Nvidia ga zna vratiti prolazno,
// npr. kad nakon 429 proba BYOK ključ), 408 i 5xx su prolazni. 400
// (npr. prevelik razgovor), 402 (nema kredita), 403 i 404 se NE popravljaju
// ponavljanjem - tada odmah odustajemo umjesto da čekamo minutama.
func isRetryableModelError(err error) bool {
	var httpErr *modelHTTPError
	if errors.As(err, &httpErr) {
		switch {
		case httpErr.Status == 401, httpErr.Status == 408, httpErr.Status == 429:
			return true
		case httpErr.Status >= 500:
			return true
		default:
			return false
		}
	}
	// mrežna greška, timeout, neispravan JSON odgovora - vrijedi pokušati ponovno
	return true
}

const maxCallRetries = 6

// callModelWithRetry zove model i ponavlja poziv s rastućom pauzom (3s, 6s,
// 12s, 24s, 48s, 60s) kod prolaznih grešaka i kod odgovora bez ijednog
// "choice". Koriste ga i glavni agent i podagenti (prije su podagenti
// odustajali već na prvoj 429 grešci). label služi samo za log.
func callModelWithRetry(client *http.Client, apiKey, model string, messages []ChatMessage, tools []ToolDef, label string) (ChatResponse, error) {
	var lastErr error
	for attempt := 0; attempt <= maxCallRetries; attempt++ {
		if attempt > 0 {
			wait := time.Duration(1<<uint(attempt-1)) * 3 * time.Second
			if wait > 60*time.Second {
				wait = 60 * time.Second
			}
			fmt.Fprintf(os.Stderr, "%s: greška pozivanja modela (pokušaj %d/%d), čekam %v: %v\n", label, attempt, maxCallRetries, wait, shorten(lastErr.Error(), 400))
			time.Sleep(wait)
		}
		resp, err := callModel(client, apiKey, model, messages, tools)
		if err != nil {
			lastErr = err
			if !isRetryableModelError(err) {
				return resp, fmt.Errorf("greška koja se ne rješava ponavljanjem: %w", err)
			}
			continue
		}
		if len(resp.Choices) == 0 {
			lastErr = errors.New("odgovor modela nema nijedan choice")
			continue
		}
		return resp, nil
	}
	return ChatResponse{}, fmt.Errorf("nakon %d ponovnih pokušaja: %w", maxCallRetries, lastErr)
}

func shorten(s string, max int) string {
	if len(s) <= max {
		return s
	}
	return s[:max] + "...(skraćeno)"
}

// ─── Skraćivanje razgovora ──────────────────────────────────────────────────
// Svaki korak modelu šalje CIJELI dosadašnji razgovor. Bez skraćivanja on raste
// do stotina tisuća znakova (pune datoteke iz write_file/read_file, izlazi
// builda...), model postaje spor, troši kvotu, a na kraju provider vrati grešku
// jer je razgovor prevelik. compactHistory skraćuje STARE izlaze alata i STARE
// argumente poziva alata (npr. sadržaj datoteke koji je model već zapisao na
// disk) - zadnjih keepRecent poruka i prve dvije (system prompt + zadatak)
// ostaju netaknute. Model uvijek može ponovno pozvati read_file ako mu treba.

const (
	compactKeepRecent     = 16
	compactToolResultMax  = 600
	compactToolResultKeep = 400
	compactArgValueMax    = 300
	// pametno sažimanje (2026-12-11): rezultati "jeftinih" alata režu se jako,
	// a ono što je model napisao ili pročitao iz vlastitog koda sažima se
	// blaže (pun pregled koda ionako drži buildProjectOverview).
	compactVolatileKeep = 200 // list_files, search_web, execute_command, skillovi, ploča
	compactReadFileKeep = 900 // read_file
	compactCodeArgMax   = 700 // content/new_text/old_text u write/replace/append
)

const compactedNote = "\n...(stariji izlaz skraćen da razgovor ne preraste; ako ti treba cijeli sadržaj, pozovi alat ponovno)"

// toolCallInfo veže ID poziva uz ime alata, da znamo što je koji rezultat.
func toolNamesByID(messages []ChatMessage) map[string]string {
	names := map[string]string{}
	for _, m := range messages {
		for _, tc := range m.ToolCalls {
			names[tc.ID] = tc.Function.Name
		}
	}
	return names
}

func toolResultKeep(name string) int {
	switch name {
	case "list_files", "search_web", "execute_command",
		"list_tasks", "create_task", "update_task", "delegate_task":
		return compactVolatileKeep
	case "read_file":
		return compactReadFileKeep
	}
	return compactToolResultKeep
}

func compactHistory(messages []ChatMessage) {
	end := len(messages) - compactKeepRecent
	names := toolNamesByID(messages)
	for i := 2; i < end; i++ {
		m := &messages[i]
		if m.Role == "tool" && m.Content != nil {
			keep := toolResultKeep(names[m.ToolCallID])
			limit := compactToolResultMax
			if keep > limit {
				limit = keep + 100
			}
			if len(*m.Content) > limit {
				m.Content = strPtr(truncateUTF8((*m.Content), keep) + compactedNote)
			}
		}
		for j := range m.ToolCalls {
			m.ToolCalls[j].Function.Arguments = compactArguments(m.ToolCalls[j].Function.Arguments)
		}
	}
}

// compactArguments skraćuje duge tekstualne vrijednosti u JSON argumentima
// poziva alata, a rezultat ostaje ispravan JSON.
func compactArguments(raw string) string {
	if len(raw) <= compactArgValueMax {
		return raw
	}
	var args map[string]any
	if err := json.Unmarshal([]byte(raw), &args); err != nil {
		return raw
	}
	changed := false
	for k, v := range args {
		max := compactArgValueMax
		if k == "content" || k == "new_text" || k == "old_text" {
			max = compactCodeArgMax
		}
		if str, ok := v.(string); ok && len(str) > max {
			args[k] = truncateUTF8(str, max) + "...(skraćeno - cijeli sadržaj je na disku, a potpisi su u pregledu projekta)"
			changed = true
		}
	}
	if !changed {
		return raw
	}
	out, err := json.Marshal(args)
	if err != nil {
		return raw
	}
	return string(out)
}

// truncateUTF8 reže string na najviše max bajtova bez lomljenja UTF-8 znaka
// (č, ć, š... su 2 bajta).
func truncateUTF8(s string, max int) string {
	if len(s) <= max {
		return s
	}
	for max > 0 && !utf8.RuneStart(s[max]) {
		max--
	}
	return s[:max]
}

func callModel(client *http.Client, apiKey, model string, messages []ChatMessage, tools []ToolDef) (ChatResponse, error) {
	var out ChatResponse
	reqBody := ChatRequest{
		Model:    model,
		Messages: messages,
		Tools:    tools,
		// Nemotron je reasoning model - interni "thinking" trag troši dio
		// ovog budžeta prije stvarnog odgovora. Na 4096 je trag znao
		// potrošiti sve, pa ne preostane ništa za content/tool_calls
		// (model vrati prazno, uvijek na istom mjestu, ne nasumično).
		MaxCompletionTokens: 16000,
	}
	payload, err := json.Marshal(reqBody)
	if err != nil {
		return out, err
	}
	req, err := http.NewRequest("POST", apiEndpoint, bytes.NewBuffer(payload))
	if err != nil {
		return out, err
	}
	req.Header.Set("Authorization", "Bearer "+apiKey)
	req.Header.Set("Content-Type", "application/json")

	resp, err := client.Do(req)
	if err != nil {
		return out, err
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return out, err
	}
	if resp.StatusCode != http.StatusOK {
		return out, &modelHTTPError{Status: resp.StatusCode, Body: string(body)}
	}
	if err := json.Unmarshal(body, &out); err != nil {
		return out, err
	}
	return out, nil
}

// removeBuildArtifacts briše izvršne binarne datoteke (ELF/Mach-O/PE, ili
// datoteke s execute bitom koje sadrže NUL bajtove) iz project/ stabla.
// Korisnik u sučelju dobiva samo izvorni kod; binarka (npr. nakon
// "go build -o x") se prije prikazivala kao "kod" pun nečitljivih znakova.
// Slike i ostale ne-izvršne binarne datoteke se NE diraju.
func removeBuildArtifacts(projectDir string) []string {
	var removed []string
	_ = filepath.WalkDir(projectDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			if path != projectDir && skipDirName(d.Name()) {
				return filepath.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return nil
		}
		f, err := os.Open(path)
		if err != nil {
			return nil
		}
		head := make([]byte, 8192)
		n, _ := io.ReadFull(f, head)
		f.Close()
		head = head[:n]
		isExecFormat := bytes.HasPrefix(head, []byte("\x7fELF")) ||
			bytes.HasPrefix(head, []byte{0xcf, 0xfa, 0xed, 0xfe}) || // Mach-O 64
			bytes.HasPrefix(head, []byte{0xfe, 0xed, 0xfa, 0xcf}) ||
			(bytes.HasPrefix(head, []byte("MZ")) && bytes.IndexByte(head, 0) >= 0) // Windows .exe
		isExecBinary := info.Mode()&0o111 != 0 && bytes.IndexByte(head, 0) >= 0
		if !isExecFormat && !isExecBinary {
			return nil
		}
		if err := os.Remove(path); err == nil {
			rel, _ := filepath.Rel(projectDir, path)
			removed = append(removed, filepath.ToSlash(rel))
		}
		return nil
	})
	return removed
}

// finalCleanup se zove neposredno prije ispisa "Finalna verifikacija" retka
// (NAKON provjera, jer i go build zna ostaviti binarku).
func finalCleanup(projectDir string) {
	if removed := removeBuildArtifacts(projectDir); len(removed) > 0 {
		fmt.Printf("Uklonjene izvršne datoteke iz project/ (isporučuje se samo izvorni kod): %s\n", strings.Join(removed, ", "))
	}
}

// abortTask se poziva kad zadatak mora stati prije nego je gotov (model
// nedostupan, stalno prazni odgovori). Prije se proces samo ugasio bez
// "Finalna verifikacija" retka, pa je Next.js sučelje to prikazivalo kao
// normalan rezultat. Sad UVIJEK ispišemo jasan redak o neuspjehu (koji
// /api/studio/result prepoznaje) i izvještaj o trenutnom stanju koda.
func abortTask(projectDir, reason string) {
	_, report := runVerification(projectDir)
	finalCleanup(projectDir)
	fmt.Printf("ZADATAK PREKINUT: %s\n", reason)
	fmt.Printf("\n--- Finalna verifikacija: NIJE PROŠLA (zadatak prekinut prije kraja) ---\n%s\n", report)
	os.Exit(1)
}

// agentAbortText je izlaz kad agent SAM prekine rad alatom abort_task.
// Sadrži redak "Finalna verifikacija: NIJE PROŠLA" koji sučelje prepoznaje.
func agentAbortText(rawArgs string) string {
	reason := "(razlog nije naveden)"
	var a struct {
		Reason string `json:"reason"`
	}
	if err := json.Unmarshal([]byte(rawArgs), &a); err == nil && strings.TrimSpace(a.Reason) != "" {
		reason = strings.TrimSpace(a.Reason)
	}
	return fmt.Sprintf("ZADATAK PREKINUT (agent): %s\n\n--- Finalna verifikacija: NIJE PROŠLA (agent je sam prekinuo rad jer zadatak ne može isporučiti u cijelosti) ---\n", reason)
}

// startupFail: orchestrator se nije uspio ni pokrenuti (nema ključa, ne može
// očistiti workspace...). I tada ispisujemo redak o neuspjehu da sučelje ne
// bi prikazalo STARI rezultat iz workspace/project kao da je novi.
func startupFail(reason string) {
	fmt.Fprintln(os.Stderr, reason)
	fmt.Printf("ZADATAK NIJE POKRENUT: %s\n", reason)
	fmt.Println("\n--- Finalna verifikacija: NIJE PROŠLA (orchestrator se nije pokrenuo) ---")
	os.Exit(1)
}

func main() {
	apiKey := os.Getenv("OPENROUTER_API_KEY")
	if apiKey == "" {
		startupFail("Nema OPENROUTER_API_KEY u okruženju.")
	}
	if err := os.MkdirAll(workspaceDir, 0o755); err != nil {
		startupFail(fmt.Sprintf("Greška workspace: %v", err))
	}

	// Workspace root i mapa "project" se čiste prije svakog pokretanja, da
	// ostaci (stari go.mod/*.go izvan project/, stare binarke, tuđi fileovi)
	// iz prethodnog zadatka ne zbunjuju novi zadatak i ne koliziraju s njim
	// (npr. stari root go.mod s modulom istog imena kao mapa "project" je
	// uzrokovao "go: build output "project" already exists and is a
	// directory"). Postavi KEEP_PROJECT=1 u okruženju da preskočiš čišćenje
	// (npr. kad svjesno nastavljaš rad na istom projektu kroz više pokretanja).
	projectDir := filepath.Join(workspaceDir, "project")
	if os.Getenv("KEEP_PROJECT") != "1" {
		entries, err := os.ReadDir(workspaceDir)
		if err != nil {
			startupFail(fmt.Sprintf("Greška čitanja workspacea: %v", err))
		}
		keep := map[string]bool{"project": true, ".orchestrator": true, "plan.txt": true}
		for _, e := range entries {
			if keep[e.Name()] {
				continue
			}
			if err := os.RemoveAll(filepath.Join(workspaceDir, e.Name())); err != nil {
				startupFail(fmt.Sprintf("Greška čišćenja %s: %v", e.Name(), err))
			}
		}
		if err := os.RemoveAll(projectDir); err != nil {
			startupFail(fmt.Sprintf("Greška čišćenja project mape: %v", err))
		}
		// Ploča zadataka (.orchestrator/tasks.jsonl) NIJE bila u popisu za brisanje
		// iznad (keep[".orchestrator"]=true), pa su se zadaci iz prethodnog,
		// nepovezanog zadatka znali pojaviti u list_tasks novog zadatka i
		// zbunjivati orchestrator. Svaki novi zadatak kreće s praznom pločom.
		if boardPath, err := safeWorkspacePath(boardFile); err == nil {
			if err := os.Remove(boardPath); err != nil && !os.IsNotExist(err) {
				startupFail(fmt.Sprintf("Greška čišćenja task boarda: %v", err))
			}
		}
		fmt.Fprintln(os.Stderr, "workspace root i project mapa očišćeni (postavi KEEP_PROJECT=1 da preskočiš).")
	}
	if err := os.MkdirAll(projectDir, 0o755); err != nil {
		startupFail(fmt.Sprintf("Greška workspace: %v", err))
	}

	systemPrompt := mainSystemPrompt

	goal := ""
	if len(os.Args) > 1 {
		goal = strings.Join(os.Args[1:], " ")
	} else {
		planPath := filepath.Join(workspaceDir, "plan.txt")
		if data, err := os.ReadFile(planPath); err == nil && len(strings.TrimSpace(string(data))) > 0 {
			goal = "Izvrši zadatak opisan u plan.txt:\n\n" + strings.TrimSpace(string(data))
		} else {
			goal = "Pregledaj ./workspace i ukratko opiši projektno stanje te predloži sljedeći konkretan korak."
		}
	}

	requested := os.Getenv("ORCH_MODEL")
	var marked string
	goal, marked = extractModel(goal)
	if marked != "" {
		requested = marked
	}
	if requested != "" {
		if !allowedModels[requested] {
			startupFail(fmt.Sprintf("model %q nije na popisu dopuštenih modela (allowedModels u main.go)", requested))
		}
		modelName = requested
	}
	fmt.Printf("Model: %s\n", modelName)

	messages := []ChatMessage{
		{Role: "system", Content: strPtr(systemPrompt)},
		{Role: "user", Content: strPtr(goal)},
	}
	tools := toolsSchema()
	client := &http.Client{Timeout: 240 * time.Second}

	repairRound := 0
	checkpointDone := false
	checkpointStep := maxSteps - verificationReserveSteps

	// stepLimit je trenutna granica koraka. Kad se potroši, a provjera ne
	// prolazi, model dobiva dodatnih repairStepsPerRound koraka SAMO za
	// popravak (najviše maxRepairRounds puta ukupno, zajedno s krugovima
	// kad model sam kaže "gotovo"). Prije je run tada samo završavao s
	// "Dosegnut maksimalan broj koraka" bez ikakvog kruga popravka.
	stepLimit := maxSteps
	for step := 1; ; step++ {
		if step > stepLimit {
			if repairRound >= maxRepairRounds {
				break
			}
			passed, report := runVerification(projectDir)
			if passed {
				break
			}
			repairRound++
			stepLimit += repairStepsPerRound
			fmt.Printf("[korak %d] koraci potrošeni, provjera NIJE PROŠLA - krug popravka %d/%d (+%d koraka)\n", step, repairRound, maxRepairRounds, repairStepsPerRound)
			messages = append(messages, ChatMessage{
				Role: "user",
				Content: strPtr(fmt.Sprintf(
					"KORACI SU POTROŠENI, a završna provjera NIJE PROŠLA. Dobivaš još %d koraka (krug popravka %d/%d) SAMO za popravak grešaka iz izvještaja ispod. Ništa novo ne dodaj i ne mijenjaj strukturu. Kad popraviš, odmah javi da je gotovo.\n\n%s",
					repairStepsPerRound, repairRound, maxRepairRounds, report)),
			})
		}
		if step == maxSteps-finishWarningSteps {
			messages = append(messages, ChatMessage{Role: "user", Content: strPtr(finishWarningText(maxSteps-step, maxSteps-step-verificationReserveSteps))})
			fmt.Printf("[korak %d] upozorenje: preostalo %d koraka\n", step, maxSteps-step)
		}
		// Prisilni checkpoint: kad preostane samo verificationReserveSteps
		// koraka, orchestrator SAM (bez da pita model) pokrene finalne
		// provjere i ubaci stvarni rezultat u razgovor — umjesto da se
		// osloni na to da model sam procijeni kad je red na provjeru prije
		// nego mu ponestane koraka.
		if !checkpointDone && step == checkpointStep {
			checkpointDone = true
			passed, report := runVerification(projectDir)
			status := "PROŠLO"
			if !passed {
				status = "NIJE PROŠLO"
			}
			fmt.Printf("[korak %d] prisilna provjera prije isteka koraka: %s\n", step, status)
			messages = append(messages, ChatMessage{
				Role: "user",
				Content: strPtr(fmt.Sprintf(
					"SUSTAVSKA PROVJERA (preostaje otprilike %d koraka): orchestrator je sam, neovisno o tebi, pokrenuo finalne build/test provjere na cijelom project/ stablu. Rezultat: %s.\n\n%s\n\nAko nije prošlo, ODMAH popravi stvarne greške iz izvještaja iznad (ne piši nove nepotrebne datoteke) i tek onda javi da je zadatak gotov. Ako je prošlo, slobodno odmah javi da je zadatak gotov.",
					maxSteps-step, status, report)),
			})
			continue
		}

		compactHistory(messages)
		messages = withOverview(messages, projectDir)

		var resp ChatResponse
		const maxEmptyRetries = 3
		emptyAttempt := 0
		for {
			var err error
			resp, err = callModelWithRetry(client, apiKey, modelName, messages, tools, fmt.Sprintf("Korak %d", step))
			if err != nil {
				abortTask(projectDir, fmt.Sprintf("model nije dostupan na koraku %d: %s", step, shorten(err.Error(), 600)))
			}
			m := resp.Choices[0].Message
			if len(m.ToolCalls) > 0 || strings.TrimSpace(m.Content) != "" {
				break
			}
			fmt.Fprintf(os.Stderr, "Korak %d: prazan odgovor modela (finish_reason=%q)\n", step, resp.Choices[0].FinishReason)
			if emptyAttempt >= maxEmptyRetries {
				abortTask(projectDir, fmt.Sprintf("model %d puta zaredom nije vratio ni alat ni tekst (finish_reason=%q)", maxEmptyRetries+1, resp.Choices[0].FinishReason))
			}
			emptyAttempt++
			time.Sleep(2 * time.Second)
		}
		msg := resp.Choices[0].Message
		if len(msg.ToolCalls) > 0 {
			messages = append(messages, ChatMessage{
				Role:      "assistant",
				Content:   optionalText(msg.Content),
				ToolCalls: msg.ToolCalls,
			})
			for _, tc := range msg.ToolCalls {
				if tc.Function.Name == "abort_task" {
					finalCleanup(projectDir)
					fmt.Print(agentAbortText(tc.Function.Arguments))
					os.Exit(1)
				}
				var res string
				if tc.Function.Name == "delegate_task" {
					res = executeDelegatedTask(client, apiKey, tc.Function.Arguments)
				} else {
					res = runTool(tc.Function.Name, tc.Function.Arguments)
				}
				fmt.Printf("[%d] tool %s -> %s\n", step, tc.Function.Name, strings.ReplaceAll(res, "\n", " | "))
				messages = append(messages, ChatMessage{
					Role:       "tool",
					ToolCallID: tc.ID,
					Content:    strPtr(nonEmpty(res)),
				})
			}
			addStepsLeftNote(messages, step, stepLimit, finishWarningSteps)
			continue
		}

		// U ovoj točki msg uvijek ima ili tool_calls ili neprazan content
		// (prazan odgovor je gore već riješen ponovnim pokušajima).
		//
		// Model TVRDI da je zadatak gotov — ne vjerujemo mu na riječ.
		// Orchestrator sam pokreće neovisnu build/test provjeru na cijelom
		// project/ stablu (ovo je ujedno i rješenje za worker/glavni-agent
		// konflikt: provjera uvijek gleda cijelo stablo, bez obzira tko je
		// što pisao) i ne dopušta isporuku kao "gotov" dok to ne prođe.
		passed, report := runVerification(projectDir)
		if passed {
			finalCleanup(projectDir)
			fmt.Println(msg.Content)
			fmt.Printf("\n--- Finalna verifikacija: PROŠLA ---\n%s\n", report)
			return
		}

		repairRound++
		if repairRound > maxRepairRounds {
			finalCleanup(projectDir)
			fmt.Printf("ZADATAK NIJE PROŠAO FINALNU VERIFIKACIJU nakon %d pokušaja popravka.\n", maxRepairRounds)
			fmt.Println("Zadnji tekstualni odgovor modela:\n" + msg.Content)
			fmt.Printf("\n--- Finalna verifikacija: NIJE PROŠLA ---\n%s\n", report)
			return
		}
		messages = append(messages, ChatMessage{Role: "assistant", Content: strPtr(strings.TrimSpace(msg.Content))})
		messages = append(messages, ChatMessage{
			Role: "user",
			Content: strPtr(fmt.Sprintf(
				"Tvrdiš da je zadatak gotov, ali orchestrator je sam, neovisno o tebi, pokrenuo finalne build/test provjere na cijelom project/ stablu i NISU PROŠLE (pokušaj popravka %d/%d):\n\n%s\n\nPopravi STVARNE greške iz izvještaja iznad prije nego ponovno kažeš da je gotovo. Ne javljaj da je gotovo dok provjere stvarno ne prođu.",
				repairRound, maxRepairRounds, report)),
		})
	}

	// Dosegnut je maksimalan broj koraka a da model nije (uvjerljivo) rekao
	// da je gotovo. Svejedno pokušaj zadnju neovisnu verifikaciju da se barem
	// zna je li trenutno stanje projekta build-prolazno, umjesto golog
	// "gotovi su koraci" bez ikakvog stvarnog podatka o stanju koda.
	passed, report := runVerification(projectDir)
	status := "PROŠLA"
	if !passed {
		status = "NIJE PROŠLA"
	}
	finalCleanup(projectDir)
	fmt.Println("Dosegnut maksimalan broj koraka bez konačnog odgovora modela.")
	fmt.Printf("\n--- Finalna verifikacija: %s ---\n%s\n", status, report)
}

// ─── Dodatne osnovne provjere (2026-12-10) ─────────────────────────────────
// Korisnik ne traži savršen kod iz prve (sitnice rješava ručno), ali traži tri
// osnovne stvari koje se mogu provjeriti bez ijednog testa:
//   1. program se stvarno POKRENE (izgradi se u privremenoj mapi izvan
//      project/ i pokrene s --help; pad/panic = neuspjeh),
//   2. putanje koje README/dokumentacija spominju stvarno postoje,
//   3. svaka napisana funkcija ima dio koda koji je poziva (nema "mrtvih"
//      funkcija koje je model napisao i zaboravio povezati).
// Testovi (go test) ostaju neobavezni — ali ako postoje, moraju proći.

const (
	// smokeRunTimeout - koliko dugo čekamo da program s --help završi. Ako
	// radi dulje (npr. web server koji ignorira --help i samo se pokrene),
	// to prihvaćamo kao "pokrenuo se i radi" i ugasimo ga.
	smokeRunTimeout = 3 * time.Second
	// smokeMaxPrograms - najviše toliko main paketa po modulu pokrećemo.
	smokeMaxPrograms = 5
	// docScanMaxDepth - koliko duboko tražimo .md datoteke u project/.
	docScanMaxDepth = 3
)

// goFuncInfo opisuje jednu funkciju/metodu nađenu u izvornom kodu.
type goFuncInfo struct {
	Name     string // ime funkcije (za metode samo ime metode)
	Display  string // za izvještaj: "Tip.Metoda" ili "Funkcija"
	File     string // relativna putanja datoteke
	Line     int
	Exported bool
	IsMethod bool
}

// goSourceInfo je rezultat jednog prolaza kroz sav ne-testni Go kod modula.
type goSourceInfo struct {
	funcs    []goFuncInfo
	uses     map[string]int  // ime -> broj korištenja (izvan vlastite deklaracije i tijela)
	mainDirs []string        // relativne mape s package main
	ifaceSet map[string]bool // imena metoda deklariranih u interface tipovima
}

// wellKnownMethods su metode koje Go standardna biblioteka (ili česti paketi)
// pozivaju "sami" preko interfacea — npr. fmt zove String(), json zove
// MarshalJSON(). Takve metode NISU mrtve iako ih kod nigdje izravno ne zove.
var wellKnownMethods = map[string]bool{
	"String": true, "GoString": true, "Error": true, "Unwrap": true, "Is": true, "As": true, "Format": true,
	"Read": true, "Write": true, "Close": true, "Seek": true, "ReadFrom": true, "WriteTo": true, "ReadAt": true, "WriteAt": true,
	"ServeHTTP": true, "RoundTrip": true,
	"MarshalJSON": true, "UnmarshalJSON": true, "MarshalText": true, "UnmarshalText": true,
	"MarshalYAML": true, "UnmarshalYAML": true, "MarshalBinary": true, "UnmarshalBinary": true,
	"Len": true, "Less": true, "Swap": true, "Push": true, "Pop": true,
	"Scan": true, "Value": true, "Run": true,
	"Get": true, "Set": true, "Type": true, // flag.Value / pflag.Value
	"Deadline": true, "Done": true, "Err": true,
	"Name": true, "Size": true, "Mode": true, "ModTime": true, "IsDir": true, "Sys": true,
	"Open": true, "Stat": true, "ReadDir": true,
	"Lock": true, "Unlock": true,
}

// collectGoSource parsira sve ne-testne .go datoteke u modulu (root) i skuplja
// deklarirane funkcije, sva korištenja imena i mape s package main. Ovo je
// namjerno jednostavna analiza po IMENU (bez provjere tipova) — ako se bilo
// gdje spominje isto ime, funkcija se smatra korištenom. Time su lažni alarmi
// rijetki (radije propustimo pokoju mrtvu funkciju nego da lažno optužimo).
func collectGoSource(root string) (goSourceInfo, error) {
	info := goSourceInfo{uses: map[string]int{}, ifaceSet: map[string]bool{}}
	mainDirSet := map[string]bool{}
	fset := token.NewFileSet()

	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			if path != root && (skipDirName(d.Name()) || strings.HasPrefix(d.Name(), ".") || d.Name() == "testdata") {
				return filepath.SkipDir
			}
			// podmapa s vlastitim go.mod je drugi modul — provjerava se zasebno
			if path != root {
				if _, err := os.Stat(filepath.Join(path, "go.mod")); err == nil {
					return filepath.SkipDir
				}
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		file, err := parser.ParseFile(fset, path, nil, parser.ParseComments)
		if err != nil {
			return nil // sintaksne greške ionako hvata go build
		}
		rel, _ := filepath.Rel(root, path)
		rel = filepath.ToSlash(rel)
		if file.Name.Name == "main" {
			mainDirSet[filepath.ToSlash(filepath.Dir(rel))] = true
		}

		// Interface metode: ime metode u interfaceu znači da se metoda može
		// pozivati preko interfacea, pa je ne proglašavamo mrtvom.
		ast.Inspect(file, func(n ast.Node) bool {
			if it, ok := n.(*ast.InterfaceType); ok && it.Methods != nil {
				for _, m := range it.Methods.List {
					for _, nm := range m.Names {
						info.ifaceSet[nm.Name] = true
					}
				}
			}
			return true
		})

		for _, decl := range file.Decls {
			fd, ok := decl.(*ast.FuncDecl)
			if !ok {
				// var/const/type deklaracije: sva imena u njima su korištenja
				ast.Inspect(decl, func(n ast.Node) bool {
					if id, ok := n.(*ast.Ident); ok {
						info.uses[id.Name]++
					}
					return true
				})
				continue
			}
			fi := goFuncInfo{
				Name:     fd.Name.Name,
				Display:  fd.Name.Name,
				File:     rel,
				Line:     fset.Position(fd.Pos()).Line,
				Exported: fd.Name.IsExported(),
				IsMethod: fd.Recv != nil,
			}
			if fd.Recv != nil && len(fd.Recv.List) > 0 {
				fi.Display = receiverTypeName(fd.Recv.List[0].Type) + "." + fd.Name.Name
			}
			// direktive tipa //go:linkname ili //export znače da funkciju
			// poziva netko izvana — preskoči
			special := false
			if fd.Doc != nil {
				for _, c := range fd.Doc.List {
					if strings.HasPrefix(c.Text, "//go:") || strings.HasPrefix(c.Text, "//export ") {
						special = true
					}
				}
			}
			if !special {
				info.funcs = append(info.funcs, fi)
			}
			// Korištenja unutar tijela funkcije, ali NE vlastito ime (rekurzija
			// ne znači da funkciju netko drugi poziva).
			if fd.Type != nil {
				ast.Inspect(fd.Type, func(n ast.Node) bool {
					if id, ok := n.(*ast.Ident); ok {
						info.uses[id.Name]++
					}
					return true
				})
			}
			if fd.Body != nil {
				ast.Inspect(fd.Body, func(n ast.Node) bool {
					if id, ok := n.(*ast.Ident); ok && id.Name != fd.Name.Name {
						info.uses[id.Name]++
					}
					return true
				})
			}
		}
		return nil
	})
	for d := range mainDirSet {
		info.mainDirs = append(info.mainDirs, d)
	}
	sort.Strings(info.mainDirs)
	return info, err
}

func receiverTypeName(e ast.Expr) string {
	switch t := e.(type) {
	case *ast.StarExpr:
		return receiverTypeName(t.X)
	case *ast.Ident:
		return t.Name
	case *ast.IndexExpr: // generički tip T[K]
		return receiverTypeName(t.X)
	case *ast.IndexListExpr: // generički tip T[K, V]
		return receiverTypeName(t.X)
	}
	return "?"
}

// findUnusedFuncs vraća funkcije koje se nigdje u (ne-testnom) kodu ne pozivaju.
// Ako modul nema nijedan main paket (biblioteka), izvezene (Velikim slovom)
// funkcije su javni API i ne gledamo ih — samo neizvezene.
func findUnusedFuncs(info goSourceInfo) []goFuncInfo {
	isProgram := len(info.mainDirs) > 0
	var unused []goFuncInfo
	for _, f := range info.funcs {
		switch {
		case f.Name == "main" || f.Name == "init" || f.Name == "_":
			continue
		case !isProgram && f.Exported:
			continue
		case f.IsMethod && (wellKnownMethods[f.Name] || info.ifaceSet[f.Name]):
			continue
		}
		if info.uses[f.Name] > 0 {
			continue
		}
		unused = append(unused, f)
	}
	sort.Slice(unused, func(i, j int) bool {
		if unused[i].File != unused[j].File {
			return unused[i].File < unused[j].File
		}
		return unused[i].Line < unused[j].Line
	})
	return unused
}

// checkUnusedFuncsStep je verifikacijski korak "svaka funkcija ima dio koji
// je izvršava". Neuspjeh šalje modelu popis funkcija u krug popravka.
func checkUnusedFuncsStep(root, prefix string, info goSourceInfo) verifyStepResult {
	label := prefix + "nekorištene funkcije"
	unused := findUnusedFuncs(info)
	if len(unused) == 0 {
		return verifyStepResult{Passed: true, Output: fmt.Sprintf("--- %s (OK) ---\nSvaka funkcija ima kod koji je poziva.", label)}
	}
	var b strings.Builder
	fmt.Fprintf(&b, "--- %s (FAIL) ---\n", label)
	b.WriteString("Ove funkcije su napisane, ali ih NIŠTA u programu ne poziva (mrtav kod):\n")
	for _, f := range unused {
		fmt.Fprintf(&b, "  - %s (%s:%d)\n", f.Display, f.File, f.Line)
	}
	b.WriteString("Za svaku: ili je poveži tamo gdje treba biti korištena (npr. pozovi je iz naredbe/handlera kojem pripada), ili je obriši ako nije potrebna. Testovi se ne računaju kao korištenje.")
	return verifyStepResult{Passed: false, Output: b.String()}
}

// smokeEnv vraća okruženje za pokretanje programa koji je napisao model —
// bez API ključeva orchestratora (program ih ne treba za --help).
func smokeEnv() []string {
	var env []string
	for _, kv := range os.Environ() {
		k := kv
		if i := strings.IndexByte(kv, '='); i >= 0 {
			k = kv[:i]
		}
		if strings.Contains(strings.ToUpper(k), "KEY") || strings.Contains(strings.ToUpper(k), "TOKEN") || strings.Contains(strings.ToUpper(k), "SECRET") {
			continue
		}
		env = append(env, kv)
	}
	return env
}

// looksLikeCrash prepoznaje pad Go programa u izlazu.
func looksLikeCrash(out string) bool {
	return strings.Contains(out, "panic:") || strings.Contains(out, "fatal error:") ||
		strings.Contains(out, "[signal SIG")
}

// runSmokeStep izgradi jedan main paket u privremenu mapu (IZVAN project/,
// pa nikakva binarka ne ostaje u isporuci) i pokrene ga s --help.
//   - pad / panic  -> FAIL
//   - bilo koji izlazni kod bez pada (i 0 i npr. 2 od flag paketa) -> OK
//   - radi dulje od smokeRunTimeout (npr. server) -> OK, ugasimo ga
func runSmokeStep(root, prefix, relDir string) verifyStepResult {
	pkg := "./" + relDir
	if relDir == "." {
		pkg = "."
	}
	label := prefix + "pokretanje " + pkg + " --help"

	tmp, err := os.MkdirTemp("", "orch-smoke-")
	if err != nil {
		return verifyStepResult{Passed: true, Soft: true, Output: fmt.Sprintf("--- %s (PRESKOČENO) ---\nNe mogu stvoriti privremenu mapu: %v", label, err)}
	}
	defer os.RemoveAll(tmp)
	bin := filepath.Join(tmp, "program")

	bctx, bcancel := context.WithTimeout(context.Background(), verificationStepTimeout)
	defer bcancel()
	build := exec.CommandContext(bctx, "go", "build", "-o", bin, pkg)
	build.Dir = root
	if out, err := build.CombinedOutput(); err != nil {
		// Greška builda je već prijavljena u "go build ./..." koraku.
		return verifyStepResult{Passed: true, Soft: true, Output: fmt.Sprintf("--- %s (PRESKOČENO) ---\nProgram se ne može izgraditi (vidi go build iznad):\n%s", label, truncateCommandOutput(strings.TrimSpace(string(out)), 15, 5))}
	}

	runDir := filepath.Join(tmp, "run") // prazna mapa: --help ne smije ništa pisati po project/
	_ = os.Mkdir(runDir, 0o755)
	ctx, cancel := context.WithTimeout(context.Background(), smokeRunTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, "--help")
	cmd.Dir = runDir
	// Ako program ignorira --help i pokrene server, neka (gdje čita env)
	// sluša na slučajnom slobodnom portu samo na localhostu, da ne dira
	// druge servise na serveru.
	cmd.Env = append(smokeEnv(), "PORT=0", "HTTP_PORT=0", "ADDR=127.0.0.1:0", "LISTEN_ADDR=127.0.0.1:0", "HTTP_ADDR=127.0.0.1:0", "HOST=127.0.0.1")
	cmd.WaitDelay = 2 * time.Second
	out, runErr := cmd.CombinedOutput()
	text := truncateCommandOutput(strings.TrimSpace(string(out)), 25, 10)

	if ctx.Err() == context.DeadlineExceeded {
		return verifyStepResult{Passed: true, Output: fmt.Sprintf("--- %s (OK) ---\nProgram je radio dulje od %s (vjerojatno server ili čeka ulaz) i bez pada — prihvaćeno, ugašen.\n%s", label, smokeRunTimeout, text)}
	}
	if looksLikeCrash(string(out)) {
		return verifyStepResult{Passed: false, Output: fmt.Sprintf("--- %s (FAIL) ---\nProgram se SRUŠIO pri pokretanju s --help. Popravi uzrok pada:\n%s", label, text)}
	}
	var exitErr *exec.ExitError
	if errors.As(runErr, &exitErr) && !exitErr.Exited() {
		return verifyStepResult{Passed: false, Output: fmt.Sprintf("--- %s (FAIL) ---\nProgram je prekinut signalom (%v) — vjerojatno pad.\n%s", label, runErr, text)}
	}
	if runErr != nil && exitErr == nil {
		return verifyStepResult{Passed: false, Output: fmt.Sprintf("--- %s (FAIL) ---\nProgram se ne može pokrenuti: %v", label, runErr)}
	}
	note := ""
	if exitErr != nil {
		note = fmt.Sprintf("(izlazni kod %d, ali bez pada — prihvaćeno)\n", exitErr.ExitCode())
	}
	return verifyStepResult{Passed: true, Output: fmt.Sprintf("--- %s (OK) ---\n%s%s", label, note, text)}
}

// ─── Provjera putanja iz dokumentacije ─────────────────────────────────────

var (
	inlineCodeRe = regexp.MustCompile("`([^`\\n]+)`")
	fenceRe      = regexp.MustCompile("(?s)```[^\\n]*\\n(.*?)```")
	pathTokenRe  = regexp.MustCompile(`^(\./)?[A-Za-z0-9_\-][A-Za-z0-9_.\-]*(/[A-Za-z0-9_.\-]+)*/?$`)
	// ekstenzije datoteka koje ima smisla tražiti kad u imenu nema "/"
	docFileExts = map[string]bool{
		".go": true, ".mod": true, ".sum": true, ".yaml": true, ".yml": true, ".json": true, ".toml": true,
		".md": true, ".example": true, ".sample": true, ".sql": true, ".ts": true, ".tsx": true, ".js": true,
		".mjs": true, ".sh": true, ".txt": true, ".ini": true, ".conf": true, ".proto": true, ".css": true, ".html": true,
	}
	// mape u koje se tipično GRADI (ne moraju postojati u izvornom kodu)
	buildOutputDirs = map[string]bool{"bin": true, "dist": true, "build": true, "out": true, "tmp": true, "node_modules": true, ".next": true}
)

// docPathCandidates iz markdown teksta izvlači stvari koje izgledaju kao
// relativne putanje unutar projekta. Namjerno je blago:
//   - iz `inline koda` uzima samo cijeli izraz koji je jedna putanja
//     (npr. `config.yaml.example`, `internal/config`, `cmd/app/main.go`),
//   - iz ```blokova``` uzima samo riječi s "/" (npr. ./cmd/app),
//   - preskače URL-ove, domene (github.com/...), apsolutne putanje, ~,
//     "./..." uzorke, opcije (-x) i sve s <>{}*$.
func docPathCandidates(md string) []string {
	seen := map[string]bool{}
	var out []string
	add := func(tok string, needSlash bool) {
		tok = strings.Trim(tok, `"'(),:;`)
		if tok == "" || seen[tok] || !pathTokenRe.MatchString(tok) {
			return
		}
		if strings.Contains(tok, "...") || strings.HasPrefix(tok, "-") {
			return
		}
		clean := strings.TrimPrefix(tok, "./")
		clean = strings.TrimSuffix(clean, "/")
		if clean == "" || clean == "." {
			return
		}
		parts := strings.Split(clean, "/")
		hasSlash := len(parts) > 1
		if needSlash && !hasSlash {
			return
		}
		if hasSlash {
			// github.com/x/y, golang.org/x/... = import putanja, ne datoteka
			if !strings.HasPrefix(tok, "./") && strings.Contains(parts[0], ".") {
				return
			}
			if buildOutputDirs[parts[0]] {
				return
			}
		} else {
			ext := strings.ToLower(filepath.Ext(clean))
			if !docFileExts[ext] {
				return
			}
		}
		seen[tok] = true
		out = append(out, tok)
	}

	// blokovi koda prvo (pa ih maknemo da ih inline regex ne hvata)
	for _, m := range fenceRe.FindAllStringSubmatch(md, -1) {
		for _, w := range strings.Fields(m[1]) {
			add(w, true)
		}
	}
	rest := fenceRe.ReplaceAllString(md, "")
	for _, m := range inlineCodeRe.FindAllStringSubmatch(rest, -1) {
		add(strings.TrimSpace(m[1]), false)
	}
	return out
}

// docPathExists provjerava postoji li putanja relativno na mapu .md datoteke,
// na project/ ili na neki od modula. Datoteka koju korisnik tek treba stvoriti
// (npr. config.yaml) prolazi ako postoji predložak (config.yaml.example...).
// Golo ime datoteke (npr. main.go) prolazi ako ta datoteka postoji BILO GDJE
// u projektu. Izraz s "/" bez ekstenzije čija prva mapa ne postoji (npr.
// "provider/model", "ls/cat/grep") je vjerojatno običan tekst, ne putanja.
func docPathExists(tok string, bases []string, allNames map[string]bool) bool {
	clean := strings.TrimSuffix(strings.TrimPrefix(tok, "./"), "/")
	parts := strings.Split(clean, "/")
	if len(parts) == 1 {
		for _, suf := range []string{"", ".example", ".sample", ".dist", ".template", ".tmpl"} {
			if allNames[clean+suf] {
				return true
			}
		}
	} else if !strings.HasPrefix(tok, "./") && !docFileExts[strings.ToLower(filepath.Ext(clean))] {
		firstExists := false
		for _, base := range bases {
			if st, err := os.Stat(filepath.Join(base, parts[0])); err == nil && st.IsDir() {
				firstExists = true
				break
			}
		}
		if !firstExists {
			return true // ne izgleda kao putanja ovog projekta — ne prijavljuj
		}
	}
	for _, base := range bases {
		p := filepath.Join(base, filepath.FromSlash(clean))
		if _, err := os.Stat(p); err == nil {
			return true
		}
		for _, suf := range []string{".example", ".sample", ".dist", ".template", ".tmpl"} {
			if _, err := os.Stat(p + suf); err == nil {
				return true
			}
		}
		// "cmd/app" kad postoji "cmd/app.go" ili obrnuto — budi blag
		if _, err := os.Stat(p + ".go"); err == nil {
			return true
		}
	}
	return false
}

// checkDocPathsStep: sve putanje koje README i ostali .md opisi u project/
// spominju moraju stvarno postojati.
func checkDocPathsStep(projectDir string, roots []string) verifyStepResult {
	const label = "putanje iz dokumentacije (README i .md)"
	rootDepth := strings.Count(filepath.Clean(projectDir), string(os.PathSeparator))
	type missing struct{ doc, path string }
	var missingList []missing
	var runtimeList []missing // datoteke koje program sam stvara (samo upozorenje)
	checked := 0
	// sva imena datoteka i mapa u projektu (za gola imena poput main.go)
	allNames := map[string]bool{}
	_ = filepath.WalkDir(projectDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() && path != projectDir && skipDirName(d.Name()) {
			return filepath.SkipDir
		}
		allNames[d.Name()] = true
		return nil
	})
	_ = filepath.WalkDir(projectDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			if path != projectDir {
				depth := strings.Count(filepath.Clean(path), string(os.PathSeparator)) - rootDepth
				if skipDirName(d.Name()) || strings.HasPrefix(d.Name(), ".") || depth > docScanMaxDepth {
					return filepath.SkipDir
				}
			}
			return nil
		}
		if !strings.EqualFold(filepath.Ext(path), ".md") {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return nil
		}
		bases := append([]string{filepath.Dir(path), projectDir}, roots...)
		relDoc, _ := filepath.Rel(projectDir, path)
		for _, tok := range docPathCandidates(string(data)) {
			checked++
			if !docPathExists(tok, bases, allNames) {
				m := missing{filepath.ToSlash(relDoc), tok}
				if createdAtRuntime(string(data), tok) {
					runtimeList = append(runtimeList, m)
				} else {
					missingList = append(missingList, m)
				}
			}
		}
		return nil
	})
	var b strings.Builder
	if len(missingList) == 0 {
		fmt.Fprintf(&b, "--- %s (OK) ---\nProvjereno putanja: %d, sve postoje.", label, checked)
	} else {
		fmt.Fprintf(&b, "--- %s (FAIL) ---\nDokumentacija spominje datoteke/mape koje NE postoje u project/:\n", label)
		for _, m := range missingList {
			fmt.Fprintf(&b, "  - %s (spominje %s)\n", m.path, m.doc)
		}
		b.WriteString("Za svaku: ili stvori tu datoteku/mapu (ako je stvarno dio projekta), ili ispravi dokumentaciju da piše pravu putanju.")
	}
	for _, m := range runtimeList {
		fmt.Fprintf(&b, "\nUPOZORENJE (ne ruši provjeru): %s ne postoji, ali %s kaže da je program stvara sam ili je to podatkovna datoteka — u redu.", m.path, m.doc)
	}
	return verifyStepResult{Passed: len(missingList) == 0, Output: b.String()}
}

// extraGoChecks pokreće provjeru pokretanja programa i nekorištenih funkcija
// za jedan Go modul.
func extraGoChecks(root, prefix string) []verifyStepResult {
	info, err := collectGoSource(root)
	if err != nil {
		return []verifyStepResult{{Passed: true, Soft: true, Output: fmt.Sprintf("--- %sanaliza Go koda (PRESKOČENO) ---\n%v", prefix, err)}}
	}
	var results []verifyStepResult
	dirs := info.mainDirs
	if len(dirs) > smokeMaxPrograms {
		dirs = dirs[:smokeMaxPrograms]
	}
	for _, d := range dirs {
		results = append(results, runSmokeStep(root, prefix, d))
	}
	results = append(results, checkUnusedFuncsStep(root, prefix, info))
	return results
}

// addStepsLeftNote dopisuje na zadnji rezultat alata koliko koraka je ostalo,
// da model zna kad smije (ne smije) mijenjati strukturu projekta i da uvijek
// čuva rezervu od stepsSafetyReserve koraka za ispravak grešaka.
const stepsSafetyReserve = 3

func addStepsLeftNote(messages []ChatMessage, step, max, warnAt int) {
	if len(messages) == 0 {
		return
	}
	last := &messages[len(messages)-1]
	if last.Role != "tool" || last.Content == nil {
		return
	}
	left := max - step
	note := fmt.Sprintf("\n\n[preostalo koraka: %d od %d]", left, max)
	if left <= warnAt {
		note += " FAZA ZAVRŠETKA: ne mijenjaj strukturu, ne dodaj ništa novo, samo dovrši ono što je potrebno za rad i popravi greške."
	}
	last.Content = strPtr(*last.Content + note)
}

// finishWarningText je jasno upozorenje koje model dobije kad se bliži kraj
// koraka (glavni agent kad ostane finishWarningSteps, podagent kad ostane
// workerFinishWarningSteps). workLeft = koraci do prisilne završne provjere.
func finishWarningText(left, workLeft int) string {
	if workLeft < 1 {
		workLeft = 1
	}
	return fmt.Sprintf(`UPOZORENJE O KORACIMA: preostalo je još %d koraka, a za stvarni rad otprilike %d (ostatak je rezerva za završnu provjeru i ispravak grešaka).
1. ODMAH procijeni koliko ti koraka treba da projekt bude gotov i radi.
2. Ako ti treba više nego što imaš, HITNO promijeni pristup: nađi jednostavnije rješenje koje stane u preostale korake - ali NE mijenjaj smisao zadatka ni funkcionalnost potrebnu za rad (npr. spoji datoteke, izbaci nebitne dodatke, pojednostavi implementaciju, ali zadrži sve što korisnik treba).
3. Od sada ne dodaj ništa novo što nije neophodno, i ne mijenjaj strukturu projekta.
U jednoj rečenici napiši svoju procjenu i plan, pa nastavi raditi.`, left, workLeft)
}

// autoGofmtStep: orchestrator SAM formatira Go kod (gofmt -w) umjesto da
// model troši korake na razmake ili zadnji prazan red u datoteci. Prije je
// "gofmt -l" ispisivao datoteke, a korak je svejedno pisao (OK) jer gofmt
// vraća izlazni kod 0 — model je to vidio i trošio korake na popravak.
func autoGofmtStep(root, prefix string) verifyStepResult {
	label := prefix + "gofmt"
	ctx, cancel := context.WithTimeout(context.Background(), verificationStepTimeout)
	defer cancel()
	list := exec.CommandContext(ctx, "gofmt", "-l", ".")
	list.Dir = root
	out, err := list.CombinedOutput()
	files := strings.Fields(strings.TrimSpace(string(out)))
	if err != nil {
		// sintaksna greška — go build je već prijavljuje, ovdje samo bilježimo
		return verifyStepResult{Passed: true, Soft: true, Output: fmt.Sprintf("--- %s (PRESKOČENO) ---\n%s", label, truncateCommandOutput(strings.TrimSpace(string(out)), 10, 3))}
	}
	if len(files) == 0 {
		return verifyStepResult{Passed: true, Soft: true, Output: fmt.Sprintf("--- %s (OK) ---", label)}
	}
	fix := exec.CommandContext(ctx, "gofmt", append([]string{"-w"}, files...)...)
	fix.Dir = root
	if out, err := fix.CombinedOutput(); err != nil {
		return verifyStepResult{Passed: true, Soft: true, Output: fmt.Sprintf("--- %s (UPOZORENJE) ---\nAutomatsko formatiranje nije uspjelo: %s", label, strings.TrimSpace(string(out)))}
	}
	return verifyStepResult{Passed: true, Soft: true, Output: fmt.Sprintf("--- %s (OK) ---\nOrchestrator je sam formatirao: %s (ne trebaš ništa raditi)", label, strings.Join(files, ", "))}
}

// runtimeHintRe: riječi koje znače da datoteku stvara program pri radu.
var runtimeHintRe = regexp.MustCompile(`(?i)automatsk|stvara se|stvorit će se|stvori se|kreira se|kreirat će|generira se|nastaje|pri (prvom )?pokretanju|u radnom direktoriju|auto-?created|automatically|at runtime|on (first )?(run|start)|will be created|is created|gets created|generated`)

// runtimeDataExts: podatkovne datoteke koje program obično stvara sam.
var runtimeDataExts = map[string]bool{".db": true, ".sqlite": true, ".sqlite3": true, ".log": true, ".pid": true, ".lock": true}

// createdAtRuntime: je li nepostojeća datoteka iz dokumentacije nešto što
// program stvara sam (npr. "tasks.json stvara se automatski"). Gleda redak u
// kojem se putanja spominje i redak iza njega.
func createdAtRuntime(md, tok string) bool {
	if runtimeDataExts[strings.ToLower(filepath.Ext(tok))] {
		return true
	}
	lines := strings.Split(md, "\n")
	for i, line := range lines {
		if !strings.Contains(line, tok) {
			continue
		}
		ctx := line
		if i+1 < len(lines) {
			ctx += " " + lines[i+1]
		}
		if runtimeHintRe.MatchString(ctx) {
			return true
		}
	}
	return false
}
