// Package llm sadrži minimalni OpenAI-compatible klijent i offline mock provider.
//
// Ugovor prema agentu:
//   - Client.Chat prima ChatRequest i vraća Message asistenta (tekst i/ili tool_calls).
//   - New(cfg, httpClient) bira implementaciju prema cfg.Provider ("openai" | "mock"); httpClient
//     smije biti nil (tada se koristi cfg.Timeout).
//
// Format tool rezultata koje agent šalje natrag modelu (Role=RoleTool, Name=naziv alata):
//
//	list_files:    jedan redak po stavci "<putanja>" (direktoriji završavaju s "/")
//	read_file:     "FILE <putanja>\n<sadržaj>"  (ili "ERROR: <razlog>")
//	scan_security: "<datoteka>:<redak>: [<ozbiljnost>/<kind>] <naslov>" ili "Nema nalaza."
//	propose_file:  "OK: prijedlog zapisan"
//
// # MockClient (provider "mock")
//
// Deterministički, bez mreže, bez troškova. Skripta:
//  1. Nema tool poruka, a req.Tools sadrži alat "list_files":
//     -> tool_call list_files {"path":"."}
//  2. Zadnja tool poruka je rezultat alata list_files:
//     -> tool_call read_file {"path": <ciljna datoteka>}
//     Ciljna datoteka se čita iz zadnje RoleUser poruke: redak koji počinje s "Ciljna datoteka:",
//     inače prvi token koji izgleda kao putanja datoteke (sadrži "." ili "/"). Ako cilja nema
//     ili alat read_file nije dostupan -> završni tekst.
//  3. Zadnja tool poruka je rezultat alata read_file:
//     - ako zadnja RoleUser poruka sadrži riječ: popravi, ispravi, fix, generiraj, generate, dodaj,
//     kreiraj, create, refactor, preuredi, napiši, prepravi -> tool_call propose_file
//     {"path": <putanja>, "content": <sadržaj + "\n// aicoder mock: predložena izmjena\n">,
//     "reason": "mock predlog"}
//     Sadržaj je dio read_file rezultata nakon "FILE <putanja>\n". Ako je rezultat greška
//     ("ERROR: ...") ili sadržaj nije pronađen -> content = "// aicoder mock: novi sadržaj\n".
//     - inače -> završni tekst.
//  4. Zadnja tool poruka je rezultat alata propose_file -> završni tekst (bez tool_callova).
//  5. Inače (npr. req.Tools je prazan) -> završni tekst.
//
// Završni tekst (uvijek isti predložak, bez tool_callova):
//
//	MOCK LLM (bez mreže)
//	model: <req.Model>
//	primljeno poruka: <len(req.Messages)>
//	tool rezultata: <broj poruka s Role == RoleTool>
//	tool <name>: <prvi redak rezultata>     (za svaku tool poruku, redom)
//	zaključak: <prvih 200 znakova zadnje korisničke poruke u jednom retku>
//
// Tool call ID-evi su deterministički ("mock-call-1", "mock-call-2", ...).
package llm

import "context"

// Role je uloga poruke u chatu.
type Role string

const (
	RoleSystem    Role = "system"
	RoleUser      Role = "user"
	RoleAssistant Role = "assistant"
	RoleTool      Role = "tool"
)

// FunctionCall je naziv i JSON argumenti tool poziva koji je predložio model.
type FunctionCall struct {
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

// ToolCall je jedan tool poziv iz odgovora modela.
type ToolCall struct {
	ID       string       `json:"id"`
	Type     string       `json:"type"`
	Function FunctionCall `json:"function"`
}

// Message je poruka u OpenAI-compatible chatu.
type Message struct {
	Role       Role       `json:"role"`
	Content    string     `json:"content,omitempty"`
	ToolCalls  []ToolCall `json:"tool_calls,omitempty"`
	ToolCallID string     `json:"tool_call_id,omitempty"`
	Name       string     `json:"name,omitempty"`
}

// Function opisuje funkciju koju model smije pozvati.
type Function struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	Parameters  map[string]any `json:"parameters"`
}

// Tool je definicija alata u OpenAI formatu.
type Tool struct {
	Type     string   `json:"type"`
	Function Function `json:"function"`
}

// ChatRequest je zahtjev prema LLM-u.
type ChatRequest struct {
	Model       string    `json:"model"`
	Messages    []Message `json:"messages"`
	Tools       []Tool    `json:"tools,omitempty"`
	MaxTokens   int       `json:"max_tokens,omitempty"`
	Temperature float64   `json:"temperature,omitempty"`
}

// Client je minimalno sučelje prema LLM-u.
type Client interface {
	Chat(ctx context.Context, req ChatRequest) (Message, error)
}
