// Package ops implements the four agent operations shared by CLI and MCP:
// resume, inspect, checkpoint and verify (§5).
package ops

import (
	"encoding/json"
	"os"
	"sort"
	"strings"

	"github.com/Z1r13/AgentCtx/internal/model"
	"github.com/Z1r13/AgentCtx/internal/store"
)

// EstTokens is a deterministic labelled estimate used when no model
// tokenizer is available (§7.6). It is bytes/4, not a provider token count.
func EstTokens(v any) int {
	b, err := json.Marshal(v)
	if err != nil {
		return 0
	}
	return (len(b) + 3) / 4
}

func EstTokensBytes(b []byte) int { return (len(b) + 3) / 4 }

func BudgetInfo(limit, used int) map[string]any {
	return map[string]any{"limit": limit, "used_estimate": used, "unit": "bytes/4", "tokenizer": "estimate"}
}

type taskSnapshot struct {
	Task       string            `json:"task"`
	Rev        int               `json:"rev"`
	CardHash   string            `json:"card_hash"`
	ScopeHash  string            `json:"scope_hash"`
	Files      map[string]string `json:"files"`
	Missing    []string          `json:"missing,omitempty"`
	Checkpoint string            `json:"checkpoint_at"`
}

func snapshotName(taskID string) string { return "state-" + taskID + ".json" }

func loadSnapshot(w *store.Workspace, taskID string) *taskSnapshot {
	path := w.LocalDir() + "/snapshots/" + snapshotName(taskID)
	b, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var s taskSnapshot
	if json.Unmarshal(b, &s) != nil {
		return nil
	}
	return &s
}

// scopeRefsFor returns the refs relevant to a task's fingerprint.
func scopeRefsFor(task *model.Task) []string {
	refs := append([]string{}, task.Refs...)
	return refs
}

// saveCheckpointSnapshot records the local technical baseline for precise
// drift reporting. The portable aggregate hash lives in the card front matter.
func (o *Ops) saveCheckpointSnapshot(task *model.Task) (string, error) {
	hash, files, missing := o.W.ScopeFingerprint(task.Scope, scopeRefsFor(task))
	snap := taskSnapshot{Task: task.ID, Rev: task.Rev, CardHash: task.Hash, ScopeHash: hash, Files: files, Missing: missing, Checkpoint: store.Now()}
	if err := o.W.EnsureLocal(); err != nil {
		return hash, err
	}
	dir := o.W.LocalDir() + "/snapshots"
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return hash, err
	}
	b, _ := json.MarshalIndent(snap, "", "  ")
	if err := store.WriteFileAtomic(dir+"/"+snapshotName(task.ID), append(b, '\n'), 0o644); err != nil {
		return hash, err
	}
	return hash, nil
}

func effectiveCriterion(w *store.Workspace, es *store.EvidenceStore, task *model.Task, c model.Criterion) (status string, ev *model.Evidence, fresh bool) {
	latest := es.Latest(task.ID, c.ID)
	if latest == nil {
		return "not_run", nil, false
	}
	fresh = evidenceFresh(w, task, latest)
	if !fresh {
		if latest.Status == "unavailable" {
			return "unavailable", latest, false
		}
		return "stale", latest, false
	}
	if latest.Status == "" {
		return "not_run", latest, true
	}
	return latest.Status, latest, true
}

func evidenceFresh(w *store.Workspace, task *model.Task, ev *model.Evidence) bool {
	refs := make([]string, 0, len(ev.FileHashes))
	for f := range ev.FileHashes {
		refs = append(refs, f)
	}
	sort.Strings(refs)
	hash, files, missing := w.ScopeFingerprint(task.Scope, refs)
	if len(missing) > 0 {
		return false
	}
	if hash != ev.ScopeHash {
		return false
	}
	for f, h := range ev.FileHashes {
		if files[f] != h {
			return false
		}
	}
	return true
}

type criterionView struct {
	ID      string `json:"id"`
	Text    string `json:"text"`
	Status  string `json:"status"`
	Done    bool   `json:"done"`
	Core    bool   `json:"core_verified,omitempty"`
	Fresh   bool   `json:"fresh,omitempty"`
	Summary string `json:"summary,omitempty"`
}

func criteriaViews(w *store.Workspace, es *store.EvidenceStore, task *model.Task) []criterionView {
	out := make([]criterionView, 0, len(task.Acceptance))
	for _, c := range task.Acceptance {
		st, ev, fresh := effectiveCriterion(w, es, task, c)
		v := criterionView{ID: c.ID, Text: c.Text, Status: st, Done: st == "passed" && fresh, Fresh: fresh}
		if ev != nil {
			v.Core = ev.CoreVerified
			v.Summary = ev.Summary
		}
		out = append(out, v)
	}
	return out
}

func unverifiedLabels(views []criterionView) []string {
	var out []string
	for _, v := range views {
		if v.Status != "passed" || !v.Fresh {
			out = append(out, v.ID+": "+v.Text+" ["+v.Status+"]")
		}
	}
	return out
}

func remainingCriteria(views []criterionView) []string {
	var out []string
	for _, v := range views {
		if v.Status != "passed" || !v.Fresh {
			out = append(out, v.ID+": "+v.Text)
		}
	}
	return out
}

func dedupeStrings(in []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, s := range in {
		t := strings.TrimSpace(s)
		if t == "" || seen[t] {
			continue
		}
		seen[t] = true
		out = append(out, t)
	}
	return out
}
