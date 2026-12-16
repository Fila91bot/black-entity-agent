// Package diffutil računa unified diff i primjenjuje odobrene promjene.
package diffutil

import (
	"fmt"
	"strings"

	"aicoder/internal/project"
	"aicoder/internal/secrets"
)

const (
	contextLines = 3
	noEOLMarker  = "\\ No newline at end of file"
)

// Change je predložena promjena datoteke (puni novi sadržaj).
type Change struct {
	Path    string `json:"path"`
	Content string `json:"content"`
	Reason  string `json:"reason"`
	IsNew   bool   `json:"is_new"`
}

type op struct {
	kind  byte // ' ', '-', '+'
	line  string
	noEOL bool
}

// Unified računa unified diff između starog i novog sadržaja datoteke.
// Vraća prazan string ako je sadržaj identičan.
func Unified(path, oldText, newText string) string {
	if oldText == newText {
		return ""
	}
	ops := diffOps(splitLines(oldText), splitLines(newText))
	if len(ops) == 0 {
		return ""
	}
	markNoEOL(ops, oldText, newText)

	type hunk struct{ start, end int }
	var hunks []hunk
	i := 0
	for i < len(ops) {
		if ops[i].kind == ' ' {
			i++
			continue
		}
		start := i - contextLines
		if start < 0 {
			start = 0
		}
		end := i
		for end < len(ops) {
			if ops[end].kind != ' ' {
				end++
				continue
			}
			k := end
			for k < len(ops) && ops[k].kind == ' ' {
				k++
			}
			if k-end > 2*contextLines || k == len(ops) {
				break
			}
			end = k
		}
		stop := end + contextLines
		if stop > len(ops) {
			stop = len(ops)
		}
		hunks = append(hunks, hunk{start, stop})
		i = stop
	}

	oldLine := make([]int, len(ops)+1)
	newLine := make([]int, len(ops)+1)
	o, n := 1, 1
	for idx, cur := range ops {
		oldLine[idx] = o
		newLine[idx] = n
		switch cur.kind {
		case ' ':
			o++
			n++
		case '-':
			o++
		case '+':
			n++
		}
	}
	oldLine[len(ops)] = o
	newLine[len(ops)] = n

	var sb strings.Builder
	fmt.Fprintf(&sb, "--- a/%s\n+++ b/%s\n", path, path)
	for _, h := range hunks {
		oldCount, newCount := 0, 0
		for _, cur := range ops[h.start:h.end] {
			if cur.kind != '+' {
				oldCount++
			}
			if cur.kind != '-' {
				newCount++
			}
		}
		fmt.Fprintf(&sb, "@@ -%d,%d +%d,%d @@\n", oldLine[h.start], oldCount, newLine[h.start], newCount)
		for _, cur := range ops[h.start:h.end] {
			sb.WriteByte(cur.kind)
			sb.WriteString(cur.line)
			sb.WriteByte('\n')
			if cur.noEOL {
				sb.WriteString(noEOLMarker)
				sb.WriteByte('\n')
			}
		}
	}
	return sb.String()
}

func splitLines(text string) []string {
	if text == "" {
		return nil
	}
	text = strings.TrimSuffix(text, "\n")
	return strings.Split(text, "\n")
}

func markNoEOL(ops []op, oldText, newText string) {
	oldNoEOL := oldText != "" && !strings.HasSuffix(oldText, "\n")
	newNoEOL := newText != "" && !strings.HasSuffix(newText, "\n")
	lastOld, lastNew := -1, -1
	for i, cur := range ops {
		if cur.kind != '+' {
			lastOld = i
		}
		if cur.kind != '-' {
			lastNew = i
		}
	}
	if oldNoEOL && lastOld >= 0 {
		ops[lastOld].noEOL = true
	}
	if newNoEOL && lastNew >= 0 {
		ops[lastNew].noEOL = true
	}
}

// diffOps računa edit script (LCS) između dva niza redaka.
func diffOps(a, b []string) []op {
	n, m := len(a), len(b)
	if n*m > 4_000_000 {
		ops := make([]op, 0, n+m)
		for _, l := range a {
			ops = append(ops, op{kind: '-', line: l})
		}
		for _, l := range b {
			ops = append(ops, op{kind: '+', line: l})
		}
		return ops
	}
	lcs := make([][]int, n+1)
	for i := range lcs {
		lcs[i] = make([]int, m+1)
	}
	for i := n - 1; i >= 0; i-- {
		for j := m - 1; j >= 0; j-- {
			switch {
			case a[i] == b[j]:
				lcs[i][j] = lcs[i+1][j+1] + 1
			case lcs[i+1][j] >= lcs[i][j+1]:
				lcs[i][j] = lcs[i+1][j]
			default:
				lcs[i][j] = lcs[i][j+1]
			}
		}
	}
	ops := make([]op, 0, n+m)
	i, j := 0, 0
	for i < n && j < m {
		switch {
		case a[i] == b[j]:
			ops = append(ops, op{kind: ' ', line: a[i]})
			i++
			j++
		case lcs[i+1][j] >= lcs[i][j+1]:
			ops = append(ops, op{kind: '-', line: a[i]})
			i++
		default:
			ops = append(ops, op{kind: '+', line: b[j]})
			j++
		}
	}
	for ; i < n; i++ {
		ops = append(ops, op{kind: '-', line: a[i]})
	}
	for ; j < m; j++ {
		ops = append(ops, op{kind: '+', line: b[j]})
	}
	return ops
}

// Preview vraća čitljiv prikaz svih predloženih promjena (bez diranja datoteka).
// Tajne se u prikazu redaktiraju kako se ne bi izložile u terminalu ni u logovima.
func Preview(t *project.Tree, changes []Change) (string, error) {
	var sb strings.Builder
	for _, ch := range changes {
		oldText := ""
		if !ch.IsNew && t.Exists(ch.Path) {
			data, err := t.ReadFile(ch.Path)
			if err != nil {
				return "", fmt.Errorf("čitanje %s: %w", ch.Path, err)
			}
			oldText = secrets.Redact(string(data))
		}
		diff := Unified(ch.Path, oldText, secrets.Redact(ch.Content))
		if diff == "" {
			continue
		}
		fmt.Fprintf(&sb, "# %s\n", ch.Path)
		if ch.Reason != "" {
			fmt.Fprintf(&sb, "# razlog: %s\n", ch.Reason)
		}
		sb.WriteString(diff)
	}
	return sb.String(), nil
}

// Apply zapisuje odobrene promjene u projekt i vraća popis zapisanih putanja.
func Apply(t *project.Tree, changes []Change) ([]string, error) {
	written := make([]string, 0, len(changes))
	for _, ch := range changes {
		if err := t.WriteFile(ch.Path, []byte(ch.Content)); err != nil {
			return written, fmt.Errorf("upis %s: %w", ch.Path, err)
		}
		written = append(written, ch.Path)
	}
	return written, nil
}
