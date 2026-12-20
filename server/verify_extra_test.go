package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// writeFiles stvara datoteke (putanja -> sadržaj) unutar dir.
func writeFiles(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	for rel, content := range files {
		p := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func unusedNames(t *testing.T, root string) []string {
	t.Helper()
	info, err := collectGoSource(root)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, f := range findUnusedFuncs(info) {
		names = append(names, f.Display)
	}
	return names
}

func TestUnusedFuncsInProgram(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{
		"go.mod": "module example.com/demo\n\ngo 1.21\n",
		"main.go": `package main

import (
	"fmt"
	"example.com/demo/internal/db"
)

type cmd struct{ run func() error }

func main() {
	c := cmd{run: runAnalyze} // referenca bez poziva (kao cobra RunE) = korištenje
	_ = c.run()
	fmt.Println(db.Connect(), point{}.String())
}

func runAnalyze() error { return nil }

func countdown(n int) int { // samo rekurzija -> mrtva
	if n == 0 {
		return 0
	}
	return countdown(n - 1)
}

type point struct{}

func (point) String() string { return "p" } // fmt.Stringer -> nije mrtva
`,
		"internal/db/db.go": `package db

type Store struct{}

func Connect() string { return "ok" }

func (s *Store) Reset() {} // nitko ne zove

func ListHypotheticalIndexes() []string { return nil } // nitko ne zove
`,
		"internal/db/db_test.go": `package db

import "testing"

func TestReset(t *testing.T) { (&Store{}).Reset(); ListHypotheticalIndexes() } // testovi se ne računaju
`,
	})
	got := strings.Join(unusedNames(t, dir), ",")
	for _, want := range []string{"countdown", "Store.Reset", "ListHypotheticalIndexes"} {
		if !strings.Contains(got, want) {
			t.Errorf("očekivao %s među nekorištenima, dobio %q", want, got)
		}
	}
	for _, notWant := range []string{"runAnalyze", "Connect", "point.String", "main"} {
		for _, n := range strings.Split(got, ",") {
			if n == notWant {
				t.Errorf("%s je korištena, a prijavljena je kao mrtva", notWant)
			}
		}
	}
}

func TestUnusedFuncsLibraryIgnoresExported(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{
		"go.mod": "module example.com/lib\n\ngo 1.21\n",
		"lib.go": `package lib

func Public() int { return 1 } // javni API biblioteke

func helper() int { return 2 } // nitko ne zove
`,
	})
	got := unusedNames(t, dir)
	if len(got) != 1 || got[0] != "helper" {
		t.Fatalf("očekivao samo helper, dobio %v", got)
	}
}

func TestInterfaceMethodNotDead(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{
		"go.mod": "module example.com/x\n\ngo 1.21\n",
		"main.go": `package main

type formatter interface{ Render() string }

type table struct{}

func (table) Render() string { return "" }

func main() {
	var f formatter = table{}
	_ = f
}
`,
	})
	if got := unusedNames(t, dir); len(got) != 0 {
		t.Fatalf("Render zadovoljava interface, ne smije biti mrtva: %v", got)
	}
}

func TestDocPathCandidates(t *testing.T) {
	md := "Kopiraj `config.yaml.example` u `config.yaml`.\n" +
		"Paketi: `internal/config`, `internal/output`. Modul `github.com/user/app`.\n" +
		"Opcija `--verbose`, tablica `pg_stat_statements`, `go build ./...`.\n" +
		"```bash\ngo run ./cmd/app analyze\n./app --help\ngo build -o bin/app ./cmd/app\n```\n"
	got := docPathCandidates(md)
	want := map[string]bool{"./cmd/app": true, "config.yaml.example": true, "config.yaml": true, "internal/config": true, "internal/output": true}
	if len(got) != len(want) {
		t.Fatalf("dobio %v", got)
	}
	for _, g := range got {
		if !want[g] {
			t.Errorf("neočekivana putanja %q (svi: %v)", g, got)
		}
	}
}

func TestCheckDocPaths(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{
		"go.mod":                    "module example.com/x\n",
		"config.yaml.example":       "a: 1\n",
		"cmd/app/main.go":           "package main\nfunc main(){}\n",
		"internal/config/config.go": "package config\n",
		"README.md":                 "Kopiraj `config.yaml.example` u `config.yaml`, pokreni `go run ./cmd/app`.\nKod: `internal/config`.\n",
	})
	if r := checkDocPathsStep(dir, []string{dir}); !r.Passed {
		t.Fatalf("sve putanje postoje, a provjera je pala:\n%s", r.Output)
	}
	// gola imena koja postoje bilo gdje i tekst poput "provider/model" nisu greška
	writeFiles(t, dir, map[string]string{"NOTES.md": "Ulaz je `main.go`, odaberi `provider/model`, naredbe `ls/cat/grep`.\n"})
	if r := checkDocPathsStep(dir, []string{dir}); !r.Passed {
		t.Fatalf("lažni alarm:\n%s", r.Output)
	}
	writeFiles(t, dir, map[string]string{"docs/USAGE.md": "Vidi `internal/hypopg`, `scripts/setup.sh` i `handler.go`.\n"})
	r := checkDocPathsStep(dir, []string{dir})
	if r.Passed || !strings.Contains(r.Output, "internal/hypopg") || !strings.Contains(r.Output, "scripts/setup.sh") || !strings.Contains(r.Output, "handler.go") {
		t.Fatalf("trebao je prijaviti nepostojeće putanje:\n%s", r.Output)
	}
}

func TestSmokeStep(t *testing.T) {
	if testing.Short() {
		t.Skip("gradi i pokreće programe")
	}
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{
		"go.mod": "module example.com/smoke\n\ngo 1.21\n",
		"ok/main.go": `package main

import ("flag"; "fmt")

func main() { flag.Parse(); fmt.Println("radi") }
`,
		"pada/main.go": `package main

func main() { var m map[string]int; m["x"] = 1 }
`,
		"empty/main.go": "package main\nfunc main(){}\n",
		"exit3/main.go": `package main

import "os"

func main() { os.Exit(3) }
`,
		"server/main.go": `package main

import "time"

func main() { time.Sleep(time.Minute) }
`,
	})
	if r := runSmokeStep(dir, "", "ok"); !r.Passed {
		t.Errorf("ok program: %s", r.Output)
	}
	if r := runSmokeStep(dir, "", "empty"); r.Passed {
		t.Error("prazna pomoć prošla")
	}
	if r := runSmokeStep(dir, "", "exit3"); r.Passed || !strings.Contains(r.Output, "exit status 3") {
		t.Errorf("izlazni kod 3 mora pasti: %s", r.Output)
	}
	if r := runSmokeStep(dir, "", "pada"); r.Passed {
		t.Errorf("panic mora pasti: %s", r.Output)
	}
	if r := runSmokeStep(dir, "", "server"); r.Passed {
		t.Errorf("server koji ignorira --help mora pasti: %s", r.Output)
	}
}

// Slučaj iz prakse: agent napiše CLI bez testova s funkcijom koju nitko ne
// zove. Prije je verifikacija bila PROŠLA, sad mora NIJE PROŠLA.
func TestRunVerificationCatchesDeadCode(t *testing.T) {
	if testing.Short() {
		t.Skip("pokreće go build")
	}
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{
		"go.mod":               "module example.com/adv\n\ngo 1.21\n",
		"README.md":            "Pokreni `go run ./cmd/adv`.\n",
		"cmd/adv/main_test.go": "package main\nimport \"testing\"\nfunc TestFlow(t *testing.T){main();if DefaultConfigPath()==\"\"{t.Fatal(\"empty path\")}}\nfunc TestFunctions(t *testing.T){if DefaultConfigPath()!=\"config.yaml\"{t.Fatal(\"wrong config\")}}\n",
		"cmd/adv/main.go": `package main

import "fmt"

func main() { fmt.Println("adv") }

func DefaultConfigPath() string { return "config.yaml" }
`,
	})
	passed, report := runVerification(dir)
	if passed || !strings.Contains(report, "DefaultConfigPath") {
		t.Fatalf("mrtva funkcija mora oboriti verifikaciju:\n%s", report)
	}
	if !strings.Contains(report, "pokretanje ./cmd/adv --help (OK)") {
		t.Errorf("program se trebao pokrenuti:\n%s", report)
	}
	// nakon "popravka" (funkcija povezana) mora proći
	writeFiles(t, dir, map[string]string{"cmd/adv/main.go": `package main

import "fmt"

func main() { fmt.Println("adv", DefaultConfigPath()) }

func DefaultConfigPath() string { return "config.yaml" }
`})
	if passed, report := runVerification(dir); !passed {
		t.Fatalf("nakon popravka treba proći:\n%s", report)
	}
	if entries, _ := os.ReadDir(filepath.Join(dir, "cmd", "adv")); len(entries) != 2 {
		t.Errorf("u project/ ne smije ostati binarka: %v", entries)
	}
}

func TestStepsLeftNote(t *testing.T) {
	msgs := []ChatMessage{{Role: "user", Content: strPtr("x")}, {Role: "tool", Content: strPtr("ok")}}
	addStepsLeftNote(msgs, 10, 90, 25)
	if !strings.HasSuffix(*msgs[1].Content, "[preostalo koraka: 80 od 90]") {
		t.Fatalf("krivo: %q", *msgs[1].Content)
	}
	msgs[1].Content = strPtr("ok")
	addStepsLeftNote(msgs, 70, 90, 25)
	if !strings.Contains(*msgs[1].Content, "FAZA ZAVRŠETKA") {
		t.Fatalf("pri kraju mora upozoriti: %q", *msgs[1].Content)
	}
	addStepsLeftNote(msgs[:1], 1, 90, 25) // zadnja poruka nije tool -> ništa
	if *msgs[0].Content != "x" {
		t.Fatal("ne smije dirati ne-tool poruke")
	}
}

func TestFinishWarningText(t *testing.T) {
	w := finishWarningText(25, 10)
	if !strings.Contains(w, "preostalo je još 25 koraka") || !strings.Contains(w, "otprilike 10") || !strings.Contains(w, "NE mijenjaj smisao") {
		t.Fatalf("krivo upozorenje: %s", w)
	}
}

func TestAutoGofmt(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{
		"go.mod":  "module x\n",
		"main.go": "package main\nfunc main()  {\n}", // loš razmak + bez zadnjeg newlinea
	})
	r := autoGofmtStep(dir, "")
	if !r.Passed || !strings.Contains(r.Output, "sam formatirao: main.go") {
		t.Fatalf("očekivao automatsko formatiranje: %s", r.Output)
	}
	if r := autoGofmtStep(dir, ""); r.Output != "--- gofmt (OK) ---" {
		t.Fatalf("nakon formatiranja mora biti čisto: %s", r.Output)
	}
}

func TestDocPathsRuntimeFile(t *testing.T) {
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{
		"go.mod":  "module x\n",
		"main.go": "package main\nfunc main(){}\n",
		"README.md": "Server sluša na 8080. JSON datoteka `tasks.json` stvara se automatski u radnom direktoriju.\n" +
			"- `main.go` - glavna logika\n- `app.db` - baza\n",
	})
	r := checkDocPathsStep(dir, []string{dir})
	if !r.Passed || !strings.Contains(r.Output, "UPOZORENJE") || !strings.Contains(r.Output, "tasks.json") {
		t.Fatalf("tasks.json koji program stvara sam smije biti samo upozorenje:\n%s", r.Output)
	}
	writeFiles(t, dir, map[string]string{"USAGE.md": "Uredi `settings.json` prije pokretanja.\n"})
	if r := checkDocPathsStep(dir, []string{dir}); r.Passed {
		t.Fatalf("settings.json koji korisnik treba imati mora pasti:\n%s", r.Output)
	}
}

func TestSmokeServerUsesPortZero(t *testing.T) {
	if testing.Short() {
		t.Skip("gradi i pokreće program")
	}
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{
		"go.mod": "module example.com/srv\n\ngo 1.21\n",
		"main.go": `package main

import ("fmt"; "os")

func main() { fmt.Println("PORT=" + os.Getenv("PORT") + " ADDR=" + os.Getenv("ADDR")) }
`,
	})
	r := runSmokeStep(dir, "", ".")
	if !r.Passed || !strings.Contains(r.Output, "PORT=0 ADDR=127.0.0.1:0") {
		t.Fatalf("program mora dobiti PORT=0: %s", r.Output)
	}
}

func TestLateFailureReported(t *testing.T) {
	out := strings.Repeat(`{"Action":"output","Package":"example","Test":"TestOK","Output":"good\n"}`+"\n", 300) +
		`{"Action":"output","Package":"example","Test":"TestFlow","Output":"api_test.go:81: expected 200 got 404\n"}
{"Action":"fail","Package":"example","Test":"TestFlow"}`
	got := goTestSummary([]byte(out), nil, false)
	if !strings.Contains(got, "expected 200 got 404") || strings.Contains(got, "good") {
		t.Fatal(got)
	}
}
