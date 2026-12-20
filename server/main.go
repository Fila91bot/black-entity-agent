package main

import (
	"agent-orchestrator/internal/runstate"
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
	glmFreeModel:                         true,
	"nvidia/nemotron-3.5-lightning:free": true,
	"deepseek/deepseek-v4.1-flash-1017":  true,
	"deepseek/deepseek-v4.1-flash-1214":  true,
	defaultModel:                         true,
	"meta/muse-glimmer-1.5":              true,
	"anthropic/claude-sonnet-5.5":        true,
	"anthropic/claude-opus-5.5":          true,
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

// Workeri koriste zaseban model.
const glmFreeModel = "z-ai/glm-5.3:free"
const workerFallback = "openrouter/free"

func modelForRole(role string) string {
	if modelName == glmFreeModel {
		return glmFreeModel
	}
	if modelName == "deepseek/deepseek-v4.1-flash-1017" || modelName == "deepseek/deepseek-v4.1-flash-1214" {
		return "openai/gpt-oss-120b"
	}
	return "deepseek/deepseek-v4.1-flash-1017"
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
	ReasoningDetails json.RawMessage `json:"reasoning_details,omitempty"`
	Reasoning        string          `json:"reasoning,omitempty"`
	Role             string          `json:"role"`
	Content          *string         `json:"content"`
	ToolCallID       string          `json:"tool_call_id,omitempty"`
	ToolCalls        []ToolCall      `json:"tool_calls,omitempty"`
}

func strPtr(s string) *string { return &s }

type ChatRequest struct {
	Model               string         `json:"model"`
	Messages            []ChatMessage  `json:"messages"`
	Tools               []ToolDef      `json:"tools,omitempty"`
	MaxCompletionTokens int            `json:"max_completion_tokens"`
	Temperature         *float64       `json:"temperature,omitempty"`
	TopP                *float64       `json:"top_p,omitempty"`
	Reasoning           map[string]any `json:"reasoning,omitempty"`
	Provider            map[string]any `json:"provider,omitempty"`
}

type ChatResponse struct {
	Provider string `json:"provider"`
	Usage    struct {
		PromptTokens      *int `json:"prompt_tokens"`
		CompletionTokens  *int `json:"completion_tokens"`
		CompletionDetails struct {
			ReasoningTokens *int `json:"reasoning_tokens"`
		} `json:"completion_tokens_details"`
	} `json:"usage"`
	Choices []struct {
		FinishReason string `json:"finish_reason"`
		Message      struct {
			ReasoningDetails json.RawMessage `json:"reasoning_details,omitempty"`
			Reasoning        string          `json:"reasoning,omitempty"`
			Role             string          `json:"role"`
			Content          string          `json:"content"`
			ToolCalls        []ToolCall      `json:"tool_calls"`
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
	ID              string     `json:"id"`
	ParentID        string     `json:"parent_id,omitempty"`
	Status          TaskStatus `json:"status"`
	Role            string     `json:"role"`
	Goal            string     `json:"goal"`
	Reason          string     `json:"reason,omitempty"`
	Scope           []string   `json:"scope,omitempty"`
	AllowedCommands []string   `json:"allowed_commands"`
	WorkingDir      string     `json:"working_dir"`
	ContextRefs     []string   `json:"context_refs,omitempty"`
	Dependencies    []string   `json:"dependencies,omitempty"`
	Acceptance      []string   `json:"acceptance,omitempty"`
	Owner           string     `json:"owner,omitempty"`
	Attempt         int        `json:"attempt"`
	Result          string     `json:"result,omitempty"`
	CreatedAt       time.Time  `json:"created_at"`
	UpdatedAt       time.Time  `json:"updated_at"`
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
	ID              string   `json:"id"`
	ParentID        string   `json:"parent_id,omitempty"`
	Role            string   `json:"role"`
	Goal            string   `json:"goal"`
	Reason          string   `json:"reason,omitempty"`
	Scope           []string `json:"scope,omitempty"`
	AllowedCommands []string `json:"allowed_commands"`
	WorkingDir      string   `json:"working_dir"`
	ContextRefs     []string `json:"context_refs,omitempty"`
	Dependencies    []string `json:"dependencies,omitempty"`
	Acceptance      []string `json:"acceptance,omitempty"`
	Owner           string   `json:"owner,omitempty"`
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
		return commandBoard() + "\n\n" + taskSummary(tasks), true

	case "create_task":
		var args createTaskArgs
		if err := json.Unmarshal([]byte(rawArgs), &args); err != nil {
			return "Greška parsiranja argumenata alata: " + err.Error(), true
		}
		if strings.TrimSpace(args.ID) == "" || strings.TrimSpace(args.Role) == "" || strings.TrimSpace(args.Goal) == "" || len(args.Scope) == 0 || len(args.Acceptance) == 0 || len(args.AllowedCommands) == 0 || strings.TrimSpace(args.WorkingDir) == "" {
			return "Greška: id, role, goal, scope, allowed_commands, working_dir i acceptance su obavezni.", true
		}
		for _, command := range args.AllowedCommands {
			fields := strings.Fields(command)
			if len(fields) == 0 || !isCommandAllowed(executeCommandArgs{Program: fields[0], Args: fields[1:]}) {
				return "Greška: nedopuštena naredba: " + command, true
			}
		}
		if _, err := safeWorkspacePath(args.WorkingDir); err != nil && args.WorkingDir != "." {
			return "Greška: neispravan working_dir: " + err.Error(), true
		}
		for _, path := range args.Scope {
			if _, err := safeWorkspacePath(path); err != nil && path != "." {
				return "Greška: neispravan scope: " + err.Error(), true
			}
		}
		if _, err := findTask(tasks, args.ID); err == nil {
			return "Greška: zadatak " + args.ID + " već postoji.", true
		}
		now := time.Now().UTC()
		tasks = append(tasks, Task{
			ID: args.ID, ParentID: args.ParentID, Status: TaskStatusReady,
			Role: args.Role, Goal: args.Goal, Reason: args.Reason,
			Scope: args.Scope, AllowedCommands: args.AllowedCommands, WorkingDir: args.WorkingDir, ContextRefs: args.ContextRefs,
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
		return "", fmt.Errorf("putanja izlazi iz workspacea: %s", relPath)
	}
	return targetAbs, nil
}

const maxListFilesItems = 300

func listWorkspaceTree() (string, error) {
	baseAbs, err := filepath.Abs(workspaceDir)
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
			if skipDirName(d.Name()) && d.Name() != ".skills" && d.Name() != ".orchestrator" {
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
		return "(workspace je prazan)", nil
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

// resolveWorkingDir validira working_dir za execute_command. Prazno ili "."
// znači korijen workspacea; svaka druga vrijednost mora biti postojeća mapa
// unutar workspacea (ista sigurnosna logika kao safeWorkspacePath, ali ovdje
// je dozvoljen i sam korijen, i cilj mora biti mapa koja već postoji).
func resolveWorkingDir(relPath string) (string, error) {
	baseAbs, err := filepath.Abs(workspaceDir)
	if err != nil {
		return "", err
	}
	if resolved, err := filepath.EvalSymlinks(baseAbs); err == nil {
		baseAbs = resolved
	}

	cleaned := filepath.Clean(relPath)
	if cleaned == "" || cleaned == "." {
		return baseAbs, nil
	}
	if filepath.IsAbs(cleaned) {
		return "", fmt.Errorf("apsolutne putanje nisu dozvoljene: %s", relPath)
	}
	for _, part := range strings.Split(filepath.ToSlash(cleaned), "/") {
		if part == ".." {
			return "", fmt.Errorf("putanja izlazi iz workspacea: %s", relPath)
		}
	}

	targetAbs := filepath.Join(baseAbs, cleaned)
	resolved, err := evalPathWithMissing(targetAbs)
	if err != nil {
		return "", fmt.Errorf("greška putanje: %v", err)
	}
	targetAbs = resolved

	if targetAbs != baseAbs && !strings.HasPrefix(targetAbs, baseAbs+string(os.PathSeparator)) {
		return "", fmt.Errorf("putanja izlazi iz workspacea: %s", relPath)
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
	return strings.TrimSpace(pkg.Scripts[script]) != ""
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
	if !passed && err != nil {
		out = append([]byte(err.Error()+"\n"), out...)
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
		// Oba Go testa moraju se izvršiti i provjeriti implementaciju.
		results = append(results, requiredGoTests(root, p))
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
		if !nodeScriptExists(root, "test") {
			results = append(results, verifyStepResult{Output: "FAIL: nedostaje npm test script"})
		}
		if nodeScriptExists(root, "test") {
			results = append(
				results,
				runVerificationStep(root, p+"npm test", "npm", false, "test"),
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
		if !r.Passed {
			report.WriteString("[LIBRARY_INELIGIBLE]\n")
		}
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
	switch args.Program {
	case "go":
		if len(args.Args) == 0 {
			return false
		}
		if args.Args[0] == "mod" {
			if len(args.Args) < 2 || !commandMember(goModCommands, args.Args[1]) {
				return false
			}
		} else if !commandMember(goCommands, args.Args[0]) {
			return false
		}
		for _, arg := range args.Args[1:] {
			if isBlockedGoFlag(arg) {
				return false
			}
		}
	case "gofmt":
		for _, arg := range args.Args {
			if !commandMember(gofmtCommands, arg) {
				return false
			}
		}
	case "npm":
		if len(args.Args) == 0 {
			return false
		}
		if !commandMember(npmCommands, args.Args[0]) {
			return false
		}
		for _, arg := range args.Args[1:] {
			if isBlockedNpmFlag(arg) {
				return false
			}
		}
	case "npx":
		if len(args.Args) == 0 {
			return false
		}
		if !commandMember(npxCommands, args.Args[0]) {
			return false
		}
	case "mkdir":
		if len(args.Args) == 0 {
			return false
		}
		for _, arg := range args.Args {
			if strings.HasPrefix(arg, "-") && arg != "-p" {
				return false
			}
		}
	default:
		if commandMember(simpleCommands, args.Program) {
			break
		}
		// Agent zna sam izgraditi vlastiti CLI (go build -o X) ali ga prije
		// ovoga nikad nije mogao i POKRENUTI - "provjera" je bila samo
		// uspješan build, ne stvarno izvršavanje. Dopuštamo TOČNO jedan
		// siguran smoke-test poziv vlastitog binary-ja: samo
		// --help/-h/--version/-v, ništa drugo (ni prazno, ni bilo koji drugi
		// argument) - dovoljno da se vidi starta li program uopće i ne
		// panic-a odmah, a nedovoljno da stvarno nešto obriše/promijeni.
		if !isSelfBuiltBinaryProgram(args.Program) {
			return false
		}
		if len(args.Args) != 1 {
			return false
		}
		if !commandMember(binaryHelpCommands, args.Args[0]) {
			return false
		}
	}

	for _, arg := range args.Args {
		if strings.ContainsAny(arg, ";&|`$><\n\r") {
			return false
		}
		if filepath.IsAbs(arg) {
			return false
		}
		for _, part := range strings.Split(filepath.ToSlash(arg), "/") {
			if part == ".." {
				return false
			}
		}
		if args.Program == "find" {
			switch arg {
			case "-delete", "-exec", "-execdir", "-ok", "-okdir", "-fprint", "-fprintf", "-fprint0", "-fls", "-L", "-H", "-follow":
				return false
			}
		}
	}
	return true
}

func runCommandTool(rawArgs string) string {
	var args executeCommandArgs
	if err := json.Unmarshal([]byte(rawArgs), &args); err != nil {
		return "Greška parsiranja argumenata alata: " + err.Error()
	}
	if !isCommandAllowed(args) {
		return fmt.Sprintf("Greška: naredba nije dozvoljena (%s %s); koristi dopušteni program i argumente kao odvojena polja.", args.Program, strings.Join(args.Args, " "))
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
		baseAbs, err := filepath.Abs(workspaceDir)
		if err != nil {
			return "Greška workspacea: " + err.Error()
		}
		if resolved, err := filepath.EvalSymlinks(baseAbs); err == nil {
			baseAbs = resolved
		}
		abs := filepath.Join(workAbs, filepath.Clean(program))
		if resolved, err := filepath.EvalSymlinks(abs); err == nil {
			abs = resolved
		}
		if abs != baseAbs && !strings.HasPrefix(abs, baseAbs+string(os.PathSeparator)) {
			return "Greška: putanja programa izlazi iz workspacea."
		}
		info, err := os.Stat(abs)
		if err != nil {
			return "Greška: program ne postoji (" + err.Error() + ")."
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

func listSkills() (string, error) {
	root, err := safeWorkspacePath(".skills")
	if err != nil {
		return "", err
	}
	entries, err := os.ReadDir(root)
	if os.IsNotExist(err) {
		return "(nema instaliranih skillova; očekivani format je .skills/<ime>/SKILL.md)", nil
	}
	if err != nil {
		return "", err
	}
	var lines []string
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		skillPath := filepath.Join(root, entry.Name(), "SKILL.md")
		data, err := os.ReadFile(skillPath)
		if err != nil {
			continue
		}
		desc := extractDescription(string(data))
		if desc != "" {
			lines = append(lines, entry.Name()+" — "+desc)
		} else {
			lines = append(lines, entry.Name())
		}
	}
	sort.Strings(lines)
	if len(lines) == 0 {
		return "(nema instaliranih skillova; očekivani format je .skills/<ime>/SKILL.md)", nil
	}
	return strings.Join(lines, "\n"), nil
}

func extractDescription(content string) string {
	lines := strings.Split(content, "\n")
	if len(lines) == 0 || strings.TrimSpace(lines[0]) != "---" {
		return ""
	}
	var desc strings.Builder
	inDesc := false
	for i := 1; i < len(lines); i++ {
		line := lines[i]
		trimmed := strings.TrimSpace(line)
		if trimmed == "---" {
			break
		}
		if strings.HasPrefix(trimmed, "description:") {
			desc.WriteString(strings.TrimSpace(strings.TrimPrefix(trimmed, "description:")))
			inDesc = true
			continue
		}
		if inDesc {
			if strings.HasPrefix(line, "  ") || strings.HasPrefix(line, "\t") {
				desc.WriteString(" " + trimmed)
			} else {
				inDesc = false
			}
		}
	}
	return strings.TrimSpace(desc.String())
}

func readSkill(name string) (string, error) {
	if name == "" || filepath.Base(name) != name || name == "." || name == ".." {
		return "", fmt.Errorf("neispravno ime skilla")
	}
	p, err := safeWorkspacePath(filepath.Join(".skills", name, "SKILL.md"))
	if err != nil {
		return "", err
	}
	data, err := os.ReadFile(p)
	if err != nil {
		return "", err
	}
	return paginateContent(string(data), map[string]string{}, 400), nil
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
	if strings.HasPrefix(name, "library_") {
		return libraryTool(name, rawArgs, false)
	}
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

	case "list_skills":
		out, err := listSkills()
		if err != nil {
			return "Greška pri listanju skillova: " + err.Error()
		}
		return out

	case "read_skill":
		content, err := readSkill(args["name"])
		if err != nil {
			return "Greška čitanja skilla: " + err.Error()
		}
		return content

	case "list_files":
		out, err := listWorkspaceTree()
		if err != nil {
			return "Greška pri listanju: " + err.Error()
		}
		return out

	case "read_file":
		p, err := safeWorkspacePath(args["path"])
		if err != nil {
			return "Greška putanje: " + err.Error()
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return "Greška čitanja: " + err.Error()
		}
		return paginateContent(string(data), args, 500)

	case "write_file":
		p, err := safeWorkspacePath(args["path"])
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
		p, err := safeWorkspacePath(args["path"])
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
		p, err := safeWorkspacePath(args["path"])
		if err != nil {
			return "Greška putanje: " + err.Error()
		}
		oldText := args["old_text"]
		if oldText == "" {
			return "Greška: old_text ne može biti prazan."
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return "Greška čitanja: " + err.Error()
		}
		content := string(data)
		count := strings.Count(content, oldText)
		if count == 0 {
			return "Greška: old_text nije pronađen u " + args["path"]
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
		p, err := safeWorkspacePath(args["path"])
		if err != nil {
			return "Greška putanje: " + err.Error()
		}
		if err := os.Remove(p); err != nil {
			return "Greška brisanja: " + err.Error()
		}
		return "Obrisano " + args["path"]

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
				Description: "PLAN: dodaj zadatak s jedinstvenim ID-em, scopeom, allowed_commands, working_dir i kriterijima.  Ne kreiraj isti ID ponovno.",
				Parameters: map[string]any{
					"type": "object",
					"properties": map[string]any{
						"id":               map[string]any{"type": "string", "description": "Jedinstven ID zadatka"},
						"parent_id":        map[string]any{"type": "string", "description": "ID nadređenog zadatka"},
						"role":             map[string]any{"type": "string", "description": "Uloga koja obavlja zadatak: architect, coder, reviewer ili tester"},
						"goal":             map[string]any{"type": "string", "description": "Jedan konkretan i mjerljiv ishod"},
						"reason":           map[string]any{"type": "string", "description": "Zašto je zadatak potreban"},
						"scope":            map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "minItems": 1},
						"allowed_commands": map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "minItems": 1, "description": "Dopuštene naredbe iz whiteliste, npr. go test, go build, go vet"},
						"working_dir":      map[string]any{"type": "string", "description": "Radna mapa modula, npr. project"},
						"context_refs":     map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
						"dependencies":     map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
						"acceptance":       map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "minItems": 1},
						"owner":            map[string]any{"type": "string", "description": "Model ili agent koji je dodijeljen zadatku"},
					},
					"required": []string{"id", "role", "goal", "scope", "allowed_commands", "working_dir", "acceptance"},
				},
			},
		},
		{
			Type: "function",
			Function: ToolFunctionDef{
				Name:        "delegate_task",
				Description: "DELEGIRANJE: izvrši postojeći ready zadatak prema ID-u. Prvo pripremi modul i ovisnosti. Ovisnosti moraju biti dovršene. Ne kreiraj zadatak ponovno.",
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
				Description: "Ažurira postojeći zadatak prema ID-u. Status done koristi tek nakon provjerenog rezultata.",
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
				Description: "Prikazuje ID-eve i statuse zadataka. Koristi prije delegiranja ako status nije poznat.",
				Parameters: map[string]any{
					"type":       "object",
					"properties": map[string]any{},
				},
			},
		},
		{
			Type: "function",
			Function: ToolFunctionDef{
				Name:        "list_skills",
				Description: "Prikazuje dostupne skillove iz .skills/<ime>/SKILL.md unutar workspacea.",
				Parameters: map[string]any{
					"type":       "object",
					"properties": map[string]any{},
				},
			},
		},
		{
			Type: "function",
			Function: ToolFunctionDef{
				Name:        "read_skill",
				Description: "Učitava sadržaj odabranog workspace skilla.",
				Parameters: map[string]any{
					"type": "object",
					"properties": map[string]any{
						"name": map[string]any{"type": "string", "description": "Ime skill direktorija iz list_skills"},
					},
					"required": []string{"name"},
				},
			},
		},
		{
			Type: "function",
			Function: ToolFunctionDef{
				Name:        "list_files",
				Description: "Prikazuje stablo workspacea. Koristi kada stvarno stanje nije poznato; ne ponavljaj bez potrebe.",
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
				Description: "Čita sadržaj datoteke unutar ./workspace (najviše 500 redaka odjednom; za nastavak pošalji offset).",
				Parameters: map[string]any{
					"type": "object",
					"properties": map[string]any{
						"path":   map[string]any{"type": "string", "description": "Relativna putanja unutar ./workspace"},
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
				Description: "Piše cijelu datoteku i kreira roditeljske mape. Putanja projekta počinje s project/. Glavni agent: u fazi 2 piši samo project/README.md, ostale datoteke od faze 6. Podagent: piši unutar dodijeljenog scopea.",
				Parameters: map[string]any{
					"type": "object",
					"properties": map[string]any{
						"path":    map[string]any{"type": "string", "description": "Relativna putanja unutar ./workspace"},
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
				Description: "Dodaje tekst na kraj datoteke unutar ./workspace.",
				Parameters: map[string]any{
					"type": "object",
					"properties": map[string]any{
						"path":    map[string]any{"type": "string", "description": "Relativna putanja unutar ./workspace"},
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
				Description: "Zamjenjuje jedan jedinstveni postojeći blok teksta. Ako blok nije pronađen, pročitaj datoteku i ispravi old_text prije ponovnog pokušaja.",
				Parameters: map[string]any{
					"type": "object",
					"properties": map[string]any{
						"path":     map[string]any{"type": "string", "description": "Relativna putanja unutar ./workspace"},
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
				Description: "Briše datoteku unutar ./workspace.",
				Parameters: map[string]any{
					"type": "object",
					"properties": map[string]any{
						"path": map[string]any{"type": "string", "description": "Relativna putanja unutar ./workspace"},
					},
					"required": []string{"path"},
				},
			},
		},
		{
			Type: "function",
			Function: ToolFunctionDef{
				Name:        "execute_command",
				Description: "Izvršava jednu dopuštenu naredbu bez shell-a. Glavni agent od faze 6; podagent unutar zadatka. Go: test, build, vet, fmt, list, mod tidy/download/verify. gofmt: -l/-d i .; ne -w. npm: install, ci, run, run-script, test, list, ls, outdated, audit, view, --version. npx: next, tsc, jest, playwright, eslint, prettier, --version. Ostalo: mkdir (-p), ls, cat, grep, wc, find, echo. Vlastita binarka: relativna putanja, samo --help/-h/--version/-v. go run i shell nisu dopušteni. Funkcionalnost provjeri kroz go test. Za Go/Node koristi working_dir project ili stvarnu mapu modula. Primjer: program=go, args=[test, ./...], working_dir=project.",
				Parameters: map[string]any{
					"type": "object",
					"properties": map[string]any{
						"program":     map[string]any{"type": "string", "description": "Dopušteni program iz opisa alata ili relativna putanja vlastite binarke za help/version. Backend provjerava whitelist."},
						"args":        map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
						"working_dir": map[string]any{"type": "string", "description": "Relativna mapa unutar ./workspace u kojoj se naredba izvršava, npr. 'project'. Izostavi za korijen workspacea."},
					},
					"required": []string{"program", "args"},
				},
			},
		},
		{
			Type: "function",
			Function: ToolFunctionDef{
				Name:        "save_plan",
				Description: "PLAN: spremi kratak plan prema potvrđenom README-u i istraživanju. Kreiraj zadatke pa pozovi workflow_checkpoint. Ažuriraj plan kod opravdane promjene strukture.",
				Parameters: map[string]any{
					"type": "object",
					"properties": map[string]any{
						"plan": map[string]any{"type": "string", "description": "Kratki plan, najviše ~2000 znakova"},
					},
					"required": []string{"plan"},
				},
			},
		},
		{
			Type: "function",
			Function: ToolFunctionDef{
				Name:        "search_web",
				Description: "RESEARCH: provjeri nepoznate API-je, pakete i verzije prije implementacije. Koristi i kasnije kada treba riješiti konkretan tehnički problem.",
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
	for _, tool := range append(toolsSchema(), libraryTools()...) {
		switch tool.Function.Name {
		case "create_task", "update_task", "list_tasks", "delegate_task", "save_plan", "library_import":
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
	if strings.HasPrefix(name, "library_") {
		return libraryTool(name, rawArgs, true)
	}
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
		if p, e := safeWorkspacePath(args.Path); e == nil && filepath.Base(p) == "README.md" {
			return "Greška: README je zaključan."
		}
		if !pathInTaskScope(args.Path, scope) {
			return "Greška: izmjena odbijena; putanja nije unutar scopea delegiranog zadatka. Dopuštene putanje: " + strings.Join(scope, ", ")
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
			Content: strPtr(`Ti si worker. Izvrši cilj iz zapisa zadatka.
Koristi scope, allowed_commands i working_dir iz zapisa.
Čitaj postojeći kod prije izmjene ako je potrebno.
Prijavi stvarne izmjene, rezultate provjera i prepreke. Ne ponavljaj odbijenu radnju.
Ako scope sprječava popravak, prijavi glavnom agentu točnu putanju i grešku. Ne prilagođavaj test neispravnom kodu.
Ne delegiraj dalje i ne mijenjaj ploču ni README. Library: samo library_cat i library_grep. Ako trebaš komponentu, prijavi orchestratoru točnu putanju, funkciju i razlog; ne uvozi sam.
` + environmentRules),
		},
		{Role: "user", Content: strPtr("Izvrši ovaj zadatak:\n" + string(taskData))},
	}

	for _, name := range []string{"kvaliteta-i-sigurnost"} {
		if content, err := readSkill(name); err == nil {
			*messages[0].Content += "\n" + content
		}
	}
	if spec, err := os.ReadFile(filepath.Join(workspaceDir, "project", "README.md")); err == nil {
		*messages[0].Content += "\nZAKLJUČANA SPECIFIKACIJA (ne mijenjaj):\n" + string(spec)
	}

	var result string
	for step := 1; step <= maxWorkerSteps; step++ {
		if step == maxWorkerSteps-workerFinishWarningSteps {
			messages = append(messages, ChatMessage{Role: "user", Content: strPtr(finishWarningText(maxWorkerSteps-step, maxWorkerSteps-step-stepsSafetyReserve))})
		}
		compactHistory(messages)
		resp, err := callModelWithRetry(client, apiKey, workerModel, messages, workerToolsSchema(), fmt.Sprintf("Podagent %s korak %d", task.ID, step))
		if err != nil && workerModel != workerFallback && modelName != glmFreeModel {
			fmt.Printf("[worker fallback %s] %s\n", task.ID, workerFallback)
			workerModel = workerFallback
			for i := range messages {
				messages[i].Reasoning = ""
				messages[i].ReasoningDetails = nil
			}
			resp, err = callModelWithRetry(client, apiKey, workerModel, messages, workerToolsSchema(), "Worker fallback")
		}
		if err != nil {
			return failDelegatedTask(task.ID, "Poziv podagenta nije uspio: "+shorten(err.Error(), 600))
		}
		msg := resp.Choices[0].Message
		if len(msg.ToolCalls) == 0 {
			if strings.TrimSpace(msg.Content) == "" {
				messages = append(messages, ChatMessage{Role: "user", Content: strPtr("Napiši završni sažetak izmjena, provjera i preostalih rizika.")})
				continue
			}
			if err := finishDelegatedTask(task.ID, TaskStatusReview, msg.Content); err != nil {
				return "Greška spremanja review statusa: " + err.Error()
			}
			report := "Worker prijavio završetak; integracija i finalni review još nisu potvrđeni."
			if err := finishDelegatedTask(task.ID, TaskStatusDone, report+"\n"+msg.Content); err != nil {
				return err.Error()
			}
			return fmt.Sprintf("Zadatak %s dovršen [%s]:\n%s", task.ID, workerModel, report+"\n"+msg.Content)
		}
		messages = append(messages, ChatMessage{Role: "assistant", Content: optionalText(msg.Content), ToolCalls: msg.ToolCalls, ReasoningDetails: msg.ReasoningDetails, Reasoning: msg.Reasoning})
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

// environmentRules opisuje modelu što execute_command STVARNO dopušta (vidi
// isCommandAllowed). Bez ovoga model troši korake na rm, go clean, go help,
// naredbe spojene s && i ručno pokretanje vlastitog programa nad testnim
// mapama - sve to server odbije. Ako mijenjaš isCommandAllowed, promijeni i ovo.
const environmentRules = `PRAVILA OKRUŽENJA (strogo, server odbija sve ostalo - svaki odbijeni pokušaj je izgubljen korak):
- execute_command NIJE shell. Svaka naredba ide zasebno: program u polje "program", argumenti u "args". Nikad ne spajaj naredbe s &&, ; ili |.
- Dopušteni programi: go (build, test, vet, fmt, list, mod tidy|download|verify), gofmt (-l, -d, .), npm (install, ci, run, run-script, test, list, ls, outdated, audit, view, --version), npx (next, tsc, jest, playwright, eslint, prettier, --version), mkdir -p, ls, cat, grep, wc, find, echo.
- NIJE dopušteno: rm, mv, cp, go clean, go run, go help, go install, curl, bash, sh, python i sve ostalo. NE pokušavaj "go run" ni pokretanje programa s drugim argumentima - uvijek će biti odbijeno.
- Za go/npm/npx naredbe postavi working_dir na mapu modula (npr. "project").
- Datoteke briši ISKLJUČIVO alatom delete_file (jedna datoteka po pozivu; prazne mape ne smetaju).
- Vlastiti izgrađeni program smiješ pokrenuti samo s jednim argumentom: --help, -h, --version ili -v. Stvarno ponašanje programa provjeravaj kroz go test / npm test, ne ručnim pokretanjem.
- Testne datoteke i mape stvaraj unutar samih testova (u Go-u t.TempDir()), nikad kao stvarne mape u project/.
- NE gradi izvršne datoteke (go build -o ...). Za provjeru je dovoljan go build ./... . Orchestrator na kraju ionako SAM briše sve izvršne/binarne datoteke iz project/, jer korisnik dobiva samo izvorni kod.
- Orchestrator na kraju SAM pokreće go build/vet/test i npm install/build/lint/test na cijelom project/ stablu, a Go kod SAM formatira (gofmt -w) - na formatiranje i zadnji prazan red u datoteci ne troši korake. Rezultat te provjere odlučuje je li zadatak gotov, ne tvoja tvrdnja.
- Uz to orchestrator SAM provjerava još tri stvari (ne moraš ih ti pokretati): (1) svaki Go program (package main) izgradi izvan project/ i pokrene s --help — --help mora ispisati upute i završiti kodom 0 unutar 3 s, prije inicijalizacije servisa; (2) svaka putanja koju README ili drugi .md spominje (npr. config.yaml.example, cmd/app, internal/x) mora stvarno postojati; (3) svaka napisana funkcija mora biti negdje pozvana iz programa — testovi se ne računaju. Zato ne piši funkcije "za kasnije": što napišeš, to i poveži, a što ne treba, ne piši.
- Testovi su obavezni. U Go testovima TestFlow i TestFunctions pozovi implementaciju i provjeri rezultat stvarnom tvrdnjom u svakom testu.
- ISPORUKA = FUNKCIONALAN, UPOTREBLJIV PROGRAM, ne predložak ni kostur. Sitnice smiju ostati, ali svaka značajka koju program nudi mora stvarno raditi. Ne troši korake na akademsko savršenstvo. Ako nešto ne stigneš, prijavi nedovršeni zahtjev. Ne uklanjaj zahtjeve.
- STRUKTURA PROJEKTA: kad jednom odlučiš strukturu (mape, datoteke, paketi, naredbe), strogo je se drži. Mijenjaj je SAMO ako (a) nedostaje nešto neophodno za korisnikov zadatak ili (b) otkriješ jednostavniji/ispravniji način. Prije SVAKE takve izmjene pogledaj "[preostalo koraka: N]" uz zadnji rezultat alata i procijeni koliko koraka izmjena traži; izvedi je samo ako i nakon nje ostaju barem 3 koraka rezerve za ispravak grešaka. Inače zadrži postojeću strukturu.
- KORACI PRI KRAJU (glavni agent; podagent dobiva isto upozorenje kad ostane 8): kad ostane 25 koraka dobit ćeš UPOZORENJE O KORACIMA - tada procijeni koliko ti treba do kraja i, ako ne stane, hitno nađi jednostavnije rješenje koje stane, bez mijenjanja smisla i funkcionalnosti potrebne za rad. Kad ostane 15 koraka, orchestrator sam pokreće završnu provjeru; od tada samo popravljaš greške.
- search_web: najviše 2 pretrage za istu stvar (ukupno najviše 12 po zadatku). Ako ni nakon druge nema korisnog rezultata, snađi se sa svojim znanjem - treću sličnu pretragu server odbija.
- Razgovor se automatski skraćuje: stari izlazi alata i sadržaji koje si već zapisao mogu biti skraćeni. Ako ti treba točan sadržaj datoteke, pozovi read_file ponovno.`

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
	case "list_files", "search_web", "execute_command", "list_skills", "read_skill",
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
		if len(m.ReasoningDetails) > 0 || m.Reasoning != "" {
			continue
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

func tokenStat(n *int) string {
	if n == nil {
		return "unknown"
	}
	return fmt.Sprint(*n)
}

func callModel(client *http.Client, apiKey, model string, messages []ChatMessage, tools []ToolDef) (ChatResponse, error) {
	var out ChatResponse
	if len(tools) > 0 {
		messages = withCommandBoard(messages)
	}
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
	if strings.HasPrefix(model, "nvidia/nemotron-3-ultra-") {
		t, p := 1.0, 0.95
		reqBody.MaxCompletionTokens = 32000
		reqBody.Temperature, reqBody.TopP = &t, &p
		reqBody.Reasoning = map[string]any{"enabled": true, "exclude": false}
		reqBody.Provider = map[string]any{"options": map[string]any{"nvidia": map[string]any{"chat_template_kwargs": map[string]any{"enable_thinking": true, "medium_effort": true, "force_nonempty_content": true}}}}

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
	if len(tools) > 0 && strings.HasPrefix(model, "nvidia/nemotron-3-ultra-") && len(out.Choices) > 0 {
		m := out.Choices[0].Message
		fmt.Printf("[reasoning] returned=%t provider=%q finish=%q messages=%d request_bytes=%d input=%s output=%s reasoning_tokens=%s max_tokens=%d\n", len(m.ReasoningDetails) > 0 || m.Reasoning != "", out.Provider, out.Choices[0].FinishReason, len(messages), len(payload), tokenStat(out.Usage.PromptTokens), tokenStat(out.Usage.CompletionTokens), tokenStat(out.Usage.CompletionDetails.ReasoningTokens), reqBody.MaxCompletionTokens)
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

// Zabilježi prekid modela zasebno od rezultata provjere dostupnog projekta.
func abortTask(projectDir, status, reason string) {
	passed, report := (&workflow{root: projectDir}).verify()
	var checked *bool
	goRoots, nodeRoots := findProjectRoots(projectDir)
	if len(goRoots)+len(nodeRoots) > 0 {
		checked = &passed
	}
	finalCleanup(projectDir)
	saveOutcome(status, checked)
	fmt.Printf("ZADATAK PREKINUT: %s\n", reason)
	fmt.Printf("\n--- Zadatak prekinut, rezultati provjere u nastavku ---\n%s\n", report)
	os.Exit(1)
}

// startupFail: orchestrator se nije uspio ni pokrenuti (nema ključa, ne može
// očistiti workspace...). I tada ispisujemo redak o neuspjehu da sučelje ne
// bi prikazalo STARI rezultat iz workspace/project kao da je novi.
func startupFail(reason string) {
	saveOutcome("STARTUP_ERROR", nil)
	fmt.Fprintln(os.Stderr, reason)
	fmt.Printf("ZADATAK NIJE POKRENUT: %s\n", reason)
	fmt.Println("\n--- Finalna verifikacija: NIJE PROŠLA (orchestrator se nije pokrenuo) ---")
	os.Exit(1)
}

var currentRun runstate.State

func saveOutcome(status string, passed *bool) {
	if status != "VERIFIED" && passed != nil && *passed {
		passed = nil
	}
	currentRun.Status = status
	currentRun.Passed = passed
	if err := currentRun.Save("."); err != nil {
		fmt.Fprintln(os.Stderr, "run.json:", err)
	}
	fmt.Printf("[RUN] %s %s\n", currentRun.ID, status)
}

func main() {
	if len(os.Args) == 2 && os.Args[1] == "--internal-auditor" && os.Getenv("AUDIT_CHILD") == "1" {
		if err := auditChild(); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	currentRun = runstate.New()
	if id := os.Getenv("STUDIO_RUN_ID"); id != "" {
		currentRun.ID = id
		os.Unsetenv("STUDIO_RUN_ID")
	}
	saveOutcome("RUNNING", nil)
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
		keep := map[string]bool{"project": true, ".orchestrator": true, ".skills": true, "plan.txt": true}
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

	currentRun.Ready = true
	saveOutcome("RUNNING", nil)
	systemPrompt := `Ti si glavni razvojni agent. Odgovoran si za cijelu isporuku. Radi sam ili delegiraj kada to koristi projektu.
1. PRIPREMA: README, arhitektura, modul i zajednički ugovori. Istraži samo nepoznato.
2. PLAN: save_plan, task board, scope, naredbe, kriteriji i ovisnosti.
3. LIBRARY: nakon plana i README/arhitekture obavezno pročitaj catalog.json kroz library_cat; pregledaj samo relevantne komponente, uvezi po potrebi. Ako nema relevantnih, nastavi od nule.
4. IZVEDBA: implementiraj sam ili delegiraj spremne cjeline workerima. Ne delegiraj prije pripreme modula.
5. KONTROLA: pregledaj rezultate, sam izvrši ili delegiraj integraciju, testove i popravke.
6. ISPORUKA: finalni review odlučuje. Ne tvrdi da je gotovo bez provjere.
Faze su smjernice, ne ritual. Checkpoint je opcionalan. Pripremi konfiguraciju i ugovore. Delegiranje je opcionalno. Ako worker zapne, preuzmi zadatak ili dodijeli konkretan popravak. Ne uklanjaj korisničke zahtjeve.
` + environmentRules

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
	audit, err := invokeAudit(auditInput{Phase: "criteria", Goal: goal, RunID: currentRun.ID})
	if err != nil {
		startupFail("Auditor: " + err.Error())
	}
	auditCriteria = audit.Criteria
	fmt.Println(auditBoard())

	profile := newNemotronProfile(modelName, goal)
	if profile != nil {
		systemPrompt = "Deliver exactly the requested artifact. Distinguish an audit tool from an application being audited. Choose the simplest adequate architecture.\n" + systemPrompt
		fmt.Println("[HARNESS] Nemotron profile v1 active")
	}

	messages := []ChatMessage{
		{Role: "system", Content: strPtr(systemPrompt)},
		{Role: "user", Content: strPtr(goal)},
	}
	w := &workflow{stage: 2, root: projectDir}
	currentPlan = ""
	if profile != nil {
		catalog, err := listSkills()
		if err != nil {
			startupFail("Skill catalog: " + err.Error())
		}
		*messages[0].Content += "\nMandatory rules: validate inputs, paths and permissions; protect secrets; dry-run must not mutate; use isolated temporary test data; test a normal README example through the actual CLI parser or HTTP handler and assert the user-visible result, not just status. Every Go executable must print --help and exit 0 before startup. Verify functions with real assertions (Go: TestFlow and TestFunctions); never hide failures or remove requirements.\nAvailable skills (load relevant instructions with read_skill before the corresponding work; do not reload without a reason):\n" + catalog + "\n" + w.status()
		fmt.Println("[WORKFLOW] Nemotron skill catalog loaded; bodies on demand")
	} else {
		for _, name := range []string{"radni-tok-prije-isporuke", "kvaliteta-i-sigurnost"} {
			content, err := readSkill(name)
			if err != nil {
				startupFail("Obavezni skill: " + err.Error())
			}
			*messages[0].Content += "\n" + content
		}
		*messages[0].Content += "\nSkillovi su već učitani. " + w.status()
		fmt.Println("[WORKFLOW] Skillovi učitani; fleksibilni workflow")
	}
	if err := libraryInit(); err != nil {
		startupFail("Library: " + err.Error())
	}
	tools := append(append(toolsSchema(), libraryTools()...), workflowTool())
	fmt.Printf("[MODE] HYBRID - worker: %s\n", modelForRole(""))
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
			passed, report := w.verify()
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
			passed, report := w.verify()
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
		for i := len(messages) - 1; i >= 0; i-- {
			if messages[i].Role == "user" && messages[i].Content != nil && strings.HasPrefix(*messages[i].Content, "[WORKFLOW]") {
				messages = append(messages[:i], messages[i+1:]...)
			}
		}
		messages = append(messages, ChatMessage{Role: "user", Content: strPtr(w.status())})

		var resp ChatResponse
		const maxEmptyRetries = 3
		emptyAttempt := 0
		for {
			var err error
			resp, err = callModelWithRetry(client, apiKey, modelName, messages, tools, fmt.Sprintf("Korak %d", step))
			if err != nil {
				abortTask(projectDir, "PROVIDER_ERROR", fmt.Sprintf("model nije dostupan na koraku %d: %s", step, shorten(err.Error(), 600)))
			}
			m := resp.Choices[0].Message
			if len(m.ToolCalls) > 0 || strings.TrimSpace(m.Content) != "" {
				break
			}
			fmt.Fprintf(os.Stderr, "Korak %d: prazan odgovor modela (finish_reason=%q)\n", step, resp.Choices[0].FinishReason)
			if emptyAttempt >= maxEmptyRetries {
				abortTask(projectDir, "PARTIAL", fmt.Sprintf("model %d puta zaredom nije vratio ni alat ni tekst (finish_reason=%q)", maxEmptyRetries+1, resp.Choices[0].FinishReason))
			}
			emptyAttempt++
			time.Sleep(2 * time.Second)
		}
		msg := resp.Choices[0].Message
		if len(msg.ToolCalls) > 0 {
			messages = append(messages, ChatMessage{
				Role:             "assistant",
				Content:          optionalText(msg.Content),
				ToolCalls:        msg.ToolCalls,
				ReasoningDetails: msg.ReasoningDetails, Reasoning: msg.Reasoning,
			})
			for _, tc := range msg.ToolCalls {
				var res string
				if tc.Function.Name == "workflow_checkpoint" {
					res = w.checkpoint(tc.Function.Arguments)
				} else if denied := w.gate(tc.Function.Name, tc.Function.Arguments); denied != "" {
					w.violations++
					res = "WORKFLOW ALERT: " + denied + "\n" + w.status()
				} else if tc.Function.Name == "delegate_task" {
					res = executeDelegatedTask(client, apiKey, tc.Function.Arguments)
					if strings.HasPrefix(res, "Zadatak ") && strings.Contains(res, " dovršen [") {
						w.delegated = true
					}
				} else {
					res = runTool(tc.Function.Name, tc.Function.Arguments)
					if tc.Function.Name == "search_web" && !strings.HasPrefix(res, "Greška") {
						w.research = true
					}
				}
				res = profile.feedback(tc.Function.Name, tc.Function.Arguments, res)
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
		passed, report, uncertain := auditedVerify(w, goal)
		if uncertain {
			saveOutcome("VERIFICATION_FAILED", nil)
			fmt.Println(report)
			return
		}
		if passed {
			if err := libraryArchive(projectDir, report); err != nil {
				fmt.Println("[LIBRARY] Preskočeno:", err)
			} else {
				fmt.Println("[LIBRARY] Katalog ažuriran")
			}
			finalCleanup(projectDir)
			saveOutcome("VERIFIED", &passed)
			fmt.Println(msg.Content)
			fmt.Printf("\n--- Finalna verifikacija: PROŠLA ---\n%s\n", report)
			return
		}

		repairRound++
		if repairRound > maxRepairRounds {
			finalCleanup(projectDir)
			saveOutcome("VERIFICATION_FAILED", &passed)
			fmt.Printf("ZADATAK NIJE PROŠAO FINALNU VERIFIKACIJU nakon %d pokušaja popravka.\n", maxRepairRounds)
			fmt.Println("Zadnji tekstualni odgovor modela:\n" + msg.Content)
			fmt.Printf("\n--- Finalna verifikacija: NIJE PROŠLA ---\n%s\n", report)
			return
		}
		messages = append(messages, ChatMessage{Role: "assistant", Content: strPtr(strings.TrimSpace(msg.Content)), ReasoningDetails: msg.ReasoningDetails, Reasoning: msg.Reasoning})
		messages = append(messages, ChatMessage{
			Role: "user",
			Content: strPtr(fmt.Sprintf(
				"Završna kontrola nije prošla. Ispravi samo dokazane nedostatke (pokušaj popravka %d/%d):\n\n%s\n\nPopravi STVARNE greške iz izvještaja iznad prije nego ponovno kažeš da je gotovo. Ne javljaj da je gotovo dok provjere stvarno ne prođu.",
				repairRound, maxRepairRounds, report)),
		})
	}

	// Dosegnut je maksimalan broj koraka a da model nije (uvjerljivo) rekao
	// da je gotovo. Svejedno pokušaj zadnju neovisnu verifikaciju da se barem
	// zna je li trenutno stanje projekta build-prolazno, umjesto golog
	// "gotovi su koraci" bez ikakvog stvarnog podatka o stanju koda.
	passed, report := w.verify()
	status := "PROŠLA"
	if !passed {
		status = "NIJE PROŠLA"
	}
	finalCleanup(projectDir)
	saveOutcome("STEP_LIMIT", &passed)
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
// Go testovi su obavezni.

const (
	// --help mora završiti bez pokretanja servisa.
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
func runSmokeStep(root, prefix, relDir string) verifyStepResult {
	pkg := "./" + relDir
	if relDir == "." {
		pkg = "."
	}
	label := prefix + "pokretanje " + pkg + " --help"

	tmp, err := os.MkdirTemp("", "orch-smoke-")
	if err != nil {
		return verifyStepResult{Passed: false, Output: fmt.Sprintf("--- %s (FAIL) ---\nNe mogu stvoriti privremenu mapu: %v", label, err)}
	}
	defer os.RemoveAll(tmp)
	bin := filepath.Join(tmp, "program")

	bctx, bcancel := context.WithTimeout(context.Background(), verificationStepTimeout)
	defer bcancel()
	build := exec.CommandContext(bctx, "go", "build", "-o", bin, pkg)
	build.Dir = root
	if out, err := build.CombinedOutput(); err != nil {
		// Greška builda je već prijavljena u "go build ./..." koraku.
		return verifyStepResult{Passed: false, Output: fmt.Sprintf("--- %s (FAIL) ---\nProgram se ne može izgraditi (vidi go build iznad):\n%s", label, truncateCommandOutput(strings.TrimSpace(string(out)), 15, 5))}
	}

	runDir := filepath.Join(tmp, "run") // prazna mapa: --help ne smije ništa pisati po project/
	if err := os.Mkdir(runDir, 0o700); err != nil {
		return verifyStepResult{Output: label + " FAIL: " + err.Error()}
	}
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
		return verifyStepResult{Output: fmt.Sprintf("--- %s (FAIL) ---\n--help nije završio unutar %s. Obradi pomoć prije pokretanja servisa ili čekanja na unos.\n%s", label, smokeRunTimeout, text)}
	}
	if runErr != nil || looksLikeCrash(string(out)) || text == "" {
		reason := "prazna pomoć"
		if runErr != nil {
			reason = runErr.Error()
		} else if text != "" {
			reason = "pad programa"
		}
		return verifyStepResult{Output: fmt.Sprintf("--- %s (FAIL) ---\n%s. Ispiši upute za --help i završi kodom 0.\n%s", label, reason, text)}
	}
	return verifyStepResult{Passed: true, Output: fmt.Sprintf("--- %s (OK) ---\n%s", label, text)}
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
