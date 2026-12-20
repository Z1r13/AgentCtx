package store

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/Z1r13/AgentCtx/internal/model"
)

type KnowledgeEntry struct {
	ID           string   `json:"id"`
	Statement    string   `json:"statement"`
	Kind         string   `json:"kind"`
	Status       string   `json:"status"`
	Scope        string   `json:"scope,omitempty"`
	Origin       string   `json:"origin,omitempty"`
	Refs         []string `json:"refs,omitempty"`
	SourceHash   string   `json:"source_hash,omitempty"`
	Verified     string   `json:"verified,omitempty"`
	SupersededBy string   `json:"superseded_by,omitempty"`
	Path         string   `json:"path"`
	Line         int      `json:"line,omitempty"`
	Stale        bool     `json:"stale,omitempty"`
	Freshness    string   `json:"freshness,omitempty"`
	Body         string   `json:"-"`
}

var headingRe = regexp.MustCompile(`^##\s+(?:([A-Z][A-Z0-9-]*)\s*[:—-]\s*)?(.+)$`)

// ProjectConstraints reads durable project-level constraints from
// .ai/project.md. They are separate from global user preferences (§6).
func (w *Workspace) ProjectConstraints() []string {
	b, err := os.ReadFile(filepath.Join(w.AIDir, "project.md"))
	if err != nil {
		return nil
	}
	text := strings.ReplaceAll(string(b), "\r\n", "\n")
	var out []string
	inSection := false
	for _, line := range strings.Split(text, "\n") {
		t := strings.TrimSpace(line)
		if strings.HasPrefix(t, "## ") {
			title := strings.ToLower(strings.TrimSpace(strings.TrimPrefix(t, "## ")))
			inSection = title == "ограничения" || title == "ограничение" || title == "constraints" || title == "правила" || title == "rules"
			continue
		}
		if inSection {
			if strings.HasPrefix(t, "- ") || strings.HasPrefix(t, "* ") {
				v := strings.TrimSpace(strings.TrimPrefix(strings.TrimPrefix(t, "- "), "* "))
				if v != "" {
					out = append(out, v)
				}
			}
		}
	}
	return out
}

// LoadKnowledge parses .ai/memory/*.md entries. Unparseable parts are kept as
// free-form notes; files are never rewritten by reads.
func (w *Workspace) LoadKnowledge() ([]KnowledgeEntry, error) {
	dir := w.MemoryDir()
	entries, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []KnowledgeEntry
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".md") {
			continue
		}
		abs := filepath.Join(dir, e.Name())
		raw, err := os.ReadFile(abs)
		if err != nil {
			continue
		}
		scopeDefault := strings.TrimSuffix(e.Name(), ".md")
		parsed := parseKnowledgeFile(w, w.Rel(abs), scopeDefault, string(raw))
		out = append(out, parsed...)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].ID != out[j].ID {
			return out[i].ID < out[j].ID
		}
		return out[i].Path < out[j].Path
	})
	return out, nil
}

func parseKnowledgeFile(w *Workspace, rel, scopeDefault, raw string) []KnowledgeEntry {
	text := strings.ReplaceAll(raw, "\r\n", "\n")
	lines := strings.Split(text, "\n")
	// Skip YAML front matter if present.
	start := 0
	if len(lines) > 0 && strings.TrimSpace(lines[0]) == "---" {
		for i := 1; i < len(lines); i++ {
			if strings.TrimSpace(lines[i]) == "---" {
				start = i + 1
				break
			}
		}
	}
	var out []KnowledgeEntry
	var cur *KnowledgeEntry
	var bodyLines []string
	flush := func() {
		if cur == nil {
			return
		}
		cur.Body = strings.TrimSpace(strings.Join(bodyLines, "\n"))
		if cur.Statement == "" {
			cur.Statement = cur.Body
		}
		cur.Freshness, cur.Stale = w.knowledgeFreshness(cur)
		out = append(out, *cur)
		cur = nil
		bodyLines = nil
	}
	for i := start; i < len(lines); i++ {
		line := lines[i]
		trim := strings.TrimSpace(line)
		if strings.HasPrefix(trim, "## ") {
			flush()
			m := headingRe.FindStringSubmatch(trim)
			if m == nil {
				continue
			}
			cur = &KnowledgeEntry{ID: m[1], Statement: strings.TrimSpace(m[2]), Scope: scopeDefault, Status: "confirmed", Kind: "fact", Path: rel, Line: i + 1}
			continue
		}
		if cur == nil {
			continue
		}
		if strings.HasPrefix(trim, "- ") {
			kv := strings.TrimPrefix(trim, "- ")
			if idx := strings.Index(kv, ":"); idx > 0 {
				key := strings.ToLower(strings.TrimSpace(kv[:idx]))
				val := strings.TrimSpace(kv[idx+1:])
				switch key {
				case "kind":
					cur.Kind = val
				case "status":
					cur.Status = val
				case "scope":
					cur.Scope = val
				case "origin":
					cur.Origin = val
				case "refs":
					cur.Refs = splitRefs(val)
				case "source_hash", "hash":
					cur.SourceHash = val
				case "verified", "checked":
					cur.Verified = val
				case "superseded_by", "replaced_by":
					cur.SupersededBy = val
				case "statement":
					cur.Statement = val
				default:
					bodyLines = append(bodyLines, line)
				}
				continue
			}
		}
		bodyLines = append(bodyLines, line)
	}
	flush()
	return out
}

func splitRefs(s string) []string {
	s = strings.TrimSpace(s)
	s = strings.TrimPrefix(s, "[")
	s = strings.TrimSuffix(s, "]")
	parts := strings.FieldsFunc(s, func(r rune) bool { return r == ',' || r == ' ' })
	var out []string
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p != "" {
			out = append(out, p)
		}
	}
	return out
}

func (w *Workspace) knowledgeFreshness(e *KnowledgeEntry) (string, bool) {
	if len(e.Refs) == 0 {
		return "unverified", false
	}
	changed := false
	missing := false
	for _, ref := range e.Refs {
		path := ref
		if idx := strings.Index(path, "#"); idx >= 0 {
			path = path[:idx]
		}
		if path == "" {
			continue
		}
		h, err := w.HashFile(path)
		if err != nil {
			missing = true
			continue
		}
		if e.SourceHash != "" {
			want := e.SourceHash
			if strings.Contains(want, ",") {
				// Multiple hashes are not compared strictly.
				continue
			}
			if h != want {
				changed = true
			}
		}
	}
	if missing || changed {
		return "stale", true
	}
	if e.SourceHash == "" {
		return "unverified", false
	}
	return "fresh", false
}

// Decisions reads .ai/decisions/*.md as searchable decision records.
func (w *Workspace) LoadDecisions() []KnowledgeEntry {
	dir := w.DecisionsDir()
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var out []KnowledgeEntry
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".md") {
			continue
		}
		abs := filepath.Join(dir, e.Name())
		raw, err := os.ReadFile(abs)
		if err != nil {
			continue
		}
		text := strings.ReplaceAll(string(raw), "\r\n", "\n")
		id := strings.TrimSuffix(e.Name(), ".md")
		title := id
		lines := strings.Split(text, "\n")
		start := 0
		if len(lines) > 0 && strings.TrimSpace(lines[0]) == "---" {
			for i := 1; i < len(lines); i++ {
				if strings.TrimSpace(lines[i]) == "---" {
					start = i + 1
					break
				}
			}
		}
		for i := start; i < len(lines); i++ {
			t := strings.TrimSpace(lines[i])
			if strings.HasPrefix(t, "# ") {
				title = strings.TrimSpace(strings.TrimPrefix(t, "# "))
				break
			}
		}
		body := strings.TrimSpace(strings.Join(lines[start:], "\n"))
		out = append(out, KnowledgeEntry{ID: id, Statement: title, Kind: "decision", Status: "confirmed", Path: w.Rel(abs), Freshness: "unverified", Body: body})
	}
	return out
}

// AppendKnowledge appends a knowledge entry to .ai/memory/<scope>.md,
// preserving existing content. Exact duplicate statements are skipped and the
// new provenance is kept as a note (§6 dedupe).
func (w *Workspace) AppendKnowledge(e KnowledgeEntry) (bool, error) {
	if e.ID == "" {
		e.ID = "K-" + randomHex(4)
	}
	if e.Scope == "" {
		e.Scope = "general"
	}
	if e.Status == "" {
		e.Status = "candidate"
	}
	if e.Kind == "" {
		e.Kind = "fact"
	}
	if e.Statement == "" {
		return false, model.NewError(model.ErrInvalid, "knowledge statement is required", "Pass statement text.", false, nil)
	}
	scope := regexp.MustCompile(`[^A-Za-z0-9._-]+`).ReplaceAllString(e.Scope, "_")
	path := filepath.Join(w.MemoryDir(), scope+".md")
	if err := os.MkdirAll(w.MemoryDir(), 0o755); err != nil {
		return false, err
	}
	existing, _ := os.ReadFile(path)
	// Dedupe: identical statement in the same scope is not duplicated; the
	// existing provenance is preserved (§6).
	if len(existing) > 0 {
		text := strings.ReplaceAll(string(existing), "\r\n", "\n")
		for _, line := range strings.Split(text, "\n") {
			t := strings.TrimSpace(line)
			if strings.HasPrefix(t, "## ") {
				stmt := strings.TrimSpace(strings.TrimPrefix(t, "## "))
				if idx := strings.Index(stmt, ":"); idx > 0 && !strings.Contains(stmt[:idx], " ") {
					stmt = strings.TrimSpace(stmt[idx+1:])
				}
				if strings.EqualFold(strings.TrimSpace(stmt), strings.TrimSpace(e.Statement)) {
					return false, nil
				}
			}
		}
	}
	var b strings.Builder
	if len(existing) == 0 {
		b.WriteString("---\nschema: 1\nscope: " + scope + "\n---\n\n# Memory: " + scope + "\n")
	} else {
		b.Write(existing)
		if !strings.HasSuffix(string(existing), "\n") {
			b.WriteString("\n")
		}
	}
	b.WriteString("\n## " + e.ID + ": " + e.Statement + "\n")
	b.WriteString("- kind: " + e.Kind + "\n")
	b.WriteString("- status: " + e.Status + "\n")
	if e.Origin != "" {
		b.WriteString("- origin: " + e.Origin + "\n")
	}
	b.WriteString("- scope: " + e.Scope + "\n")
	if len(e.Refs) > 0 {
		b.WriteString("- refs: " + strings.Join(e.Refs, ", ") + "\n")
	}
	if e.SourceHash != "" {
		b.WriteString("- source_hash: " + e.SourceHash + "\n")
	}
	if e.Verified != "" {
		b.WriteString("- verified: " + e.Verified + "\n")
	}
	return true, WriteFileAtomic(path, []byte(b.String()), 0o644)
}
