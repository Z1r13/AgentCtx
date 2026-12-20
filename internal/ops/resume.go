package ops

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"unicode"

	"github.com/Z1r13/AgentCtx/internal/model"
	"github.com/Z1r13/AgentCtx/internal/store"
)

func statPath(p string) (os.FileInfo, error) { return os.Stat(p) }

type Ops struct {
	W *store.Workspace
}

func New(w *store.Workspace) *Ops { return &Ops{W: w} }

type ResumeRequest struct {
	V         int    `json:"v,omitempty"`
	Goal      string `json:"goal,omitempty"`
	Task      string `json:"task,omitempty"`
	Workspace string `json:"workspace,omitempty"` // informational only; the bound root is authoritative
	Budget    int    `json:"budget,omitempty"`
	BaseRev   int    `json:"base_rev,omitempty"`
}

type ResumeChoice struct {
	Task   string `json:"task"`
	Rev    int    `json:"rev"`
	Status string `json:"status"`
	Goal   string `json:"goal"`
	Reason string `json:"reason"`
}

type ResumeResponse struct {
	V                      int             `json:"v"`
	State                  string          `json:"state,omitempty"`
	Task                   string          `json:"task,omitempty"`
	Rev                    int             `json:"rev,omitempty"`
	Hash                   string          `json:"hash,omitempty"`
	Status                 string          `json:"status,omitempty"`
	Goal                   string          `json:"goal,omitempty"`
	Constraints            []string        `json:"constraints,omitempty"`
	Done                   []string        `json:"done,omitempty"`
	Acceptance             []criterionView `json:"acceptance,omitempty"`
	ChangedSinceCheckpoint []string        `json:"changed_since_checkpoint,omitempty"`
	Unverified             []string        `json:"unverified,omitempty"`
	Next                   string          `json:"next,omitempty"`
	Refs                   []string        `json:"refs,omitempty"`
	Missing                []string        `json:"missing,omitempty"`
	Blockers               []string        `json:"blockers,omitempty"`
	Guidance               string          `json:"guidance,omitempty"`
	Note                   string          `json:"note,omitempty"`
	Budget                 map[string]any  `json:"budget,omitempty"`
	Truncated              bool            `json:"truncated"`
}

var stopWords = map[string]bool{
	"и": true, "в": true, "во": true, "на": true, "с": true, "со": true, "по": true, "для": true, "до": true, "из": true, "от": true, "к": true, "о": true, "об": true, "не": true, "что": true, "как": true, "это": true, "или": true, "при": true, "после": true, "перед": true, "под": true, "над": true, "the": true, "a": true, "an": true, "of": true, "to": true, "in": true, "on": true, "for": true, "and": true, "or": true, "with": true, "is": true, "are": true,
}

func tokenize(s string) []string {
	var out []string
	var cur strings.Builder
	flush := func() {
		if cur.Len() > 0 {
			t := strings.ToLower(cur.String())
			cur.Reset()
			if len([]rune(t)) >= 2 && !stopWords[t] {
				out = append(out, t)
			}
		}
	}
	for _, r := range s {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			cur.WriteRune(r)
		} else {
			flush()
		}
	}
	flush()
	return out
}

func tokenMatch(a, b string) bool {
	if a == b {
		return true
	}
	ra, rb := []rune(a), []rune(b)
	if len(ra) >= 4 && len(rb) >= 4 {
		// Simple prefix matching tolerates Russian inflection (импорт/импорта).
		if strings.HasPrefix(a, b) || strings.HasPrefix(b, a) {
			return true
		}
	}
	return false
}

func goalScore(goal string, task *model.Task) (int, []string) {
	gt := tokenize(goal)
	if len(gt) == 0 {
		return 0, nil
	}
	var corpus []string
	corpus = append(corpus, tokenize(task.Goal)...)
	corpus = append(corpus, tokenize(strings.Join(task.Scope, " "))...)
	corpus = append(corpus, tokenize(strings.Join(task.Constraints, " "))...)
	corpus = append(corpus, tokenize(task.Next)...)
	corpus = append(corpus, tokenize(task.State)...)
	score := 0
	var matched []string
	for _, g := range gt {
		hit := false
		for _, c := range corpus {
			if tokenMatch(g, c) {
				hit = true
				break
			}
		}
		if hit {
			score++
			matched = append(matched, g)
		}
	}
	return score, matched
}

func (o *Ops) Resume(req ResumeRequest) (*ResumeResponse, error) {
	w := o.W
	var task *model.Task
	if strings.TrimSpace(req.Task) != "" {
		t, err := w.FindTask(strings.TrimSpace(req.Task))
		if err != nil {
			return nil, err
		}
		task = t
	} else {
		tasks, err := w.LoadTasks()
		if err != nil {
			return nil, err
		}
		var active []*model.Task
		for _, t := range tasks {
			if model.ActiveStatus(t.Status) {
				active = append(active, t)
			}
		}
		if len(active) == 0 {
			return newResume(req.Goal), nil
		}
		if strings.TrimSpace(req.Goal) == "" {
			if len(active) == 1 {
				task = active[0]
			} else {
				return ambiguousError(active, nil)
			}
		} else {
			type scored struct {
				t       *model.Task
				score   int
				matched []string
			}
			var ss []scored
			maxScore := 0
			for _, t := range active {
				sc, matched := goalScore(req.Goal, t)
				if sc > maxScore {
					maxScore = sc
				}
				ss = append(ss, scored{t: t, score: sc, matched: matched})
			}
			if maxScore == 0 {
				return newResume(req.Goal), nil
			}
			var top []*model.Task
			var matched []string
			for _, s := range ss {
				if s.score == maxScore {
					top = append(top, s.t)
					matched = s.matched
				}
			}
			if len(top) > 1 {
				return ambiguousError(top, matched)
			}
			task = top[0]
		}
	}
	return o.buildResume(task, req)
}

func newResume(goal string) *ResumeResponse {
	r := &ResumeResponse{V: model.APIVersion, State: "new", Truncated: false, Guidance: "No matching active task. For a continuation or a nontrivial task call checkpoint op=create with goal, constraints, acceptance criteria and next step; for a simple local edit use the shortest safe path."}
	if strings.TrimSpace(goal) != "" {
		r.Goal = strings.TrimSpace(goal)
	}
	return r
}

func ambiguousError(tasks []*model.Task, matched []string) (*ResumeResponse, error) {
	choices := make([]ResumeChoice, 0, len(tasks))
	for _, t := range tasks {
		reason := "active task"
		if len(matched) > 0 {
			reason = "matches goal tokens: " + strings.Join(matched, ", ")
		} else {
			reason = "active task (" + t.Status + "); pass its ID to disambiguate"
		}
		choices = append(choices, ResumeChoice{Task: t.ID, Rev: t.Rev, Status: t.Status, Goal: t.Goal, Reason: reason})
	}
	return nil, model.NewError(model.ErrAmbiguous, "several active tasks match the request equally", "Pass task ID explicitly or use a more specific goal.", false, map[string]any{"choices": choices})
}

func (o *Ops) buildResume(task *model.Task, req ResumeRequest) (*ResumeResponse, error) {
	w := o.W
	es := w.LoadEvidence()
	views := criteriaViews(w, es, task)
	done := []string{}
	for _, v := range views {
		if v.Status == "passed" && v.Fresh {
			done = append(done, v.ID+": "+v.Text)
		}
	}
	unverified := unverifiedLabels(views)
	constraints := dedupeStrings(append(append([]string{}, task.Constraints...), w.ProjectConstraints()...))
	refs := dedupeStrings(task.Refs)
	if len(refs) == 0 {
		refs = deriveRefs(w, task)
	}
	var changed []string
	var missing []string
	note := ""
	if task.CheckpointHash != "" {
		curHash, curFiles, miss := w.ScopeFingerprint(task.Scope, scopeRefsFor(task))
		missing = miss
		if curHash != task.CheckpointHash {
			snap := loadSnapshot(w, task.ID)
			if snap != nil && snap.ScopeHash == task.CheckpointHash {
				seen := map[string]bool{}
				for f, h := range snap.Files {
					if curFiles[f] != h {
						changed = append(changed, f)
						seen[f] = true
					}
				}
				for f := range curFiles {
					if _, ok := snap.Files[f]; !ok && !seen[f] {
						changed = append(changed, f)
					}
				}
				for _, m := range miss {
					if !seen[m] {
						changed = append(changed, m)
					}
				}
			} else {
				note = "local snapshot unavailable; changed_since_checkpoint lists affected scope files, not a precise diff"
				for _, m := range miss {
					changed = append(changed, m)
				}
				if len(task.Scope) > 0 {
					for _, s := range task.Scope {
						if strings.Contains(s, ".") && !strings.HasSuffix(s, "/") {
							if _, ok := curFiles[s]; ok {
								changed = append(changed, s)
							}
						}
					}
				}
				if len(changed) == 0 {
					for f := range curFiles {
						changed = append(changed, f)
					}
				}
			}
			changed = dedupeStrings(changed)
			sort.Strings(changed)
			if len(changed) > 30 {
				changed = changed[:30]
				note = strings.TrimSpace(note + " changed list truncated to 30 files")
			}
		} else {
			missing = miss
		}
	} else {
		_, _, missing = w.ScopeFingerprint(task.Scope, scopeRefsFor(task))
	}
	var blockers []string
	if task.Status == "blocked" || task.Status == "paused" {
		blockers = append(blockers, "task status is "+task.Status)
	}
	for _, dep := range task.DependsOn {
		dt, err := w.FindTask(dep)
		if err != nil {
			blockers = append(blockers, "dependency "+dep+" is missing")
			continue
		}
		if dt.Status != "done" {
			if dt.Status == "cancelled" {
				blockers = append(blockers, "dependency "+dep+" is cancelled (cancelled is not done)")
			} else if task.Status == "done" || task.Status == "verification" {
				blockers = append(blockers, "dependency "+dep+" is "+dt.Status)
			}
		}
	}
	r := &ResumeResponse{
		V:                      model.APIVersion,
		Task:                   task.ID,
		Rev:                    task.Rev,
		Hash:                   task.Hash,
		Status:                 task.Status,
		Goal:                   task.Goal,
		Constraints:            constraints,
		Done:                   done,
		Acceptance:             views,
		ChangedSinceCheckpoint: changed,
		Unverified:             unverified,
		Next:                   task.Next,
		Refs:                   refs,
		Missing:                missing,
		Blockers:               blockers,
		Note:                   note,
		Truncated:              false,
	}
	if req.Budget <= 0 {
		return r, nil
	}
	return fitResumeBudget(r, req.Budget)
}

func deriveRefs(w *store.Workspace, task *model.Task) []string {
	var out []string
	for _, s := range task.Scope {
		if strings.Contains(s, ".") && !strings.HasSuffix(s, "/") {
			out = append(out, s)
		}
	}
	if len(out) == 0 {
		for _, s := range task.Scope {
			if files, err := listScope(w, s, 2); err == nil {
				out = append(out, files...)
			}
		}
	}
	return dedupeStrings(out)
}

func listScope(w *store.Workspace, scope string, max int) ([]string, error) {
	abs, err := w.SafeJoin(scope)
	if err != nil {
		return nil, err
	}
	info, err := os.Stat(abs)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return []string{scope}, nil
	}
	var out []string
	err = filepath.WalkDir(abs, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			if path != abs && (store.ExcludedDir(d.Name()) || strings.HasPrefix(d.Name(), ".")) {
				return filepath.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() || store.SecretFile(d.Name()) || len(out) >= max {
			return nil
		}
		out = append(out, w.Rel(path))
		return nil
	})
	return out, err
}

func fitResumeBudget(r *ResumeResponse, budget int) (*ResumeResponse, error) {
	clone := func() *ResumeResponse {
		c := *r
		c.Budget = nil
		return &c
	}
	mandatory := clone()
	mandatory.Acceptance = nil
	mandatory.Done = nil
	mandatory.Refs = nil
	mandatory.Blockers = nil
	mandatory.ChangedSinceCheckpoint = nil
	mandatory.Note = ""
	mandatory.Budget = BudgetInfo(budget, 0)
	mandatory.Truncated = false
	used := EstTokens(mandatory)
	if used > budget {
		return nil, model.NewError(model.ErrBudget, "budget is too small for mandatory resume fields (goal, constraints, next, unverified, drift)", "Increase budget to at least the required estimate or call resume with a larger budget; critical constraints were not hidden.", true, map[string]any{"budget": budget, "required_estimate": used, "unit": "bytes/4", "minimal": mandatory})
	}
	full := clone()
	full.Budget = BudgetInfo(budget, 0)
	if EstTokens(full) <= budget {
		used = EstTokens(full)
		full.Budget = BudgetInfo(budget, used)
		return full, nil
	}
	// Add optional groups in priority order while they fit.
	res := mandatory
	changedAllFit := len(r.ChangedSinceCheckpoint) == 0
	if len(r.ChangedSinceCheckpoint) > 0 {
		ch := append([]string{}, r.ChangedSinceCheckpoint...)
		for len(ch) > 0 {
			trial := *res
			trial.ChangedSinceCheckpoint = ch
			trial.Truncated = true
			trial.Budget = BudgetInfo(budget, 0)
			if EstTokens(trial) <= budget {
				trial.Truncated = len(ch) < len(r.ChangedSinceCheckpoint)
				changedAllFit = !trial.Truncated
				*res = trial
				break
			}
			ch = ch[:len(ch)-1]
		}
		if len(res.ChangedSinceCheckpoint) == 0 {
			res.Truncated = true
		}
	}
	add := func(mut func(*ResumeResponse)) bool {
		trial := *res
		mut(&trial)
		trial.Truncated = true
		trial.Budget = BudgetInfo(budget, 0)
		if EstTokens(trial) <= budget {
			used = EstTokens(trial)
			trial.Budget = BudgetInfo(budget, used)
			*res = trial
			return true
		}
		return false
	}
	if len(r.Refs) > 0 {
		add(func(x *ResumeResponse) { x.Refs = r.Refs })
	}
	if len(r.Done) > 0 {
		add(func(x *ResumeResponse) { x.Done = r.Done })
	}
	if len(r.Acceptance) > 0 {
		add(func(x *ResumeResponse) { x.Acceptance = r.Acceptance })
	}
	if len(r.Blockers) > 0 {
		add(func(x *ResumeResponse) { x.Blockers = r.Blockers })
	}
	if r.Note != "" {
		add(func(x *ResumeResponse) { x.Note = r.Note })
	}
	// If everything fit (e.g. only changed list was present and fit fully),
	// mark not truncated.
	if changedAllFit && len(res.Refs) == len(r.Refs) && len(res.Done) == len(r.Done) && len(res.Acceptance) == len(r.Acceptance) && len(res.Blockers) == len(r.Blockers) && res.Note == r.Note {
		res.Truncated = false
	}
	used = EstTokens(res)
	res.Budget = BudgetInfo(budget, used)
	return res, nil
}

// MarshalJSON helper for deterministic external use.
func (r *ResumeResponse) JSON() []byte {
	b, _ := json.MarshalIndent(r, "", "  ")
	return b
}
