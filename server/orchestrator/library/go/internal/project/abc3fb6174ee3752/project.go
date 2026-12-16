// Package project omogućuje sigurno čitanje i pisanje datoteka unutar korijena projekta.
// Svaka putanja se validira tako da se odbiju ".." bijeg i symlinkovi koji vode izvan projekta.
package project

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// MaxReadBytes je tvrdi limit za ReadFile.
const MaxReadBytes = 8 << 20

// ErrOutsideRoot se vraća za svaki pokušaj pristupa izvan korijena projekta.
var ErrOutsideRoot = errors.New("putanja izlazi izvan korijena projekta")

var skipDirs = map[string]bool{
	"node_modules": true, ".git": true, ".next": true, "dist": true, "build": true,
	"vendor": true, "coverage": true, ".turbo": true, ".venv": true, ".idea": true,
	".cache": true, ".aicoder": true,
}

// Entry je stavka u popisu direktorija.
type Entry struct {
	Path  string `json:"path"`
	IsDir bool   `json:"is_dir"`
	Size  int64  `json:"size"`
}

// Tree je korijen projekta s razriješenim realnim putem.
type Tree struct {
	root     string
	realRoot string
}

// Open otvara korijen projekta i razrješava njegov realni put.
func Open(dir string) (*Tree, error) {
	if strings.TrimSpace(dir) == "" {
		dir = "."
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return nil, fmt.Errorf("neispravna putanja %q: %w", dir, err)
	}
	st, err := os.Stat(abs)
	if err != nil {
		return nil, fmt.Errorf("direktorij %q nije dostupan: %w", dir, err)
	}
	if !st.IsDir() {
		return nil, fmt.Errorf("%q nije direktorij", dir)
	}
	real, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return nil, fmt.Errorf("razrješavanje putanje %q: %w", dir, err)
	}
	return &Tree{root: abs, realRoot: real}, nil
}

// Root vraća apsolutni put korijena projekta.
func (t *Tree) Root() string { return t.root }

// Resolve prevodi projekt- relativnu (ili apsolutnu unutar projekta) putanju u apsolutni put
// i odbija svaki bijeg izvan korijena, uključujući symlinkove.
func (t *Tree) Resolve(rel string) (string, error) {
	rel = strings.TrimSpace(rel)
	if rel == "" {
		rel = "."
	}
	rel = strings.ReplaceAll(rel, "\\", "/")
	if filepath.IsAbs(rel) {
		r, err := filepath.Rel(t.root, rel)
		if err != nil {
			return "", fmt.Errorf("%w: %s", ErrOutsideRoot, rel)
		}
		if r == ".." || strings.HasPrefix(r, ".."+string(filepath.Separator)) {
			return "", fmt.Errorf("%w: %s", ErrOutsideRoot, rel)
		}
		rel = r
	}
	clean := filepath.Clean(filepath.FromSlash(rel))
	if clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("%w: %s", ErrOutsideRoot, rel)
	}
	candidate := filepath.Join(t.root, clean)
	real, err := resolveExisting(candidate)
	if err != nil {
		return "", err
	}
	if !isWithin(t.realRoot, real) {
		return "", fmt.Errorf("%w: %s (symlink vodi izvan projekta)", ErrOutsideRoot, rel)
	}
	return candidate, nil
}

// resolveExisting razrješava symlinkove za najdublji postojeći predak i dopisuje ostatak putanje.
func resolveExisting(p string) (string, error) {
	missing := []string{}
	cur := p
	for {
		if _, err := os.Lstat(cur); err == nil {
			break
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			break
		}
		missing = append([]string{filepath.Base(cur)}, missing...)
		cur = parent
	}
	real, err := filepath.EvalSymlinks(cur)
	if err != nil {
		return "", fmt.Errorf("neispravna ili visеća symlink putanja %q: %w", cur, err)
	}
	if len(missing) > 0 {
		real = filepath.Join(append([]string{real}, missing...)...)
	}
	return real, nil
}

func isWithin(root, p string) bool {
	if p == root {
		return true
	}
	return strings.HasPrefix(p, root+string(filepath.Separator))
}

// ReadFile čita datoteku unutar projekta (limit MaxReadBytes).
func (t *Tree) ReadFile(rel string) ([]byte, error) {
	abs, err := t.Resolve(rel)
	if err != nil {
		return nil, err
	}
	st, err := os.Stat(abs)
	if err != nil {
		return nil, err
	}
	if st.IsDir() {
		return nil, fmt.Errorf("%s je direktorij", rel)
	}
	if st.Size() > MaxReadBytes {
		return nil, fmt.Errorf("datoteka %s je prevelika (%d bajtova)", rel, st.Size())
	}
	return os.ReadFile(abs)
}

// ReadTextFile čita tekstualnu datoteku do maxBytes i odbija binarne datoteke.
func (t *Tree) ReadTextFile(rel string, maxBytes int64) (string, error) {
	if maxBytes <= 0 || maxBytes > MaxReadBytes {
		maxBytes = MaxReadBytes
	}
	abs, err := t.Resolve(rel)
	if err != nil {
		return "", err
	}
	st, err := os.Stat(abs)
	if err != nil {
		return "", err
	}
	if st.IsDir() {
		return "", fmt.Errorf("%s je direktorij", rel)
	}
	if st.Size() > maxBytes {
		return "", fmt.Errorf("datoteka %s je prevelika za model (%d > %d bajtova)", rel, st.Size(), maxBytes)
	}
	data, err := os.ReadFile(abs)
	if err != nil {
		return "", err
	}
	if IsBinary(data) {
		return "", fmt.Errorf("datoteka %s je binarna", rel)
	}
	return string(data), nil
}

// WriteFile zapisuje datoteku unutar projekta, stvarajući nedostajuće direktorije.
func (t *Tree) WriteFile(rel string, data []byte) error {
	abs, err := t.Resolve(rel)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
		return err
	}
	// Ponovna provjera nakon stvaranja direktorija.
	if _, err := t.Resolve(rel); err != nil {
		return err
	}
	return os.WriteFile(abs, data, 0o644)
}

// Exists provjerava postoji li putanja (datoteka ili direktorij) unutar projekta.
func (t *Tree) Exists(rel string) bool {
	abs, err := t.Resolve(rel)
	if err != nil {
		return false
	}
	_, err = os.Stat(abs)
	return err == nil
}

// List vraća stavke direktorija rel (najviše max). Symlinkovi koji vode izvan projekta se preskaču.
func (t *Tree) List(rel string, max int) ([]Entry, error) {
	abs, err := t.Resolve(rel)
	if err != nil {
		return nil, err
	}
	st, err := os.Stat(abs)
	if err != nil {
		return nil, err
	}
	if !st.IsDir() {
		return nil, fmt.Errorf("%s nije direktorij", rel)
	}
	des, err := os.ReadDir(abs)
	if err != nil {
		return nil, err
	}
	prefix := filepath.ToSlash(filepath.Clean(filepath.FromSlash(rel)))
	entries := make([]Entry, 0, len(des))
	for _, de := range des {
		name := de.Name()
		if skipDirs[name] {
			continue
		}
		child := name
		if prefix != "." && prefix != "" {
			child = prefix + "/" + name
		}
		info, err := os.Stat(filepath.Join(abs, name))
		if err != nil {
			continue
		}
		if info.IsDir() {
			entries = append(entries, Entry{Path: child + "/", IsDir: true})
		} else {
			if de.Type()&fs.ModeSymlink != 0 {
				if !t.Exists(child) {
					continue
				}
			}
			entries = append(entries, Entry{Path: child, Size: info.Size()})
		}
		if max > 0 && len(entries) >= max {
			break
		}
	}
	sort.SliceStable(entries, func(i, j int) bool { return entries[i].Path < entries[j].Path })
	return entries, nil
}

// WalkFiles poziva fn za svaku datoteku (ne direktorij) ispod rel.
// Symlinkovi se ne prate i preskaču se, kao i generirani/ovisnički direktoriji.
func (t *Tree) WalkFiles(rel string, fn func(rel string, size int64) error) error {
	abs, err := t.Resolve(rel)
	if err != nil {
		return err
	}
	st, err := os.Lstat(abs)
	if err != nil {
		return err
	}
	if !st.IsDir() {
		relPath, relErr := filepath.Rel(t.root, abs)
		if relErr != nil {
			return relErr
		}
		return fn(filepath.ToSlash(relPath), st.Size())
	}
	return filepath.WalkDir(abs, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if path == abs {
			return nil
		}
		name := d.Name()
		if d.IsDir() {
			if skipDirs[name] {
				return fs.SkipDir
			}
			return nil
		}
		if d.Type()&fs.ModeSymlink != 0 {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return nil
		}
		relPath, err := filepath.Rel(t.root, path)
		if err != nil {
			return nil
		}
		return fn(filepath.ToSlash(relPath), info.Size())
	})
}

// IsBinary provjerava izgleda li sadržaj binarno.
func IsBinary(data []byte) bool {
	limit := len(data)
	if limit > 8000 {
		limit = 8000
	}
	nonPrintable := 0
	for _, b := range data[:limit] {
		if b == 0 {
			return true
		}
		if b < 0x09 || (b > 0x0d && b < 0x20) {
			nonPrintable++
		}
	}
	if limit == 0 {
		return false
	}
	return nonPrintable*100/limit > 30
}
