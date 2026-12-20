package ops

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/Z1r13/AgentCtx/internal/index"
	"github.com/Z1r13/AgentCtx/internal/model"
	"github.com/Z1r13/AgentCtx/internal/store"
)

type InspectRequest struct {
	V        int    `json:"v,omitempty"`
	Query    string `json:"query,omitempty"`
	Path     string `json:"path,omitempty"`
	Symbol   string `json:"symbol,omitempty"`
	Ref      string `json:"ref,omitempty"`
	Cursor   string `json:"cursor,omitempty"`
	Offset   int    `json:"offset,omitempty"`
	MaxLines int    `json:"max_lines,omitempty"`
	Full     bool   `json:"full,omitempty"`
	Limit    int    `json:"limit,omitempty"`
	Budget   int    `json:"budget,omitempty"`
	Kind     string `json:"kind,omitempty"`
}

type InspectItem struct {
	Ref        string         `json:"ref"`
	Kind       string         `json:"kind"`
	Path       string         `json:"path,omitempty"`
	Symbol     string         `json:"symbol,omitempty"`
	Lang       string         `json:"lang,omitempty"`
	Hash       string         `json:"hash,omitempty"`
	StartLine  int            `json:"start_line,omitempty"`
	EndLine    int            `json:"end_line,omitempty"`
	Snippet    string         `json:"snippet,omitempty"`
	Match      string         `json:"match,omitempty"`
	Reason     string         `json:"reason,omitempty"`
	Score      int            `json:"score,omitempty"`
	Stale      bool           `json:"stale,omitempty"`
	Status     string         `json:"status,omitempty"`
	SourceHash string         `json:"source_hash,omitempty"`
	Symbols    []index.Symbol `json:"symbols,omitempty"`
}

type InspectResponse struct {
	V         int            `json:"v"`
	Items     []InspectItem  `json:"items"`
	Truncated bool           `json:"truncated"`
	Cursor    string         `json:"cursor,omitempty"`
	Total     int            `json:"total"`
	Budget    map[string]any `json:"budget,omitempty"`
	Next      string         `json:"next,omitempty"`
}

type inspectCursor struct {
	Ref    string `json:"r"`
	Hash   string `json:"h"`
	Offset int    `json:"o"`
	End    int    `json:"e,omitempty"`
}

func encodeCursor(c inspectCursor) string {
	b, _ := json.Marshal(c)
	return base64.RawURLEncoding.EncodeToString(b)
}

func decodeCursor(s string) (*inspectCursor, error) {
	b, err := base64.RawURLEncoding.DecodeString(s)
	if err != nil {
		return nil, model.NewError(model.ErrInvalid, "cursor is malformed", "Re-run inspect to obtain a fresh cursor.", false, nil)
	}
	var c inspectCursor
	if err := json.Unmarshal(b, &c); err != nil || c.Ref == "" {
		return nil, model.NewError(model.ErrInvalid, "cursor is malformed", "Re-run inspect to obtain a fresh cursor.", false, nil)
	}
	return &c, nil
}

type sourceFile struct {
	rel   string
	abs   string
	hash  string
	lines []string
	lang  string
	raw   string
}

func readSource(w *store.Workspace, rel string) (*sourceFile, error) {
	rel = strings.TrimPrefix(filepath.ToSlash(strings.TrimSpace(rel)), "./")
	if rel == "" {
		return nil, model.NewError(model.ErrInvalid, "empty source path", "Pass a project-relative path.", false, nil)
	}
	if store.SecretFile(filepath.Base(rel)) {
		return nil, model.NewError(model.ErrPermission, "file is excluded by the privacy policy: "+rel, "Secrets and environment files are not readable through AgentCtx.", false, nil)
	}
	abs, err := w.SafeJoin(rel)
	if err != nil {
		return nil, err
	}
	st, err := os.Stat(abs)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, model.NewError(model.ErrStale, "source file is missing: "+rel, "Re-inspect the workspace; the referenced file no longer exists.", true, map[string]any{"ref": rel, "missing": true})
		}
		return nil, err
	}
	if st.IsDir() {
		return nil, model.NewError(model.ErrInvalid, "path is a directory: "+rel, "Pass a file path.", false, nil)
	}
	data, truncated, err := w.ReadBounded(rel, 1024*1024)
	if err != nil {
		return nil, err
	}
	if truncated {
		return nil, model.NewError(model.ErrUnsupported, "file exceeds the 1 MiB read limit: "+rel, "Use text search (inspect --query) to locate a smaller region.", false, nil)
	}
	if store.IsBinary(data) {
		return nil, model.NewError(model.ErrUnsupported, "binary file is not supported: "+rel, "AgentCtx provides a text mode for source files only.", false, nil)
	}
	return &sourceFile{rel: rel, abs: abs, hash: store.HashBytes(data), lines: index.ReadLines(data), lang: index.LangForPath(rel), raw: string(data)}, nil
}

func numbered(lines []string, start, end int) string {
	if start < 1 {
		start = 1
	}
	if end > len(lines) {
		end = len(lines)
	}
	if start > end {
		return ""
	}
	var b strings.Builder
	for i := start; i <= end; i++ {
		if b.Len() > 0 {
			b.WriteString("\n")
		}
		b.WriteString(strconv.Itoa(i))
		b.WriteString(": ")
		b.WriteString(lines[i-1])
	}
	return b.String()
}

func isTestPath(p string) bool {
	l := strings.ToLower(p)
	return strings.Contains(l, ".test.") || strings.Contains(l, ".spec.") || strings.Contains(l, "/tests/") || strings.Contains(l, "/test/") || strings.HasPrefix(l, "tests/") || strings.HasPrefix(l, "test/") || strings.HasSuffix(l, "_test.go") || strings.Contains(l, "tests/")
}

func (o *Ops) Inspect(req InspectRequest) (*InspectResponse, error) {
	if len(req.Query) > 500 {
		return nil, model.NewError(model.ErrInvalid, "query is too long (max 500 chars)", "Narrow the query.", false, nil)
	}
	if req.Limit <= 0 {
		req.Limit = 5
	}
	if req.Limit > 50 {
		req.Limit = 50
	}
	if req.MaxLines <= 0 {
		req.MaxLines = 80
	}
	if req.MaxLines > 400 {
		req.MaxLines = 400
	}
	if req.Offset < 0 {
		return nil, model.NewError(model.ErrInvalid, "offset must be >= 0", "Pass a non-negative line offset.", false, nil)
	}
	if req.Kind != "" && req.Kind != "code" && req.Kind != "knowledge" && req.Kind != "decision" && req.Kind != "all" {
		return nil, model.NewError(model.ErrUnsupported, "unknown inspect kind: "+req.Kind, "Use code, knowledge, decision or all.", false, nil)
	}
	if req.Cursor != "" {
		return o.inspectCursor(req)
	}
	if req.Ref != "" {
		return o.inspectRef(req)
	}
	if req.Path != "" {
		return o.inspectPath(req)
	}
	if req.Symbol != "" {
		return o.inspectSymbol(req, req.Symbol)
	}
	if req.Query != "" {
		return o.inspectQuery(req)
	}
	return nil, model.NewError(model.ErrInvalid, "inspect requires one of query, path, symbol, ref or cursor", "Call inspect with a query, path, symbol, ref or cursor.", false, nil)
}

func (o *Ops) openIndex() (*index.Index, error) {
	ix, err := index.Open(o.W)
	if err != nil {
		return nil, err
	}
	if _, err := ix.Update(); err != nil {
		ix.Close()
		return nil, err
	}
	return ix, nil
}

func (o *Ops) inspectCursor(req InspectRequest) (*InspectResponse, error) {
	cur, err := decodeCursor(req.Cursor)
	if err != nil {
		return nil, err
	}
	rel := refPath(cur.Ref)
	sf, err := readSource(o.W, rel)
	if err != nil {
		return nil, err
	}
	if sf.hash != cur.Hash {
		return nil, model.NewError(model.ErrStale, "source changed since the cursor was issued: "+rel, "Re-run inspect for this ref to get a fresh excerpt and cursor.", true, map[string]any{"ref": cur.Ref, "expected_hash": cur.Hash, "current_hash": sf.hash, "stale": true})
	}
	end := cur.End
	if end <= 0 || end > len(sf.lines) {
		end = len(sf.lines)
	}
	start := cur.Offset
	if start >= end {
		return &InspectResponse{V: model.APIVersion, Items: []InspectItem{}, Truncated: false, Total: 0, Budget: budgetIf(req.Budget, 0)}, nil
	}
	limit := req.MaxLines
	stop := start + limit
	truncated := false
	if stop > end {
		stop = end
	}
	nextCur := ""
	if stop < end {
		truncated = true
		nextCur = encodeCursor(inspectCursor{Ref: cur.Ref, Hash: cur.Hash, Offset: stop, End: end})
	}
	item := InspectItem{Ref: cur.Ref, Kind: "code", Path: rel, Lang: sf.lang, Hash: sf.hash, StartLine: start + 1, EndLine: stop, Snippet: numbered(sf.lines, start+1, stop), Match: "cursor", Reason: "continuation of a verified excerpt"}
	resp := &InspectResponse{V: model.APIVersion, Items: []InspectItem{item}, Truncated: truncated, Cursor: nextCur, Total: 1}
	return fitInspect(resp, req.Budget)
}

func refPath(ref string) string {
	if idx := strings.Index(ref, "#"); idx >= 0 {
		return ref[:idx]
	}
	re := regexp.MustCompile(`^(.*):\d+(?:-\d+)?$`)
	if m := re.FindStringSubmatch(ref); m != nil {
		return m[1]
	}
	return ref
}

func (o *Ops) inspectRef(req InspectRequest) (*InspectResponse, error) {
	ref := strings.TrimSpace(req.Ref)
	if ref == "" {
		return nil, model.NewError(model.ErrInvalid, "ref is empty", "Pass path#symbol or path:start-end.", false, nil)
	}
	if idx := strings.Index(ref, "#"); idx >= 0 {
		rel := ref[:idx]
		sym := ref[idx+1:]
		sf, err := readSource(o.W, rel)
		if err != nil {
			return nil, err
		}
		syms := index.ExtractSymbols(sf.rel, sf.raw, sf.lang)
		var matches []index.Symbol
		for _, s := range syms {
			if s.Name == sym || (s.Container != "" && s.Container+"."+s.Name == sym) {
				matches = append(matches, s)
			}
		}
		if len(matches) == 0 {
			// Fall back to the index (e.g. language with no local extractor match).
			if ix, err := o.openIndex(); err == nil {
				if all, err := ix.ResolveSymbols(sf.rel, sym); err == nil {
					matches = all
				}
				ix.Close()
			}
		}
		if len(matches) == 0 {
			return nil, model.NewError(model.ErrStale, "symbol not found in current source: "+ref, "The symbol was renamed or removed; inspect the file outline and refresh the reference.", true, map[string]any{"ref": ref, "path": sf.rel, "symbol": sym, "current_hash": sf.hash, "stale": true})
		}
		var items []InspectItem
		for _, s := range matches {
			it := InspectItem{Ref: index.FormatRef(s), Kind: "symbol", Path: sf.rel, Symbol: s.Name, Lang: sf.lang, Hash: sf.hash, StartLine: s.Line, EndLine: s.EndLine, Snippet: numbered(sf.lines, s.Line, s.EndLine), Match: "symbol", Reason: "syntactic declaration match in current source", Score: 100}
			if s.Container != "" {
				it.Reason += " (container " + s.Container + ")"
			}
			items = append(items, it)
		}
		resp := &InspectResponse{V: model.APIVersion, Items: items, Truncated: len(items) > req.Limit, Total: len(items)}
		if len(resp.Items) > req.Limit {
			resp.Items = resp.Items[:req.Limit]
		}
		return fitInspect(resp, req.Budget)
	}
	// path:start-end or plain path
	re := regexp.MustCompile(`^(.*):(\d+)(?:-(\d+))?$`)
	if m := re.FindStringSubmatch(ref); m != nil {
		sf, err := readSource(o.W, m[1])
		if err != nil {
			return nil, err
		}
		start, _ := strconv.Atoi(m[2])
		end := start
		if m[3] != "" {
			end, _ = strconv.Atoi(m[3])
		}
		if start < 1 || start > len(sf.lines) {
			return nil, model.NewError(model.ErrStale, "line range is outside the current file: "+ref, "Inspect the file outline to get current line numbers.", true, map[string]any{"ref": ref, "lines": len(sf.lines), "current_hash": sf.hash})
		}
		if end > len(sf.lines) {
			end = len(sf.lines)
		}
		if end < start {
			end = start
		}
		if end-start+1 > req.MaxLines {
			stop := start + req.MaxLines - 1
			cur := encodeCursor(inspectCursor{Ref: ref, Hash: sf.hash, Offset: stop, End: end})
			item := InspectItem{Ref: ref, Kind: "code", Path: sf.rel, Lang: sf.lang, Hash: sf.hash, StartLine: start, EndLine: stop, Snippet: numbered(sf.lines, start, stop), Match: "range", Reason: "requested line range chunk"}
			resp := &InspectResponse{V: model.APIVersion, Items: []InspectItem{item}, Truncated: true, Cursor: cur, Total: 1}
			return fitInspect(resp, req.Budget)
		}
		item := InspectItem{Ref: ref, Kind: "code", Path: sf.rel, Lang: sf.lang, Hash: sf.hash, StartLine: start, EndLine: end, Snippet: numbered(sf.lines, start, end), Match: "range", Reason: "requested line range"}
		resp := &InspectResponse{V: model.APIVersion, Items: []InspectItem{item}, Truncated: false, Total: 1}
		return fitInspect(resp, req.Budget)
	}
	req.Path = ref
	return o.inspectPath(req)
}

func (o *Ops) inspectPath(req InspectRequest) (*InspectResponse, error) {
	sf, err := readSource(o.W, req.Path)
	if err != nil {
		return nil, err
	}
	chunkMode := req.Full || req.Offset > 0 || req.MaxLines != 80
	if req.MaxLines == 0 {
		req.MaxLines = 80
	}
	ix, err := o.openIndex()
	if err != nil {
		return nil, err
	}
	defer ix.Close()
	syms, _ := ix.FileSymbols(sf.rel)
	if len(syms) == 0 {
		// Text mode / unknown language: use the local extractor directly as well.
		syms = index.ExtractSymbols(sf.rel, sf.raw, sf.lang)
	}
	if !chunkMode && len(syms) > 0 {
		item := InspectItem{Ref: sf.rel, Kind: "file", Path: sf.rel, Lang: sf.lang, Hash: sf.hash, Symbols: syms, Match: "outline", Reason: fmt.Sprintf("file outline: %d declaration(s); expand with ref path#symbol or full=true", len(syms))}
		resp := &InspectResponse{V: model.APIVersion, Items: []InspectItem{item}, Truncated: false, Total: 1}
		return fitInspect(resp, req.Budget)
	}
	start := req.Offset
	if start > len(sf.lines) {
		start = len(sf.lines)
	}
	stop := start + req.MaxLines
	truncated := false
	if stop > len(sf.lines) {
		stop = len(sf.lines)
	}
	nextCur := ""
	if stop < len(sf.lines) {
		truncated = true
		nextCur = encodeCursor(inspectCursor{Ref: sf.rel, Hash: sf.hash, Offset: stop, End: len(sf.lines)})
	}
	kind := "file"
	reason := "file excerpt (text mode)"
	if len(syms) > 0 {
		reason = "file excerpt"
	}
	item := InspectItem{Ref: sf.rel, Kind: kind, Path: sf.rel, Lang: sf.lang, Hash: sf.hash, StartLine: start + 1, EndLine: stop, Snippet: numbered(sf.lines, start+1, stop), Match: "file", Reason: reason}
	resp := &InspectResponse{V: model.APIVersion, Items: []InspectItem{item}, Truncated: truncated, Cursor: nextCur, Total: 1}
	return fitInspect(resp, req.Budget)
}

func (o *Ops) inspectSymbol(req InspectRequest, symbol string) (*InspectResponse, error) {
	ix, err := o.openIndex()
	if err != nil {
		return nil, err
	}
	defer ix.Close()
	syms, err := ix.FindSymbols(symbol)
	if err != nil {
		return nil, err
	}
	if len(syms) == 0 {
		syms, _ = ix.SearchSymbols(symbol, req.Limit)
	}
	if len(syms) == 0 {
		// Fall back to text search.
		req.Query = symbol
		return o.inspectQueryWithIndex(ix, req)
	}
	items := make([]InspectItem, 0, len(syms))
	for _, s := range syms {
		sf, err := readSource(o.W, s.File)
		if err != nil {
			continue
		}
		// Critical ref verification: if the indexed range no longer matches, re-extract from disk.
		line := s.Line
		end := s.EndLine
		if line < 1 || line > len(sf.lines) {
			fresh := index.ExtractSymbols(sf.rel, sf.raw, sf.lang)
			found := false
			for _, f := range fresh {
				if f.Name == s.Name && f.Kind == s.Kind {
					s = f
					line, end = f.Line, f.EndLine
					found = true
					break
				}
			}
			if !found {
				continue
			}
		}
		if end > len(sf.lines) {
			end = len(sf.lines)
		}
		score := 100
		if strings.EqualFold(s.Name, symbol) {
			score += 20
		}
		if s.Kind == "function" || s.Kind == "method" || s.Kind == "class" {
			score += 5
		}
		reason := "symbol declaration (syntactic match)"
		if s.Container != "" {
			reason += "; container " + s.Container
		}
		items = append(items, InspectItem{Ref: index.FormatRef(s), Kind: "symbol", Path: sf.rel, Symbol: s.Name, Lang: sf.lang, Hash: sf.hash, StartLine: line, EndLine: end, Snippet: numbered(sf.lines, line, end), Match: "symbol", Reason: reason, Score: score})
		// Related tests by name.
		if testHits, _ := ix.Search(s.Name, 3); len(testHits) > 0 {
			for _, h := range testHits {
				if isTestPath(h.Path) && h.Path != sf.rel {
					items = append(items, InspectItem{Ref: h.Path + ":" + strconv.Itoa(h.Line), Kind: "test", Path: h.Path, Lang: index.LangForPath(h.Path), StartLine: h.Line, EndLine: h.Line, Snippet: strconv.Itoa(h.Line) + ": " + h.Text, Match: "text", Reason: "related test mentions " + s.Name, Score: 60})
					break
				}
			}
		}
	}
	sort.SliceStable(items, func(i, j int) bool {
		if items[i].Score != items[j].Score {
			return items[i].Score > items[j].Score
		}
		if items[i].Path != items[j].Path {
			return items[i].Path < items[j].Path
		}
		return items[i].StartLine < items[j].StartLine
	})
	total := len(items)
	truncated := false
	if len(items) > req.Limit {
		items = items[:req.Limit]
		truncated = true
	}
	resp := &InspectResponse{V: model.APIVersion, Items: items, Truncated: truncated, Total: total}
	return fitInspect(resp, req.Budget)
}

func (o *Ops) inspectQuery(req InspectRequest) (*InspectResponse, error) {
	ix, err := o.openIndex()
	if err != nil {
		return nil, err
	}
	defer ix.Close()
	return o.inspectQueryWithIndex(ix, req)
}

func (o *Ops) inspectQueryWithIndex(ix *index.Index, req InspectRequest) (*InspectResponse, error) {
	w := o.W
	q := strings.TrimSpace(req.Query)
	if q == "" {
		return nil, model.NewError(model.ErrInvalid, "query is empty", "Pass a non-empty query.", false, nil)
	}
	var items []InspectItem
	seen := map[string]bool{}
	wantCode := req.Kind == "" || req.Kind == "all" || req.Kind == "code"
	wantKnow := req.Kind == "" || req.Kind == "all" || req.Kind == "knowledge"
	wantDec := req.Kind == "" || req.Kind == "all" || req.Kind == "decision"

	if wantCode {
		// 1. Symbols (syntactic matches).
		syms, _ := ix.SearchSymbols(q, req.Limit*2)
		for _, s := range syms {
			sf, err := readSource(w, s.File)
			if err != nil {
				continue
			}
			line, end := s.Line, s.EndLine
			if end > len(sf.lines) {
				end = len(sf.lines)
			}
			if line < 1 || line > len(sf.lines) {
				continue
			}
			score := 100
			if strings.EqualFold(s.Name, q) {
				score += 20
			}
			if s.Kind == "function" || s.Kind == "method" || s.Kind == "class" {
				score += 5
			}
			key := sf.rel + "#" + s.Name + ":" + strconv.Itoa(line)
			if seen[key] {
				continue
			}
			seen[key] = true
			reason := "symbol name match (syntactic)"
			if s.Container != "" {
				reason += "; container " + s.Container
			}
			items = append(items, InspectItem{Ref: index.FormatRef(s), Kind: "symbol", Path: sf.rel, Symbol: s.Name, Lang: sf.lang, Hash: sf.hash, StartLine: line, EndLine: end, Snippet: numbered(sf.lines, line, end), Match: "symbol", Reason: reason, Score: score})
		}
		// 2. Text matches grouped by file.
		hits, _ := ix.Search(q, req.Limit*3)
		grouped := map[string][]index.Hit{}
		var paths []string
		for _, h := range hits {
			if isTestPath(h.Path) && strings.Contains(h.Text, "import") && false {
				_ = h
			}
			if _, ok := grouped[h.Path]; !ok {
				paths = append(paths, h.Path)
			}
			grouped[h.Path] = append(grouped[h.Path], h)
		}
		sort.Strings(paths)
		for _, p := range paths {
			sf, err := readSource(w, p)
			if err != nil {
				continue
			}
			hs := grouped[p]
			maxHits := 4
			if len(hs) > maxHits {
				hs = hs[:maxHits]
			}
			var snipParts []string
			first, last := 0, 0
			for i, h := range hs {
				start := h.Line - 1
				end := h.Line + 1
				if start < 1 {
					start = 1
				}
				if end > len(sf.lines) {
					end = len(sf.lines)
				}
				if i == 0 {
					first = start
				}
				last = end
				snipParts = append(snipParts, numbered(sf.lines, start, end))
			}
			snippet := strings.Join(snipParts, "\n...\n")
			score := 40
			if isTestPath(p) {
				score += 10
			}
			key := p + ":" + strconv.Itoa(hs[0].Line)
			if seen[key] {
				continue
			}
			seen[key] = true
			kind := "code"
			reason := "text match"
			if isTestPath(p) {
				kind = "test"
				reason = "text match in test file"
			}
			items = append(items, InspectItem{Ref: p + ":" + strconv.Itoa(hs[0].Line), Kind: kind, Path: p, Lang: sf.lang, Hash: sf.hash, StartLine: first, EndLine: last, Snippet: snippet, Match: "text", Reason: reason, Score: score})
		}
		// 3. Related tests for exact symbol names.
		if len(syms) > 0 && len(syms) <= 3 {
			for _, s := range syms {
				th, _ := ix.Search(s.Name, 5)
				for _, h := range th {
					if !isTestPath(h.Path) {
						continue
					}
					key := h.Path + ":" + strconv.Itoa(h.Line)
					if seen[key] {
						continue
					}
					seen[key] = true
					items = append(items, InspectItem{Ref: key, Kind: "test", Path: h.Path, Lang: index.LangForPath(h.Path), StartLine: h.Line, EndLine: h.Line, Snippet: strconv.Itoa(h.Line) + ": " + h.Text, Match: "text", Reason: "related test mentions " + s.Name, Score: 60})
					break
				}
			}
		}
	}
	if wantKnow {
		know, _ := w.LoadKnowledge()
		ql := strings.ToLower(q)
		qTokens := tokenize(q)
		for _, k := range know {
			hay := strings.ToLower(k.ID + " " + k.Statement + " " + k.Body + " " + k.Scope + " " + k.Kind + " " + strings.Join(k.Refs, " "))
			match := strings.Contains(hay, ql)
			if !match && len(qTokens) > 0 {
				match = true
				for _, t := range qTokens {
					if len([]rune(t)) >= 3 && !strings.Contains(hay, t) {
						match = false
						break
					}
				}
			}
			if !match {
				continue
			}
			score := 70
			if strings.EqualFold(k.ID, q) {
				score += 20
			}
			if k.Stale {
				score += 10
			}
			var b strings.Builder
			fmt.Fprintf(&b, "%s: %s\nkind=%s status=%s scope=%s origin=%s freshness=%s", k.ID, k.Statement, k.Kind, k.Status, k.Scope, k.Origin, k.Freshness)
			if len(k.Refs) > 0 {
				b.WriteString(" refs=" + strings.Join(k.Refs, ","))
			}
			if k.Body != "" {
				b.WriteString("\n" + truncateRunes(k.Body, 400))
			}
			items = append(items, InspectItem{Ref: k.Path + "#" + k.ID, Kind: "knowledge", Path: k.Path, Symbol: k.ID, Snippet: b.String(), Match: "knowledge", Reason: "knowledge entry match", Score: score, Stale: k.Stale, Status: k.Status, SourceHash: k.SourceHash})
		}
	}
	if wantDec {
		decTokens := tokenize(q)
		for _, d := range w.LoadDecisions() {
			hay := strings.ToLower(d.ID + " " + d.Statement + " " + d.Body)
			match := strings.Contains(hay, strings.ToLower(q))
			if !match && len(decTokens) > 0 {
				match = true
				for _, t := range decTokens {
					if len([]rune(t)) >= 3 && !strings.Contains(hay, t) {
						match = false
						break
					}
				}
			}
			if !match {
				continue
			}
			items = append(items, InspectItem{Ref: d.Path, Kind: "decision", Path: d.Path, Symbol: d.ID, Snippet: truncateRunes(d.Statement+"\n"+d.Body, 500), Match: "decision", Reason: "decision record match", Score: 55})
		}
	}
	sort.SliceStable(items, func(i, j int) bool {
		if items[i].Score != items[j].Score {
			return items[i].Score > items[j].Score
		}
		if items[i].Path != items[j].Path {
			return items[i].Path < items[j].Path
		}
		if items[i].StartLine != items[j].StartLine {
			return items[i].StartLine < items[j].StartLine
		}
		return items[i].Ref < items[j].Ref
	})
	total := len(items)
	truncated := false
	if len(items) > req.Limit {
		items = items[:req.Limit]
		truncated = true
	}
	resp := &InspectResponse{V: model.APIVersion, Items: items, Truncated: truncated, Total: total}
	return fitInspect(resp, req.Budget)
}

func truncateRunes(s string, max int) string {
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return string(r[:max]) + "…[truncated]"
}

func budgetIf(limit, used int) map[string]any {
	if limit <= 0 {
		return nil
	}
	return BudgetInfo(limit, used)
}

func fitInspect(resp *InspectResponse, budget int) (*InspectResponse, error) {
	if budget <= 0 {
		return resp, nil
	}
	resp.Budget = BudgetInfo(budget, 0)
	if EstTokens(resp) <= budget {
		used := EstTokens(resp)
		resp.Budget = BudgetInfo(budget, used)
		return resp, nil
	}
	// Trim snippets/items from the end (lowest score) while keeping mandatory
	// completeness signals (truncated + cursor + next).
	orig := *resp
	items := append([]InspectItem{}, resp.Items...)
	for len(items) > 0 {
		trial := orig
		trial.Items = items
		trial.Truncated = true
		if trial.Next == "" {
			trial.Next = "Response was truncated by budget; narrow the query or raise budget."
		}
		trial.Budget = BudgetInfo(budget, 0)
		if EstTokens(trial) <= budget {
			used := EstTokens(trial)
			trial.Budget = BudgetInfo(budget, used)
			return &trial, nil
		}
		// Try shrinking the last item's snippet.
		last := &items[len(items)-1]
		if last.Snippet != "" && len(last.Snippet) > 120 {
			for len(last.Snippet) > 120 {
				runes := []rune(last.Snippet)
				if len(runes) < 2 {
					break
				}
				last.Snippet = string(runes[:len(runes)*3/4]) + "…"
				trial := orig
				trial.Items = items
				trial.Truncated = true
				if trial.Next == "" {
					trial.Next = "Response was truncated by budget; narrow the query or raise budget."
				}
				trial.Budget = BudgetInfo(budget, 0)
				if EstTokens(trial) <= budget {
					used := EstTokens(trial)
					trial.Budget = BudgetInfo(budget, used)
					return &trial, nil
				}
			}
		}
		items = items[:len(items)-1]
	}
	// Even an empty result does not fit: report explicit budget error.
	minimal := InspectResponse{V: model.APIVersion, Items: []InspectItem{}, Truncated: true, Total: orig.Total, Budget: BudgetInfo(budget, 0), Next: "Increase budget or narrow the query."}
	required := EstTokens(minimal)
	return nil, model.NewError(model.ErrBudget, "budget is too small to return any inspect result with metadata", "Increase budget to at least the required estimate or narrow the query.", true, map[string]any{"budget": budget, "required_estimate": required, "unit": "bytes/4", "next": "Raise budget; mandatory metadata and truncation signal were not hidden."})
}
