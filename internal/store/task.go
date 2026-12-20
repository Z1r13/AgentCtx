package store

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/Z1r13/AgentCtx/internal/model"
)

var (
	sectionConstraints = []string{"Ограничение", "Ограничения", "Constraints", "Constraint"}
	sectionAcceptance  = []string{"Приёмка", "Acceptance"}
	sectionState       = []string{"Состояние", "State"}
	sectionNext        = []string{"Дальше", "Next"}
	sectionChecks      = []string{"Проверки", "Checks"}
	sectionRefs        = []string{"Ссылки", "Refs"}
	acceptLineRe       = regexp.MustCompile(`^\s*[-*]\s*\[([ xX])\]\s*(.*)$`)
	acceptIDRe         = regexp.MustCompile(`^(C\d+|[A-Z][A-Z0-9_-]{0,11}):\s+(.*)$`)
)

func matchAny(title string, list []string) bool {
	t := strings.TrimSpace(strings.ToLower(title))
	for _, v := range list {
		if t == strings.ToLower(v) {
			return true
		}
	}
	return false
}

// ParseTaskCard parses a Markdown task card with minimal YAML front matter.
// The original bytes are never modified on parse errors.
func ParseTaskCard(raw []byte, relPath string) (*model.Task, error) {
	rawHash := HashBytes(raw)
	text := strings.ReplaceAll(string(raw), "\r\n", "\n")
	if strings.HasPrefix(text, "\ufeff") {
		text = strings.TrimPrefix(text, "\ufeff")
	}
	if !strings.HasPrefix(text, "---\n") {
		return nil, model.NewError(model.ErrCorrupt, "task card has no YAML front matter opening '---' at line 1", "Repair the card or restore it from git; the file was left untouched.", false, map[string]any{"path": relPath, "line": 1})
	}
	rest := text[4:]
	end := strings.Index(rest, "\n---\n")
	if end < 0 {
		if strings.HasSuffix(rest, "\n---") {
			end = len(rest) - 4
		} else {
			return nil, model.NewError(model.ErrCorrupt, "task card front matter is not closed with '---'", "Repair the card; the file was left untouched.", false, map[string]any{"path": relPath})
		}
	}
	fmText := rest[:end]
	body := ""
	if end+5 <= len(rest) {
		body = rest[end+5:]
	}
	var fm map[string]any
	if err := yaml.Unmarshal([]byte(fmText), &fm); err != nil {
		line := 0
		if le, ok := err.(*yaml.TypeError); ok && len(le.Errors) > 0 {
			_ = le
		}
		return nil, model.NewError(model.ErrCorrupt, "task card YAML front matter is invalid: "+err.Error(), "Fix the YAML front matter; the file was left untouched.", false, map[string]any{"path": relPath, "line": line})
	}
	if fm == nil {
		return nil, model.NewError(model.ErrCorrupt, "task card front matter is empty", "Restore schema, id, rev and status; the file was left untouched.", false, map[string]any{"path": relPath})
	}
	t := &model.Task{Path: relPath, Hash: rawHash, ExtraFM: map[string]any{}}
	if v, ok := intValue(fm["schema"]); ok {
		t.Schema = v
	}
	if t.Schema == 0 {
		return nil, model.NewError(model.ErrCorrupt, "task card has no schema version", "Add `schema: 1` to the front matter.", false, map[string]any{"path": relPath})
	}
	if t.Schema > model.SchemaVersion {
		return nil, model.NewError(model.ErrFormat, fmt.Sprintf("task card schema %d is newer than supported schema %d", t.Schema, model.SchemaVersion), "Update AgentCtx or migrate the card; the file was left untouched.", false, map[string]any{"path": relPath, "found": t.Schema, "supported": model.SchemaVersion})
	}
	t.ID, _ = fm["id"].(string)
	if strings.TrimSpace(t.ID) == "" {
		return nil, model.NewError(model.ErrCorrupt, "task card has no id", "Add a unique id to the front matter.", false, map[string]any{"path": relPath})
	}
	if v, ok := intValue(fm["rev"]); ok {
		t.Rev = v
	}
	if t.Rev < 1 {
		return nil, model.NewError(model.ErrCorrupt, "task card rev must be >= 1", "Set a positive rev in the front matter.", false, map[string]any{"path": relPath})
	}
	t.Status, _ = fm["status"].(string)
	if !model.ValidStatus(t.Status) {
		return nil, model.NewError(model.ErrCorrupt, "task card has invalid status: "+t.Status, "Use one of: "+strings.Join(model.Statuses, ", "), false, map[string]any{"path": relPath})
	}
	t.Scope = stringList(fm["scope"])
	t.DependsOn = stringList(fm["depends_on"])
	t.LastRequest, _ = fm["last_request"].(string)
	t.LastFp, _ = fm["last_fp"].(string)
	t.CheckpointHash, _ = fm["checkpoint_hash"].(string)
	known := map[string]bool{"schema": true, "id": true, "rev": true, "status": true, "scope": true, "depends_on": true, "last_request": true, "last_fp": true, "checkpoint_hash": true}
	for k, v := range fm {
		if !known[k] {
			t.ExtraFM[k] = v
		}
	}
	parseBody(t, body)
	return t, nil
}

func intValue(v any) (int, bool) {
	switch n := v.(type) {
	case int:
		return n, true
	case int64:
		return int(n), true
	case uint64:
		return int(n), true
	case float64:
		return int(n), true
	default:
		return 0, false
	}
}

func stringList(v any) []string {
	if v == nil {
		return nil
	}
	switch s := v.(type) {
	case []any:
		out := make([]string, 0, len(s))
		for _, x := range s {
			if str, ok := x.(string); ok && strings.TrimSpace(str) != "" {
				out = append(out, str)
			}
		}
		return out
	case []string:
		return s
	case string:
		if strings.TrimSpace(s) == "" {
			return nil
		}
		return []string{s}
	}
	return nil
}

func parseBody(t *model.Task, body string) {
	lines := strings.Split(body, "\n")
	var sections []model.Section
	var cur *model.Section
	for _, line := range lines {
		trim := strings.TrimSpace(line)
		if strings.HasPrefix(trim, "# ") && t.Goal == "" && len(sections) == 0 {
			t.Goal = strings.TrimSpace(strings.TrimPrefix(trim, "# "))
			continue
		}
		if strings.HasPrefix(trim, "## ") {
			title := strings.TrimSpace(strings.TrimPrefix(trim, "## "))
			sections = append(sections, model.Section{Title: title})
			cur = &sections[len(sections)-1]
			continue
		}
		if cur != nil {
			if cur.Body != "" {
				cur.Body += "\n"
			}
			cur.Body += line
		}
	}
	for i := range sections {
		sections[i].Body = strings.TrimSpace(sections[i].Body)
	}
	t.Sections = sections
	auto := 0
	used := map[string]bool{}
	for _, s := range sections {
		switch {
		case matchAny(s.Title, sectionConstraints):
			t.Constraints = parseListLines(s.Body)
		case matchAny(s.Title, sectionAcceptance):
			for _, line := range strings.Split(s.Body, "\n") {
				m := acceptLineRe.FindStringSubmatch(line)
				if m == nil {
					if strings.TrimSpace(line) != "" && len(t.Acceptance) > 0 {
						last := &t.Acceptance[len(t.Acceptance)-1]
						last.Text += " " + strings.TrimSpace(line)
					}
					continue
				}
				done := strings.EqualFold(m[1], "x")
				text := strings.TrimSpace(m[2])
				id := ""
				if im := acceptIDRe.FindStringSubmatch(text); im != nil {
					id = im[1]
					text = im[2]
				}
				if id == "" {
					for {
						auto++
						id = fmt.Sprintf("C%d", auto)
						if !used[id] {
							break
						}
					}
				}
				if used[id] {
					// Duplicate ID in a hand-edited card: keep text, make ID unique.
					for i := 1; ; i++ {
						cand := fmt.Sprintf("%s_%d", id, i)
						if !used[cand] {
							id = cand
							break
						}
					}
				}
				used[id] = true
				t.Acceptance = append(t.Acceptance, model.Criterion{ID: id, Text: text, Done: done})
			}
		case matchAny(s.Title, sectionState):
			t.State = s.Body
		case matchAny(s.Title, sectionNext):
			t.Next = s.Body
		case matchAny(s.Title, sectionChecks):
			if s.Body != "" {
				t.Checks = strings.Split(s.Body, "\n")
			}
		case matchAny(s.Title, sectionRefs):
			t.Refs = parseListLines(s.Body)
		}
	}
}

func parseListLines(body string) []string {
	var out []string
	for _, line := range strings.Split(body, "\n") {
		trim := strings.TrimSpace(line)
		if trim == "" {
			continue
		}
		trim = strings.TrimPrefix(trim, "- ")
		trim = strings.TrimPrefix(trim, "* ")
		trim = strings.TrimSpace(trim)
		if trim == "" {
			continue
		}
		out = append(out, trim)
	}
	return out
}

// RenderTaskCard serializes a task card, preserving unknown front matter keys
// and unfamiliar sections (§6).
func RenderTaskCard(t *model.Task) []byte {
	var b strings.Builder
	b.WriteString("---\n")
	root := &yaml.Node{Kind: yaml.MappingNode}
	addKV := func(k string, v any) {
		kn := &yaml.Node{Kind: yaml.ScalarNode, Value: k}
		vn := &yaml.Node{}
		_ = vn.Encode(v)
		root.Content = append(root.Content, kn, vn)
	}
	addKV("schema", model.SchemaVersion)
	addKV("id", t.ID)
	addKV("rev", t.Rev)
	addKV("status", t.Status)
	if len(t.Scope) > 0 {
		root.Content = append(root.Content, &yaml.Node{Kind: yaml.ScalarNode, Value: "scope"}, flowSeq(t.Scope))
	} else {
		root.Content = append(root.Content, &yaml.Node{Kind: yaml.ScalarNode, Value: "scope"}, flowSeq(nil))
	}
	if len(t.DependsOn) > 0 {
		root.Content = append(root.Content, &yaml.Node{Kind: yaml.ScalarNode, Value: "depends_on"}, flowSeq(t.DependsOn))
	} else {
		root.Content = append(root.Content, &yaml.Node{Kind: yaml.ScalarNode, Value: "depends_on"}, flowSeq(nil))
	}
	if t.LastRequest != "" {
		addKV("last_request", t.LastRequest)
		addKV("last_fp", t.LastFp)
	}
	if t.CheckpointHash != "" {
		addKV("checkpoint_hash", t.CheckpointHash)
	}
	extraKeys := make([]string, 0, len(t.ExtraFM))
	for k := range t.ExtraFM {
		extraKeys = append(extraKeys, k)
	}
	sort.Strings(extraKeys)
	for _, k := range extraKeys {
		addKV(k, t.ExtraFM[k])
	}
	enc := yaml.NewEncoder(&b)
	enc.SetIndent(2)
	_ = enc.Encode(root)
	_ = enc.Close()
	b.WriteString("---\n\n")
	goal := t.Goal
	if strings.TrimSpace(goal) == "" {
		goal = t.ID
	}
	b.WriteString("# " + strings.ReplaceAll(goal, "\n", " ") + "\n")
	written := map[string]bool{}
	writeSection := func(title, body string) {
		b.WriteString("\n## " + title + "\n")
		if body != "" {
			b.WriteString(body + "\n")
		}
	}
	// Preserve original order for existing sections; unknown sections are
	// emitted verbatim, known ones are regenerated from fields.
	for _, s := range t.Sections {
		switch {
		case matchAny(s.Title, sectionConstraints):
			if len(t.Constraints) > 0 {
				writeSection(s.Title, renderList(t.Constraints))
				written["constraints"] = true
			}
		case matchAny(s.Title, sectionAcceptance):
			if len(t.Acceptance) > 0 {
				writeSection(s.Title, renderAcceptance(t.Acceptance))
				written["acceptance"] = true
			}
		case matchAny(s.Title, sectionState):
			if strings.TrimSpace(t.State) != "" {
				writeSection(s.Title, strings.TrimSpace(t.State))
				written["state"] = true
			}
		case matchAny(s.Title, sectionNext):
			if strings.TrimSpace(t.Next) != "" {
				writeSection(s.Title, strings.TrimSpace(t.Next))
				written["next"] = true
			}
		case matchAny(s.Title, sectionChecks):
			if len(t.Checks) > 0 {
				writeSection(s.Title, strings.Join(t.Checks, "\n"))
				written["checks"] = true
			}
		case matchAny(s.Title, sectionRefs):
			if len(t.Refs) > 0 {
				writeSection(s.Title, renderList(t.Refs))
				written["refs"] = true
			}
		default:
			writeSection(s.Title, strings.TrimSpace(s.Body))
		}
	}
	if !written["constraints"] && len(t.Constraints) > 0 {
		writeSection("Ограничение", renderList(t.Constraints))
	}
	if !written["acceptance"] && len(t.Acceptance) > 0 {
		writeSection("Приёмка", renderAcceptance(t.Acceptance))
	}
	if !written["state"] && strings.TrimSpace(t.State) != "" {
		writeSection("Состояние", strings.TrimSpace(t.State))
	}
	if !written["next"] && strings.TrimSpace(t.Next) != "" {
		writeSection("Дальше", strings.TrimSpace(t.Next))
	}
	if !written["checks"] && len(t.Checks) > 0 {
		writeSection("Проверки", strings.Join(t.Checks, "\n"))
	}
	if !written["refs"] && len(t.Refs) > 0 {
		writeSection("Ссылки", renderList(t.Refs))
	}
	return []byte(b.String())
}

func flowSeq(items []string) *yaml.Node {
	n := &yaml.Node{Kind: yaml.SequenceNode, Style: yaml.FlowStyle}
	for _, it := range items {
		n.Content = append(n.Content, &yaml.Node{Kind: yaml.ScalarNode, Value: it, Tag: "!!str"})
	}
	return n
}

func renderList(items []string) string {
	var b strings.Builder
	for _, it := range items {
		b.WriteString("- " + it + "\n")
	}
	return strings.TrimRight(b.String(), "\n")
}

func renderAcceptance(items []model.Criterion) string {
	var b strings.Builder
	for _, c := range items {
		mark := " "
		if c.Done {
			mark = "x"
		}
		b.WriteString(fmt.Sprintf("- [%s] %s: %s\n", mark, c.ID, c.Text))
	}
	return strings.TrimRight(b.String(), "\n")
}

// LoadTasks reads all task cards. A corrupt card returns a precise diagnostic
// and is left untouched (§6).
func (w *Workspace) LoadTasks() ([]*model.Task, error) {
	dir := w.TasksDir()
	entries, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var tasks []*model.Task
	var problems []map[string]any
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".md") {
			continue
		}
		abs := filepath.Join(dir, e.Name())
		raw, err := os.ReadFile(abs)
		if err != nil {
			problems = append(problems, map[string]any{"path": w.Rel(abs), "error": err.Error()})
			continue
		}
		t, err := ParseTaskCard(raw, w.Rel(abs))
		if err != nil {
			if me, ok := err.(*model.Error); ok {
				problems = append(problems, map[string]any{"path": w.Rel(abs), "code": me.Code, "reason": me.Reason, "details": me.Details})
			} else {
				problems = append(problems, map[string]any{"path": w.Rel(abs), "error": err.Error()})
			}
			continue
		}
		if base := strings.TrimSuffix(e.Name(), ".md"); base != t.ID {
			// File name is derived from the id; a mismatch is a diagnostic, not a crash.
			t.ExtraFM["filename_mismatch"] = base
		}
		tasks = append(tasks, t)
	}
	if len(problems) > 0 {
		return tasks, model.NewError(model.ErrCorrupt, fmt.Sprintf("%d task card(s) could not be parsed", len(problems)), "Fix the listed Markdown file(s); AgentCtx did not modify them.", false, map[string]any{"problems": problems})
	}
	sort.Slice(tasks, func(i, j int) bool { return tasks[i].ID < tasks[j].ID })
	return tasks, nil
}

func (w *Workspace) TaskPath(id string) string {
	return filepath.Join(w.TasksDir(), id+".md")
}

// FindTask loads one task by ID.
func (w *Workspace) FindTask(id string) (*model.Task, error) {
	rel, err := w.SafeJoin(filepath.ToSlash(filepath.Join(w.AIDirRel, "tasks", id+".md")))
	if err != nil {
		return nil, err
	}
	raw, err := os.ReadFile(rel)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, model.NewError(model.ErrNotFound, "task not found: "+id, "Call resume without a task ID to list active tasks.", false, nil)
	}
	if err != nil {
		return nil, err
	}
	t, err := ParseTaskCard(raw, w.Rel(rel))
	if err != nil {
		return nil, err
	}
	if t.ID != id {
		return nil, model.NewError(model.ErrCorrupt, fmt.Sprintf("task file %s contains id %s", id+".md", t.ID), "Rename the file or fix the id; no file was modified.", false, nil)
	}
	return t, nil
}

// SaveTask writes a task card atomically and returns its content hash.
func (w *Workspace) SaveTask(t *model.Task) (string, error) {
	data := RenderTaskCard(t)
	abs := w.TaskPath(t.ID)
	if err := WriteFileAtomic(abs, data, 0o644); err != nil {
		return "", err
	}
	t.Hash = HashBytes(data)
	t.Path = w.Rel(abs)
	return t.Hash, nil
}
