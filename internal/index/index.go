// Package index implements the derived SQLite index and deterministic code
// navigation (text search, symbol extraction for TS/JS and C#, outlines).
// SQLite is never the only store of portable knowledge (§6, §7).
package index

import (
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	_ "modernc.org/sqlite"

	"github.com/Z1r13/AgentCtx/internal/model"
	"github.com/Z1r13/AgentCtx/internal/store"
)

const indexVersion = "1"

type Symbol struct {
	File      string `json:"file"`
	Name      string `json:"name"`
	Kind      string `json:"kind"`
	Line      int    `json:"line"`
	EndLine   int    `json:"end_line"`
	Signature string `json:"signature,omitempty"`
	Container string `json:"container,omitempty"`
	Lang      string `json:"lang,omitempty"`
}

type Hit struct {
	Path   string `json:"path"`
	Line   int    `json:"line,omitempty"`
	Text   string `json:"text,omitempty"`
	Symbol string `json:"symbol,omitempty"`
	Kind   string `json:"kind,omitempty"`
	Match  string `json:"match,omitempty"`
}

type Stats struct {
	Files   int `json:"files"`
	Updated int `json:"updated"`
	Removed int `json:"removed"`
	Symbols int `json:"symbols"`
	Scanned int `json:"scanned"`
}

type Index struct {
	w  *store.Workspace
	db *sql.DB
}

func Open(w *store.Workspace) (*Index, error) {
	if err := w.EnsureLocal(); err != nil {
		return nil, err
	}
	path := filepath.Join(w.LocalDir(), "index.db")
	ix, err := openPath(path)
	if err != nil {
		// The index is derived; a corrupt/unreadable cache is rebuilt.
		_ = os.Remove(path)
		_ = os.Remove(path + "-wal")
		_ = os.Remove(path + "-shm")
		ix, err = openPath(path)
		if err != nil {
			return nil, err
		}
	}
	ix.w = w
	return ix, nil
}

func openPath(path string) (*Index, error) {
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(`PRAGMA busy_timeout=5000; CREATE TABLE IF NOT EXISTS meta(k TEXT PRIMARY KEY, v TEXT);
CREATE TABLE IF NOT EXISTS files(path TEXT PRIMARY KEY, hash TEXT NOT NULL, size INTEGER NOT NULL, mtime INTEGER NOT NULL, lang TEXT, content TEXT);
CREATE TABLE IF NOT EXISTS symbols(file TEXT NOT NULL, name TEXT NOT NULL, kind TEXT NOT NULL, line INTEGER NOT NULL, end_line INTEGER NOT NULL, signature TEXT, container TEXT, lang TEXT, PRIMARY KEY(file, name, line));`); err != nil {
		db.Close()
		return nil, err
	}
	ix := &Index{db: db}
	var ver string
	_ = db.QueryRow(`SELECT v FROM meta WHERE k='version'`).Scan(&ver)
	if ver != indexVersion {
		_, _ = db.Exec(`DELETE FROM files; DELETE FROM symbols; INSERT OR REPLACE INTO meta(k,v) VALUES('version',?)`, indexVersion)
	}
	return ix, nil
}

func (ix *Index) Close() error {
	if ix == nil || ix.db == nil {
		return nil
	}
	return ix.db.Close()
}

func LangForPath(path string) string {
	ext := strings.ToLower(filepath.Ext(path))
	switch ext {
	case ".ts", ".tsx", ".mts", ".cts":
		return "typescript"
	case ".js", ".jsx", ".mjs", ".cjs":
		return "javascript"
	case ".cs":
		return "csharp"
	case ".go":
		return "go"
	case ".py":
		return "python"
	case ".json":
		return "json"
	case ".md":
		return "markdown"
	case ".toml":
		return "toml"
	case ".yml", ".yaml":
		return "yaml"
	}
	return "text"
}

// Update incrementally refreshes the index from the working tree, including
// untracked and uncommitted files (§6).
func (ix *Index) Update() (Stats, error) {
	st := Stats{}
	list, err := ix.w.ListFiles()
	if err != nil {
		return st, err
	}
	type row struct {
		hash  string
		size  int64
		mtime int64
	}
	existing := map[string]row{}
	rows, err := ix.db.Query(`SELECT path, hash, size, mtime FROM files`)
	if err != nil {
		return st, err
	}
	for rows.Next() {
		var p string
		var r row
		if err := rows.Scan(&p, &r.hash, &r.size, &r.mtime); err == nil {
			existing[p] = r
		}
	}
	rows.Close()
	seen := map[string]bool{}
	tx, err := ix.db.Begin()
	if err != nil {
		return st, err
	}
	defer tx.Rollback()
	delFile, _ := tx.Prepare(`DELETE FROM files WHERE path=?`)
	delSyms, _ := tx.Prepare(`DELETE FROM symbols WHERE file=?`)
	insFile, _ := tx.Prepare(`INSERT OR REPLACE INTO files(path,hash,size,mtime,lang,content) VALUES(?,?,?,?,?,?)`)
	insSym, _ := tx.Prepare(`INSERT OR REPLACE INTO symbols(file,name,kind,line,end_line,signature,container,lang) VALUES(?,?,?,?,?,?,?,?)`)
	for _, rel := range list {
		abs, err := ix.w.SafeJoin(rel)
		if err != nil {
			continue
		}
		fi, err := os.Stat(abs)
		if err != nil || !fi.Mode().IsRegular() || fi.Size() > 1024*1024 {
			continue
		}
		seen[rel] = true
		st.Scanned++
		if old, ok := existing[rel]; ok && old.size == fi.Size() && old.mtime == fi.ModTime().UnixNano() {
			continue
		}
		data, err := os.ReadFile(abs)
		if err != nil || store.IsBinary(data) {
			continue
		}
		hash := store.HashBytes(data)
		if old, ok := existing[rel]; ok && old.hash == hash {
			// Metadata changed but content did not; keep symbols.
			_, _ = insFile.Exec(rel, hash, fi.Size(), fi.ModTime().UnixNano(), LangForPath(rel), string(data))
			continue
		}
		lang := LangForPath(rel)
		_, _ = insFile.Exec(rel, hash, fi.Size(), fi.ModTime().UnixNano(), lang, string(data))
		_, _ = delSyms.Exec(rel)
		syms := ExtractSymbols(rel, string(data), lang)
		for _, s := range syms {
			_, _ = insSym.Exec(s.File, s.Name, s.Kind, s.Line, s.EndLine, s.Signature, s.Container, s.Lang)
		}
		st.Updated++
		st.Symbols += len(syms)
	}
	for p := range existing {
		if !seen[p] {
			_, _ = delFile.Exec(p)
			_, _ = delSyms.Exec(p)
			st.Removed++
		}
	}
	if err := tx.Commit(); err != nil {
		return st, err
	}
	_ = ix.db.QueryRow(`SELECT COUNT(*) FROM files`).Scan(&st.Files)
	return st, nil
}

// Resync forces a full rebuild (admin reindex).
func (ix *Index) Resync() (Stats, error) {
	if _, err := ix.db.Exec(`DELETE FROM files; DELETE FROM symbols;`); err != nil {
		return Stats{}, err
	}
	return ix.Update()
}

func (ix *Index) FindSymbols(name string) ([]Symbol, error) {
	rows, err := ix.db.Query(`SELECT file,name,kind,line,end_line,COALESCE(signature,''),COALESCE(container,''),COALESCE(lang,'') FROM symbols WHERE lower(name)=lower(?) ORDER BY file,line`, name)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Symbol
	for rows.Next() {
		var s Symbol
		if err := rows.Scan(&s.File, &s.Name, &s.Kind, &s.Line, &s.EndLine, &s.Signature, &s.Container, &s.Lang); err == nil {
			out = append(out, s)
		}
	}
	return out, nil
}

func (ix *Index) SearchSymbols(q string, limit int) ([]Symbol, error) {
	rows, err := ix.db.Query(`SELECT file,name,kind,line,end_line,COALESCE(signature,''),COALESCE(container,''),COALESCE(lang,'') FROM symbols WHERE lower(name) LIKE '%'||lower(?)||'%' ORDER BY CASE WHEN lower(name)=lower(?) THEN 0 ELSE 1 END, file, line LIMIT ?`, q, q, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Symbol
	for rows.Next() {
		var s Symbol
		if err := rows.Scan(&s.File, &s.Name, &s.Kind, &s.Line, &s.EndLine, &s.Signature, &s.Container, &s.Lang); err == nil {
			out = append(out, s)
		}
	}
	return out, nil
}

func (ix *Index) FileSymbols(path string) ([]Symbol, error) {
	rows, err := ix.db.Query(`SELECT file,name,kind,line,end_line,COALESCE(signature,''),COALESCE(container,''),COALESCE(lang,'') FROM symbols WHERE file=? ORDER BY line`, path)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Symbol
	for rows.Next() {
		var s Symbol
		if err := rows.Scan(&s.File, &s.Name, &s.Kind, &s.Line, &s.EndLine, &s.Signature, &s.Container, &s.Lang); err == nil {
			out = append(out, s)
		}
	}
	return out, nil
}

// Search performs deterministic text search grouped by file.
func (ix *Index) Search(query string, limit int) ([]Hit, error) {
	q := strings.TrimSpace(query)
	if q == "" {
		return nil, nil
	}
	ascii := isASCII(q)
	pattern := "%" + strings.ToLower(q) + "%"
	var rows *sql.Rows
	var err error
	if ascii {
		rows, err = ix.db.Query(`SELECT path, content FROM files WHERE lower(content) LIKE ? ORDER BY path`, pattern)
	} else {
		rows, err = ix.db.Query(`SELECT path, content FROM files ORDER BY path`)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var hits []Hit
	ql := strings.ToLower(q)
	for rows.Next() {
		var path, content string
		if err := rows.Scan(&path, &content); err != nil {
			continue
		}
		lines := strings.Split(strings.ReplaceAll(content, "\r\n", "\n"), "\n")
		for i, line := range lines {
			if strings.Contains(strings.ToLower(line), ql) {
				hits = append(hits, Hit{Path: path, Line: i + 1, Text: strings.TrimSpace(line), Match: "text"})
				if len(hits) >= limit*5 {
					break
				}
			}
		}
		if len(hits) >= limit*5 {
			break
		}
	}
	if len(hits) > limit {
		hits = hits[:limit]
	}
	return hits, nil
}

func isASCII(s string) bool {
	for _, r := range s {
		if r > 127 {
			return false
		}
	}
	return true
}

// ReadLines returns 1-based lines of a file with normalized line endings.
func ReadLines(data []byte) []string {
	return strings.Split(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n")
}

var (
	tsTypeRe   = regexp.MustCompile(`^\s*(?:export\s+)?(?:default\s+)?(?:declare\s+)?(?:abstract\s+)?(class|interface|type|enum)\s+([A-Za-z_$][\w$]*)`)
	tsFuncRe   = regexp.MustCompile(`^\s*(?:export\s+)?(?:default\s+)?(?:async\s+)?function\s*\*?\s*([A-Za-z_$][\w$]*)\s*\(`)
	tsArrowRe  = regexp.MustCompile(`^\s*(?:export\s+)?(?:const|let|var)\s+([A-Za-z_$][\w$]*)\s*(?::[^=]+)?=\s*(?:async\s*)?(?:\([^)]*\)|[A-Za-z_$][\w$]*)\s*=>`)
	tsMethodRe = regexp.MustCompile(`^(\s+)(?:(?:public|private|protected|static|async|readonly|override|get|set)\s+)*([A-Za-z_$][\w$]*)\s*\([^;{}]*\)\s*(?::\s*[^={]+)?\{`)
	csTypeRe   = regexp.MustCompile(`^\s*(?:(?:public|private|protected|internal|static|sealed|abstract|partial|readonly|ref|unsafe|file)\s+)*(class|interface|struct|record|enum)\s+([A-Za-z_]\w*)`)
	csMethodRe = regexp.MustCompile(`^\s*(?:(?:public|private|protected|internal|static|virtual|override|async|sealed|abstract|extern|new|unsafe|partial)\s+)+([A-Za-z_][\w<>\[\],.?]*)\s+([A-Za-z_]\w*)\s*\(([^)]*)\)`)
	csCtorRe   = regexp.MustCompile(`^\s*(?:(?:public|private|protected|internal|static)\s+)+([A-Z]\w*)\s*\(([^)]*)\)`)
	csPropRe   = regexp.MustCompile(`^\s*(?:(?:public|private|protected|internal|static|virtual|override|required|new)\s+)+([A-Za-z_][\w<>\[\],.?]*)\s+([A-Za-z_]\w*)\s*\{\s*get`)
)

var controlWords = map[string]bool{"if": true, "for": true, "foreach": true, "while": true, "switch": true, "catch": true, "using": true, "lock": true, "return": true, "new": true, "sizeof": true, "typeof": true, "nameof": true, "throw": true, "else": true, "do": true, "try": true, "finally": true}

// ExtractSymbols is a deterministic, syntactic declaration extractor. It
// deliberately reports syntactic matches, not confirmed semantic dependencies
// (§7).
func ExtractSymbols(file, content, lang string) []Symbol {
	lines := ReadLines([]byte(content))
	var out []Symbol
	switch lang {
	case "typescript", "javascript":
		out = extractTS(file, lines, lang)
	case "csharp":
		out = extractCS(file, lines, lang)
	}
	return out
}

func stripLineComment(s string) string {
	if idx := strings.Index(s, "//"); idx >= 0 {
		return s[:idx]
	}
	return s
}

func findBlockEnd(lines []string, start int) int {
	// Find the opening body brace within a few lines, then balance braces.
	// Use the last '{' on the declaration line so default parameters such as
	// `options = {}` do not terminate the range prematurely.
	open := -1
	for i := start; i < len(lines) && i < start+4; i++ {
		line := stripLineComment(lines[i])
		if idx := strings.LastIndex(line, "{"); idx >= 0 {
			if semi := strings.LastIndex(line, ";"); semi > idx {
				return start + 1
			}
			open = i
			break
		}
		if strings.Contains(line, ";") && !strings.Contains(line, "{") {
			return start + 1
		}
	}
	if open < 0 {
		return start + 1
	}
	depth := 0
	for i := open; i < len(lines); i++ {
		line := stripLineComment(lines[i])
		if i == open {
			// Ignore braces before the last '{' (default values in params).
			if idx := strings.LastIndex(line, "{"); idx >= 0 {
				line = line[idx:]
			}
		}
		inStr := rune(0)
		escaped := false
		for _, r := range line {
			if inStr != 0 {
				if escaped {
					escaped = false
					continue
				}
				if r == '\\' {
					escaped = true
					continue
				}
				if r == inStr {
					inStr = 0
				}
				continue
			}
			if r == '"' || r == '\'' || r == '`' {
				inStr = r
				continue
			}
			if r == '{' {
				depth++
			} else if r == '}' {
				depth--
				if depth == 0 {
					return i + 1
				}
			}
		}
	}
	return len(lines)
}

func extractTS(file string, lines []string, lang string) []Symbol {
	var out []Symbol
	type span struct {
		name       string
		start, end int
	}
	var classes []span
	for i, raw := range lines {
		line := stripLineComment(raw)
		if m := tsTypeRe.FindStringSubmatch(line); m != nil {
			end := findBlockEnd(lines, i)
			kind := m[1]
			if kind == "type" {
				kind = "type"
			}
			out = append(out, Symbol{File: file, Name: m[2], Kind: kind, Line: i + 1, EndLine: end, Signature: strings.TrimSpace(line), Lang: lang})
			if m[1] == "class" || m[1] == "interface" {
				classes = append(classes, span{name: m[2], start: i + 1, end: end})
			}
			continue
		}
		if m := tsFuncRe.FindStringSubmatch(line); m != nil {
			end := findBlockEnd(lines, i)
			out = append(out, Symbol{File: file, Name: m[1], Kind: "function", Line: i + 1, EndLine: end, Signature: strings.TrimSpace(line), Lang: lang})
			continue
		}
		if m := tsArrowRe.FindStringSubmatch(line); m != nil {
			end := findBlockEnd(lines, i)
			out = append(out, Symbol{File: file, Name: m[1], Kind: "function", Line: i + 1, EndLine: end, Signature: strings.TrimSpace(line), Lang: lang})
			continue
		}
		if m := tsMethodRe.FindStringSubmatch(line); m != nil {
			indent := len(strings.ReplaceAll(m[1], "\t", "  "))
			name := m[2]
			if controlWords[name] || name == "function" || indent == 0 {
				continue
			}
			end := findBlockEnd(lines, i)
			container := ""
			for _, c := range classes {
				if i+1 > c.start && i+1 <= c.end {
					container = c.name
				}
			}
			if container == "" {
				// Indented method outside a known class (e.g. object literal): keep with empty container.
			}
			out = append(out, Symbol{File: file, Name: name, Kind: "method", Line: i + 1, EndLine: end, Signature: strings.TrimSpace(line), Container: container, Lang: lang})
		}
	}
	return out
}

func extractCS(file string, lines []string, lang string) []Symbol {
	var out []Symbol
	type span struct {
		name       string
		start, end int
	}
	var types []span
	for i, raw := range lines {
		line := stripLineComment(raw)
		if m := csTypeRe.FindStringSubmatch(line); m != nil {
			end := findBlockEnd(lines, i)
			out = append(out, Symbol{File: file, Name: m[2], Kind: m[1], Line: i + 1, EndLine: end, Signature: strings.TrimSpace(line), Lang: lang})
			types = append(types, span{name: m[2], start: i + 1, end: end})
			continue
		}
		if m := csMethodRe.FindStringSubmatch(line); m != nil {
			name := m[2]
			if controlWords[name] || controlWords[strings.ToLower(name)] {
				continue
			}
			// Skip declarations that look like constructors or local statements.
			end := findBlockEnd(lines, i)
			container := ""
			for _, c := range types {
				if i+1 > c.start && i+1 <= c.end {
					container = c.name
				}
			}
			out = append(out, Symbol{File: file, Name: name, Kind: "method", Line: i + 1, EndLine: end, Signature: strings.TrimSpace(line), Container: container, Lang: lang})
			continue
		}
		if m := csCtorRe.FindStringSubmatch(line); m != nil {
			end := findBlockEnd(lines, i)
			container := ""
			for _, c := range types {
				if i+1 > c.start && i+1 <= c.end && c.name == m[1] {
					container = c.name
				}
			}
			if container == "" {
				continue
			}
			out = append(out, Symbol{File: file, Name: m[1], Kind: "constructor", Line: i + 1, EndLine: end, Signature: strings.TrimSpace(line), Container: container, Lang: lang})
			continue
		}
		if m := csPropRe.FindStringSubmatch(line); m != nil {
			out = append(out, Symbol{File: file, Name: m[2], Kind: "property", Line: i + 1, EndLine: i + 1, Signature: strings.TrimSpace(line), Lang: lang})
		}
	}
	return out
}

// ResolveSymbols returns symbol locations for a ref like path#name.
func (ix *Index) ResolveSymbols(rel, name string) ([]Symbol, error) {
	all, err := ix.FileSymbols(rel)
	if err != nil {
		return nil, err
	}
	var out []Symbol
	for _, s := range all {
		if s.Name == name {
			out = append(out, s)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Line < out[j].Line })
	return out, nil
}

func (ix *Index) FileHash(path string) (string, error) {
	var h string
	err := ix.db.QueryRow(`SELECT hash FROM files WHERE path=?`, path).Scan(&h)
	if errors.Is(err, sql.ErrNoRows) {
		return "", model.NewError(model.ErrStale, "file is not indexed: "+path, "Refresh the index with inspect or reindex.", true, nil)
	}
	return h, err
}

func (ix *Index) AllFiles() ([]string, error) {
	rows, err := ix.db.Query(`SELECT path FROM files ORDER BY path`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var p string
		if err := rows.Scan(&p); err == nil {
			out = append(out, p)
		}
	}
	return out, nil
}

// StaleError formats a STALE_SOURCE error.
func StaleError(reason string, details map[string]any) *model.Error {
	return model.NewError(model.ErrStale, reason, "Refresh the excerpt with inspect; the source changed since the cursor was issued.", true, details)
}

func FormatRef(s Symbol) string {
	if s.Container != "" {
		return fmt.Sprintf("%s#%s.%s", s.File, s.Container, s.Name)
	}
	return fmt.Sprintf("%s#%s", s.File, s.Name)
}
