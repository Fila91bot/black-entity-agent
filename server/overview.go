package main

// Stalni "pregled projekta" i plan (2026-12-11).
//
// Problem koji ovo rješava: stari compactHistory je nakon ~8 koraka slijepo
// rezao sve (i sadržaj koji je model zapisao, i pročitane datoteke), pa je
// model zaboravljao vlastiti kod, ponovno listao/čitao datoteke i pisao iste
// tipove u više datoteka. Sada orchestrator SAM prije svakog koraka gradi
// kratki pregled onoga što stvarno postoji na disku (datoteke + potpisi
// tipova/funkcija) i drži ga na kraju razgovora. Pregled se svaki put iznova
// računa s diska (ne raste), pa ga nikad ne treba rezati - samo je ograničen
// na overviewMaxBytes.

import (
	"bytes"
	"fmt"
	"go/ast"
	"go/parser"
	"go/printer"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

const (
	overviewMarker   = "[PREGLED PROJEKTA - osvježava orchestrator]"
	overviewMaxBytes = 7000 // gornja granica cijelog pregleda (bez plana)
	overviewMaxFiles = 60   // najviše datoteka u popisu
	overviewFileSigs = 25   // najviše potpisa po jednoj datoteci
	planMaxBytes     = 2500 // gornja granica spremljenog plana
)

// currentPlan je plan koji je model spremio alatom save_plan; drži se u
// svakom koraku (nikad se ne skraćuje razgovorom).
var currentPlan string

var tsExportRe = regexp.MustCompile(`^export\s+(?:default\s+)?(?:async\s+)?(?:function|const|class|interface|type|enum)\s+\w+[^{=]*`)

// savePlanTool sprema plan modela. Prihvaća argument "plan" (tekst).
func savePlanTool(args map[string]string) string {
	plan := strings.TrimSpace(args["plan"])
	if plan == "" {
		return "Greška: plan je prazan."
	}
	currentPlan = truncateUTF8(plan, planMaxBytes)
	return "Plan spremljen. Orchestrator ga prikazuje u svakom koraku. Možeš ga ažurirati ponovnim pozivom save_plan."
}

func oneLine(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

func printNode(fset *token.FileSet, n ast.Node) string {
	var buf bytes.Buffer
	if err := printer.Fprint(&buf, fset, n); err != nil {
		return ""
	}
	return oneLine(buf.String())
}

// goSignatures vraća kratke potpise tipova i funkcija iz jedne Go datoteke.
func goSignatures(path string) []string {
	fset := token.NewFileSet()
	file, _ := parser.ParseFile(fset, path, nil, parser.SkipObjectResolution)
	if file == nil {
		return nil
	}
	var sigs []string
	for _, decl := range file.Decls {
		switch d := decl.(type) {
		case *ast.FuncDecl:
			cp := *d
			cp.Body = nil
			cp.Doc = nil
			sigs = append(sigs, truncateUTF8(printNode(fset, &cp), 160))
		case *ast.GenDecl:
			if d.Tok != token.TYPE {
				continue
			}
			for _, sp := range d.Specs {
				ts, ok := sp.(*ast.TypeSpec)
				if !ok {
					continue
				}
				switch t := ts.Type.(type) {
				case *ast.StructType:
					var fields []string
					for _, f := range t.Fields.List {
						typ := printNode(fset, f.Type)
						if len(f.Names) == 0 {
							fields = append(fields, typ)
						}
						for _, n := range f.Names {
							fields = append(fields, n.Name+" "+typ)
						}
					}
					sigs = append(sigs, truncateUTF8(fmt.Sprintf("type %s struct{ %s }", ts.Name.Name, strings.Join(fields, "; ")), 240))
				default:
					sigs = append(sigs, truncateUTF8("type "+ts.Name.Name+" "+printNode(fset, ts.Type), 160))
				}
			}
		}
	}
	return sigs
}

func tsSignatures(path string) []string {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var sigs []string
	for _, line := range strings.Split(string(data), "\n") {
		if m := tsExportRe.FindString(line); m != "" {
			sigs = append(sigs, truncateUTF8(oneLine(m), 140))
		}
	}
	return sigs
}

// buildProjectOverview gradi tekst pregleda za projectDir. Vraća "" ako je
// projekt prazan i nema plana.
func buildProjectOverview(projectDir string) string {
	type entry struct {
		rel  string
		size int64
		sigs []string
	}
	var entries []entry
	_ = filepath.WalkDir(projectDir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			if p != projectDir && (skipDirName(d.Name()) || strings.HasPrefix(d.Name(), ".")) {
				return filepath.SkipDir
			}
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return nil
		}
		rel, _ := filepath.Rel(projectDir, p)
		e := entry{rel: filepath.ToSlash(rel), size: info.Size()}
		if info.Size() < 300_000 {
			switch {
			case strings.HasSuffix(p, ".go") && !strings.HasSuffix(p, "_test.go"):
				e.sigs = goSignatures(p)
			case strings.HasSuffix(p, ".ts") || strings.HasSuffix(p, ".tsx"):
				if !strings.HasSuffix(p, ".d.ts") {
					e.sigs = tsSignatures(p)
				}
			}
		}
		entries = append(entries, e)
		return nil
	})
	if len(entries) == 0 && currentPlan == "" {
		return ""
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].rel < entries[j].rel })

	var b strings.Builder
	b.WriteString(overviewMarker + "\n")
	b.WriteString("Ovo je STVARNO stanje diska sada (izračunato prije ovog koraka). Putanje su relativne na project/ i točno ovako ih upisuješ u alate. Ne pozivaj list_files ni read_file samo da saznaš što već postoji - gledaj ovdje. Ne definiraj ponovno tip koji je već naveden.\n")
	if currentPlan != "" {
		b.WriteString("\nPLAN (tvoj, iz save_plan):\n" + currentPlan + "\n")
	}
	if len(entries) == 0 {
		b.WriteString("\nproject/ je još prazan.\n")
	} else {
		b.WriteString("\nDATOTEKE u project/:\n")
	}
	for i, e := range entries {
		if i >= overviewMaxFiles {
			fmt.Fprintf(&b, "... i još %d datoteka\n", len(entries)-i)
			break
		}
		fmt.Fprintf(&b, "- %s (%d B)\n", e.rel, e.size)
		for j, s := range e.sigs {
			if j >= overviewFileSigs {
				fmt.Fprintf(&b, "    ... i još %d deklaracija\n", len(e.sigs)-j)
				break
			}
			b.WriteString("    " + s + "\n")
		}
		if b.Len() > overviewMaxBytes+planMaxBytes {
			b.WriteString("... (pregled skraćen zbog veličine)\n")
			break
		}
	}
	return b.String()
}

// withOverview vraća messages bez starog pregleda i s novim na kraju. Ako je
// pregled prazan, samo makne stari.
func withOverview(messages []ChatMessage, projectDir string) []ChatMessage {
	out := messages[:0:0]
	for _, m := range messages {
		if m.Role == "user" && m.Content != nil && strings.HasPrefix(*m.Content, overviewMarker) {
			continue
		}
		out = append(out, m)
	}
	if ov := buildProjectOverview(projectDir); ov != "" {
		out = append(out, ChatMessage{Role: "user", Content: strPtr(ov)})
	}
	return out
}
