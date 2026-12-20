package main

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

var libraryDir = "orchestrator/library"

func libraryTool(name, raw string, worker bool) string {
	a, e := parseStringArgs(raw)
	if e != nil {
		return "Greška: " + e.Error()
	}
	root, e := os.OpenRoot(libraryDir)
	if e != nil {
		return "Greška library: " + e.Error()
	}
	defer root.Close()
	p := a["path"]
	if p == "go.mod" {
		return "Greška: go.mod biblioteke nije komponenta"
	}
	if !fs.ValidPath(p) || p == "." {
		return "Greška: navedi relativnu datoteku biblioteke"
	}
	if name == "library_import" {
		if worker {
			return "Greška: worker mora poslati zahtjev orchestratoru"
		}
		if p == "catalog.json" {
			return "Greška: katalog nije komponenta"
		}
	}
	b, e := root.ReadFile(p)
	if e != nil {
		return "Greška: " + e.Error()
	}
	if len(b) > 256*1024 {
		return "Greška: komponenta prevelika"
	}
	switch name {
	case "library_cat":
		return paginateContent(string(b), a, 200)
	case "library_grep":
		if a["query"] == "" {
			return "Greška: query obavezan"
		}
		var out []string
		for i, l := range strings.Split(string(b), "\n") {
			if strings.Contains(l, a["query"]) {
				out = append(out, fmt.Sprintf("%d: %s", i+1, l))
			}
		}
		return paginateContent(strings.Join(out, "\n"), a, 200)
	case "library_import":
		dst := a["destination"]
		if !strings.HasPrefix(dst, "project/") {
			return "Greška: odredište mora biti project/"
		}
		target, e := safeWorkspacePath(dst)
		if e != nil {
			return "Greška: " + e.Error()
		}
		project, e := safeWorkspacePath("project")
		if e != nil {
			return "Greška: " + e.Error()
		}
		if !strings.HasPrefix(target, project+string(os.PathSeparator)) {
			return "Greška: odredište izvan projekta"
		}
		if e = os.MkdirAll(filepath.Dir(target), 0755); e != nil {
			return "Greška: " + e.Error()
		}
		f, e := os.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0644)
		if e != nil {
			return "Greška: " + e.Error()
		}
		_, e = f.Write(b)
		ce := f.Close()
		if e != nil || ce != nil {
			return "Greška pisanja komponente"
		}
		return "Uvezeno: " + dst + "; prilagodi ovisnosti i ponovno testiraj."
	}
	return "Greška: nepoznat library alat"
}
func libraryTools() []ToolDef {
	var out []ToolDef
	for _, n := range []string{"library_cat", "library_grep", "library_import"} {
		props := map[string]any{"path": map[string]any{"type": "string", "description": "Relativna putanja unutar library; katalog: catalog.json"}}
		req := []string{"path"}
		if n == "library_grep" {
			props["query"] = map[string]any{"type": "string"}
			req = append(req, "query")
		}
		if n == "library_import" {
			props["destination"] = map[string]any{"type": "string"}
			req = append(req, "destination")
		}
		props["offset"] = map[string]any{"type": "string"}
		props["limit"] = map[string]any{"type": "string"}
		out = append(out, ToolDef{Type: "function", Function: ToolFunctionDef{Name: n, Description: "Čitanje library ili uvoz cijele komponente (samo orchestrator).", Parameters: map[string]any{"type": "object", "properties": props, "required": req}}})
	}
	return out
}
func libraryInit() error {
	for _, d := range []string{"go", "nodejs", "nextjs", "testovi/go", "testovi/nodejs", "testovi/nextjs"} {
		if e := os.MkdirAll(filepath.Join(libraryDir, d), 0755); e != nil {
			return e
		}
	}
	return libraryCatalog()
}
func libraryCatalog() error {
	var entries []string
	e := filepath.WalkDir(libraryDir, func(p string, d fs.DirEntry, e error) error {
		if e != nil {
			return e
		}
		if !d.Type().IsRegular() {
			return nil
		}
		r, _ := filepath.Rel(libraryDir, p)
		if r != "catalog.json" && r != "go.mod" {
			entries = append(entries, filepath.ToSlash(r))
		}
		return nil
	})
	if e != nil {
		return e
	}
	sort.Strings(entries)
	if entries == nil {
		entries = []string{}
	}
	b, e := json.MarshalIndent(entries, "", "  ")
	if e != nil {
		return e
	}
	return os.WriteFile(filepath.Join(libraryDir, "catalog.json"), b, 0644)
}
func libraryLimit() int64 {
	const fallback int64 = 3 * 1000 * 1000 * 1000
	if n, e := strconv.ParseInt(os.Getenv("ORCH_LIBRARY_MAX_BYTES"), 10, 64); e == nil && n > 0 {
		return n
	}
	return fallback
}

func libraryUsage() (int64, error) {
	var total int64
	err := filepath.WalkDir(libraryDir, func(p string, d fs.DirEntry, e error) error {
		if e != nil {
			return e
		}
		if !d.Type().IsRegular() {
			return nil
		}
		info, e := d.Info()
		if e != nil {
			return e
		}
		total += info.Size()
		return nil
	})
	return total, err
}

func libraryArchive(project, report string) error {
	if strings.Contains(report, "[LIBRARY_INELIGIBLE]") {
		return fmt.Errorf("provjera ima neuspješan korak")
	}
	if e := libraryInit(); e != nil {
		return e
	}
	used, e := libraryUsage()
	if e != nil {
		return e
	}
	limit := libraryLimit()
	if used >= limit-limit/5 {
		fmt.Printf("[LIBRARY] Upozorenje: %d / %d bajtova\n", used, limit)
	}
	full := false
	goRoots, nodeRoots := findProjectRoots(project)
	for _, r := range append(goRoots, nodeRoots...) {
		lang := "go"
		if _, e := os.Stat(filepath.Join(r, "go.mod")); e != nil {
			lang = "nodejs"
			if b, e := os.ReadFile(filepath.Join(r, "package.json")); e == nil && strings.Contains(string(b), "\"next\"") {
				lang = "nextjs"
			}
		}
		e := filepath.WalkDir(r, func(p string, d fs.DirEntry, e error) error {
			if e != nil {
				return e
			}
			n := d.Name()
			if d.IsDir() {
				if p != r && (skipDirName(n) || strings.HasPrefix(n, ".") || n == "tests" || n == "test" || n == "__tests__" || n == "fixtures") {
					return filepath.SkipDir
				}
				return nil
			}
			if !d.Type().IsRegular() || strings.HasPrefix(n, ".") || strings.Contains(n, "_test.") || strings.Contains(n, ".test.") || strings.Contains(n, ".spec.") {
				return nil
			}
			ext := filepath.Ext(n)
			if lang == "go" && ext != ".go" {
				return nil
			}
			if lang != "go" && ext != ".js" && ext != ".ts" && ext != ".tsx" && ext != ".jsx" && ext != ".mjs" {
				return nil
			}
			b, e := os.ReadFile(p)
			if e != nil {
				return e
			}
			if len(b) > 256*1024 {
				return nil
			}
			// Conservative exclusion of likely credential-bearing files.
			low := strings.ToLower(string(b))
			for _, s := range []string{"private key-----", "sk-proj-", "sk-or-v1-", "akia", "password = \"", "api_key = \"", "apikey: \""} {
				if strings.Contains(low, s) {
					return nil
				}
			}
			rel, _ := filepath.Rel(r, p)
			category := filepath.Dir(rel)
			if category == "." {
				category = "root"
			}
			h := fmt.Sprintf("%x", sha256.Sum256(b))
			dest := filepath.Join(libraryDir, lang, category, h[:16], n)
			if _, e := os.Lstat(dest); e == nil {
				return nil
			} else if !os.IsNotExist(e) {
				return e
			}
			relDest, _ := filepath.Rel(libraryDir, dest)
			encoded, _ := json.Marshal(filepath.ToSlash(relDest))
			growth := int64(len(b) + len(encoded) + 8)
			if growth > limit-used {
				full = true
				return nil
			}
			if e = os.MkdirAll(filepath.Dir(dest), 0755); e != nil {
				return e
			}
			f, e := os.OpenFile(dest, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0644)
			if os.IsExist(e) {
				return nil
			}
			if e != nil {
				return e
			}
			_, e = f.Write(b)
			ce := f.Close()
			if e != nil {
				return e
			}
			if ce == nil {
				used += growth
			}
			return ce
		})
		if e != nil {
			return e
		}
	}
	if e := libraryCatalog(); e != nil {
		return e
	}
	if full {
		return fmt.Errorf("limit biblioteke %d bajtova: dio novih komponenti preskočen; postojeće sačuvane", limit)
	}
	if used >= limit-limit/5 {
		fmt.Printf("[LIBRARY] Upozorenje: %d / %d bajtova\n", used, limit)
	}
	return nil
}
