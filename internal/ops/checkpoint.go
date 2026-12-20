package ops

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"github.com/Z1r13/AgentCtx/internal/model"
	"github.com/Z1r13/AgentCtx/internal/store"
)

type CheckpointRequest struct {
	V           int                `json:"v,omitempty"`
	Op          string             `json:"op"`
	RequestID   string             `json:"request_id,omitempty"`
	Task        string             `json:"task,omitempty"`
	ExpectedRev int                `json:"expected_rev,omitempty"`
	IfMatch     string             `json:"if_match,omitempty"`
	Goal        string             `json:"goal,omitempty"`
	Constraints *[]string          `json:"constraints,omitempty"`
	Acceptance  *[]model.Criterion `json:"acceptance,omitempty"`
	Scope       *[]string          `json:"scope,omitempty"`
	DependsOn   *[]string          `json:"depends_on,omitempty"`
	Refs        *[]string          `json:"refs,omitempty"`
	Next        *string            `json:"next,omitempty"`
	State       *string            `json:"state,omitempty"`
	Status      string             `json:"status,omitempty"`
	Checks      *[]string          `json:"checks,omitempty"`
}

type CheckpointResponse struct {
	V                      int      `json:"v"`
	Task                   string   `json:"task,omitempty"`
	Rev                    int      `json:"rev,omitempty"`
	Status                 string   `json:"status,omitempty"`
	Card                   string   `json:"card,omitempty"`
	Hash                   string   `json:"hash,omitempty"`
	CheckpointHash         string   `json:"checkpoint_hash,omitempty"`
	IdempotentReplay       bool     `json:"idempotent_replay,omitempty"`
	Remaining              []string `json:"remaining,omitempty"`
	Unverified             []string `json:"unverified,omitempty"`
	Conflicts              []string `json:"conflicts,omitempty"`
	ChangedSinceCheckpoint []string `json:"changed_since_checkpoint,omitempty"`
	NextStep               string   `json:"next_step,omitempty"`
	StatusChanged          bool     `json:"status_changed,omitempty"`
}

func taskIDForRequest(projectID, requestID string) string {
	h := store.HashBytes([]byte(projectID + "\x00" + requestID))
	return model.TaskIDPrefix + strings.ToUpper(h[:6])
}

func (o *Ops) Checkpoint(req CheckpointRequest) (*CheckpointResponse, error) {
	w := o.W
	if req.V != 0 && req.V > model.APIVersion {
		return nil, model.NewError(model.ErrUnsupported, fmt.Sprintf("checkpoint protocol version %d is not supported", req.V), "Use protocol v1.", false, nil)
	}
	op := strings.ToLower(strings.TrimSpace(req.Op))
	if op == "" {
		op = "update"
	}
	switch op {
	case "create", "update", "close", "reopen", "cancel":
	default:
		return nil, model.NewError(model.ErrInvalid, "unknown checkpoint op: "+req.Op, "Use create, update, close, reopen or cancel.", false, nil)
	}
	if req.RequestID == "" {
		req.RequestID = store.NewRequestID()
	}
	fp := store.FingerprintJSON(req)
	if err := w.EnsureConfig(); err != nil {
		return nil, err
	}
	// Idempotency journal lookup first.
	reqs := w.LoadRequests()
	if rec, ok := reqs[req.RequestID]; ok {
		if rec.Fingerprint != fp {
			return nil, model.NewError(model.ErrIdempotency, "request_id was already used with a different payload", "Use a new request_id for a new change; the original result is unchanged.", false, map[string]any{"request_id": req.RequestID})
		}
		var resp CheckpointResponse
		b, _ := json.Marshal(rec.Response)
		_ = json.Unmarshal(b, &resp)
		resp.IdempotentReplay = true
		return &resp, nil
	}

	var taskID string
	var task *model.Task
	var oldStatus string
	if op == "create" {
		taskID = taskIDForRequest(w.Config.ProjectID, req.RequestID)
		if existing, err := w.FindTask(taskID); err == nil {
			// Crash between card replace and request journal write: the card
			// carries the request marker, so a retry is still idempotent.
			if existing.LastRequest == req.RequestID && existing.LastFp == fp {
				resp, rerr := o.checkpointResponse(existing)
				if rerr != nil {
					return nil, rerr
				}
				resp.IdempotentReplay = true
				reqs[req.RequestID] = model.RequestRecord{Fingerprint: fp, Response: resp}
				_ = w.SaveRequests(reqs)
				return resp, nil
			}
			return nil, model.NewError(model.ErrIdempotency, "derived task ID already exists for a different create request", "Use a new request_id.", false, map[string]any{"task": taskID})
		}
	} else {
		if strings.TrimSpace(req.Task) == "" {
			return nil, model.NewError(model.ErrInvalid, "task ID is required for checkpoint "+op, "Pass task from resume/checkpoint.", false, nil)
		}
		t, err := w.FindTask(strings.TrimSpace(req.Task))
		if err != nil {
			return nil, err
		}
		task = t
		taskID = t.ID
		oldStatus = t.Status
	}

	unlock, err := w.Lock(taskID)
	if err != nil {
		return nil, err
	}
	defer unlock()

	// Re-read under the lock to avoid lost updates.
	if op != "create" {
		t, err := w.FindTask(taskID)
		if err != nil {
			return nil, err
		}
		task = t
		// Re-check journal under lock.
		reqs = w.LoadRequests()
		if rec, ok := reqs[req.RequestID]; ok {
			if rec.Fingerprint != fp {
				return nil, model.NewError(model.ErrIdempotency, "request_id was already used with a different payload", "Use a new request_id for a new change.", false, map[string]any{"request_id": req.RequestID})
			}
			var resp CheckpointResponse
			b, _ := json.Marshal(rec.Response)
			_ = json.Unmarshal(b, &resp)
			resp.IdempotentReplay = true
			return &resp, nil
		}
		// Accepted-write recovery: card already carries this request marker
		// (e.g. crash after atomic replace, before journal save).
		if task.LastRequest == req.RequestID && task.LastFp == fp && task.Rev != req.ExpectedRev {
			resp, rerr := o.checkpointResponse(task)
			if rerr != nil {
				return nil, rerr
			}
			resp.IdempotentReplay = true
			reqs[req.RequestID] = model.RequestRecord{Fingerprint: fp, Response: resp}
			_ = w.SaveRequests(reqs)
			return resp, nil
		}
		if err := o.checkFreshness(task, req); err != nil {
			return nil, err
		}
	}

	if op == "create" {
		if strings.TrimSpace(req.Goal) == "" {
			return nil, model.NewError(model.ErrInvalid, "create requires a non-empty goal", "Pass goal plus constraints, acceptance and next.", false, nil)
		}
		status := req.Status
		if status == "" {
			status = "active"
		}
		if !model.ValidStatus(status) {
			return nil, model.NewError(model.ErrInvalid, "invalid status: "+status, "Use one of: "+strings.Join(model.Statuses, ", "), false, nil)
		}
		task = &model.Task{Schema: model.SchemaVersion, ID: taskID, Rev: 1, Status: status, Goal: strings.TrimSpace(req.Goal), Scope: []string{}, DependsOn: []string{}}
		applyCheckpointFields(task, req)
		if len(task.Acceptance) > 0 {
			task.Acceptance = normalizeCriteria(task.Acceptance)
		}
		if err := o.validateGraph(task); err != nil {
			return nil, err
		}
		if err := o.validateTransition("", task.Status); err != nil {
			return nil, err
		}
	} else {
		if task.Rev != req.ExpectedRev && req.ExpectedRev != 0 {
			// last_request recovery was already handled above; genuine conflict.
			return nil, conflictError(task, req)
		}
		if req.ExpectedRev == 0 && req.IfMatch == "" {
			return nil, model.NewError(model.ErrInvalid, "expected_rev or if_match is required for updates", "Call resume/checkpoint to get the current rev and hash.", false, nil)
		}
		if req.ExpectedRev != 0 && task.Rev != req.ExpectedRev {
			return nil, conflictError(task, req)
		}
		if req.IfMatch != "" && req.IfMatch != task.Hash {
			return nil, conflictError(task, req)
		}
		// Detect a manual edit that did not bump rev: compare with the local
		// snapshot of the last accepted write. Supplying if_match equal to the
		// current manual hash acknowledges the manual content and allows the
		// write (the caller merged it).
		if req.IfMatch == "" {
			if snap := loadSnapshot(w, task.ID); snap != nil && snap.Rev == task.Rev && snap.CardHash != "" && snap.CardHash != task.Hash {
				return nil, model.NewError(model.ErrRevision, "task card was edited outside AgentCtx without changing rev", "Re-read the task with resume, merge the manual edit, then retry with the current rev and hash; the manual file was left untouched.", false, map[string]any{"expected_rev": req.ExpectedRev, "current_rev": task.Rev, "expected_hash": req.IfMatch, "current_hash": task.Hash, "manual_edit": true})
			}
		}
		prevStatus := task.Status
		applyCheckpointFields(task, req)
		// Apply op semantics.
		targetStatus := prevStatus
		if op == "update" && req.Status != "" {
			targetStatus = req.Status
		}
		switch op {
		case "close":
			targetStatus = "done"
		case "reopen":
			if prevStatus != "done" && prevStatus != "cancelled" {
				return nil, model.NewError(model.ErrTransition, "reopen is only valid for done or cancelled tasks (current status: "+prevStatus+")", "Use update to change an active task status.", false, map[string]any{"current_status": prevStatus})
			}
			if req.Status != "" {
				targetStatus = req.Status
			} else {
				targetStatus = "active"
			}
		case "cancel":
			targetStatus = "cancelled"
		}
		if !model.ValidStatus(targetStatus) {
			return nil, model.NewError(model.ErrInvalid, "invalid status: "+targetStatus, "Use one of: "+strings.Join(model.Statuses, ", "), false, nil)
		}
		if targetStatus != prevStatus {
			if !model.CanTransition(prevStatus, targetStatus) {
				return nil, model.NewError(model.ErrTransition, fmt.Sprintf("transition %s -> %s is not allowed", prevStatus, targetStatus), "Use an allowed transition: "+strings.Join(model.AllowedTransitions[prevStatus], ", "), false, map[string]any{"from": prevStatus, "to": targetStatus, "allowed": model.AllowedTransitions[prevStatus]})
			}
		}
		if err := o.validateGraph(task); err != nil {
			return nil, err
		}
		if err := o.checkDependencies(task, targetStatus); err != nil {
			return nil, err
		}
		if targetStatus == "done" && prevStatus != "done" {
			if err := o.checkCriteriaForDone(task); err != nil {
				return nil, err
			}
			for i := range task.Acceptance {
				task.Acceptance[i].Done = true
			}
		}
		task.Status = targetStatus
	}

	// Snapshot current source state before writing; checkpoint_hash makes drift
	// detection portable across machines and cache deletion.
	scopeHash, files, missing := w.ScopeFingerprint(task.Scope, scopeRefsFor(task))
	_ = files
	_ = missing
	task.CheckpointHash = scopeHash
	task.Rev++
	if op == "create" {
		task.Rev = 1
	}
	task.LastRequest = req.RequestID
	task.LastFp = fp
	// Keep acceptance IDs stable/unique.
	if len(task.Acceptance) > 0 {
		task.Acceptance = normalizeCriteria(task.Acceptance)
	}
	hash, err := w.SaveTask(task)
	if err != nil {
		return nil, err
	}
	task.Hash = hash
	_, _ = o.saveCheckpointSnapshot(task)
	// Snapshot technical recovery point (bounded, local).
	_, _ = w.Snapshot(task.ID, map[string]any{"task": task.ID, "rev": task.Rev, "status": task.Status, "hash": hash, "checkpoint_hash": scopeHash, "at": store.Now()})

	resp, err := o.checkpointResponse(task)
	if err != nil {
		return nil, err
	}
	resp.StatusChanged = oldStatus != "" && oldStatus != task.Status
	// Journal write after the card replace: crash between them is recovered
	// via the last_request/last_fp marker in the card.
	reqs = w.LoadRequests()
	reqs[req.RequestID] = model.RequestRecord{Fingerprint: fp, Response: resp}
	if err := w.SaveRequests(reqs); err != nil {
		return nil, err
	}
	return resp, nil
}

func applyCheckpointFields(task *model.Task, req CheckpointRequest) {
	if req.Goal != "" {
		task.Goal = strings.TrimSpace(req.Goal)
	}
	if req.Constraints != nil {
		task.Constraints = dedupeStrings(*req.Constraints)
	}
	if req.Acceptance != nil {
		task.Acceptance = normalizeCriteria(*req.Acceptance)
	}
	if req.Scope != nil {
		task.Scope = dedupeStrings(*req.Scope)
	}
	if req.DependsOn != nil {
		task.DependsOn = dedupeStrings(*req.DependsOn)
	}
	if req.Refs != nil {
		task.Refs = dedupeStrings(*req.Refs)
	}
	if req.Next != nil {
		task.Next = strings.TrimSpace(*req.Next)
	}
	if req.State != nil {
		task.State = strings.TrimSpace(*req.State)
	}
	if req.Checks != nil {
		task.Checks = append([]string{}, (*req.Checks)...)
	}
}

func normalizeCriteria(in []model.Criterion) []model.Criterion {
	used := map[string]bool{}
	auto := 0
	out := make([]model.Criterion, 0, len(in))
	for _, c := range in {
		text := strings.TrimSpace(c.Text)
		if text == "" && c.ID == "" {
			continue
		}
		id := strings.TrimSpace(c.ID)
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
			for i := 1; ; i++ {
				cand := fmt.Sprintf("%s_%d", id, i)
				if !used[cand] {
					id = cand
					break
				}
			}
		}
		used[id] = true
		out = append(out, model.Criterion{ID: id, Text: text, Done: c.Done})
	}
	return out
}

func (o *Ops) checkFreshness(task *model.Task, req CheckpointRequest) error {
	if req.IfMatch != "" && req.IfMatch != task.Hash {
		return conflictError(task, req)
	}
	if req.ExpectedRev != 0 && task.Rev != req.ExpectedRev {
		return conflictError(task, req)
	}
	return nil
}

func conflictError(task *model.Task, req CheckpointRequest) error {
	return model.NewError(model.ErrRevision, "task revision conflict", "Call resume to read the current card, merge changes, then retry with the current rev and hash; no edits were lost.", false, map[string]any{
		"task":           task.ID,
		"expected_rev":   req.ExpectedRev,
		"current_rev":    task.Rev,
		"expected_hash":  req.IfMatch,
		"current_hash":   task.Hash,
		"current_status": task.Status,
		"current_goal":   task.Goal,
		"current_next":   task.Next,
	})
}

func (o *Ops) checkpointResponse(task *model.Task) (*CheckpointResponse, error) {
	w := o.W
	es := w.LoadEvidence()
	views := criteriaViews(w, es, task)
	resp := &CheckpointResponse{
		V:              model.APIVersion,
		Task:           task.ID,
		Rev:            task.Rev,
		Status:         task.Status,
		Card:           task.Path,
		Hash:           task.Hash,
		CheckpointHash: task.CheckpointHash,
		Remaining:      remainingCriteria(views),
		Unverified:     unverifiedLabels(views),
		NextStep:       task.Next,
	}
	return resp, nil
}

func (o *Ops) validateGraph(task *model.Task) error {
	w := o.W
	// Missing dependencies and cycles are checked against all cards.
	all, loadErr := w.LoadTasks()
	if loadErr != nil {
		if _, ok := loadErr.(*model.Error); ok {
			// Corrupt unrelated cards do not block writing a valid card, but a
			// corrupt dependency does; loadTasks returns valid ones too.
			if len(all) == 0 {
				return loadErr
			}
		} else {
			return loadErr
		}
	}
	byID := map[string]*model.Task{}
	for _, t := range all {
		byID[t.ID] = t
	}
	byID[task.ID] = task
	for _, dep := range task.DependsOn {
		if dep == task.ID {
			return model.NewError(model.ErrCycle, "task cannot depend on itself", "Remove the self-dependency.", false, map[string]any{"task": task.ID, "cycle": []string{task.ID, dep}})
		}
		if _, ok := byID[dep]; !ok {
			return model.NewError(model.ErrMissingDep, "dependency does not exist: "+dep, "Create the dependency task or remove it from depends_on.", false, map[string]any{"task": task.ID, "missing": dep})
		}
	}
	// DFS cycle detection.
	const (
		white = 0
		gray  = 1
		black = 2
	)
	color := map[string]int{}
	var stack []string
	var visit func(id string) error
	visit = func(id string) error {
		color[id] = gray
		stack = append(stack, id)
		t := byID[id]
		if t != nil {
			for _, dep := range t.DependsOn {
				if byID[dep] == nil {
					continue
				}
				switch color[dep] {
				case gray:
					idx := 0
					for i, s := range stack {
						if s == dep {
							idx = i
							break
						}
					}
					cycle := append(append([]string{}, stack[idx:]...), dep)
					return model.NewError(model.ErrCycle, "dependency cycle detected: "+strings.Join(cycle, " -> "), "Break the cycle in depends_on.", false, map[string]any{"cycle": cycle})
				case white:
					if err := visit(dep); err != nil {
						return err
					}
				}
			}
		}
		stack = stack[:len(stack)-1]
		color[id] = black
		return nil
	}
	ids := make([]string, 0, len(byID))
	for id := range byID {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		if color[id] == white {
			if err := visit(id); err != nil {
				return err
			}
		}
	}
	return nil
}

func (o *Ops) checkDependencies(task *model.Task, targetStatus string) error {
	if targetStatus != "done" && targetStatus != "verification" {
		return nil
	}
	for _, dep := range task.DependsOn {
		dt, err := o.W.FindTask(dep)
		if err != nil {
			return model.NewError(model.ErrMissingDep, "dependency does not exist: "+dep, "Create the dependency or remove it.", false, map[string]any{"task": task.ID, "missing": dep})
		}
		if dt.Status == "cancelled" {
			return model.NewError(model.ErrDependency, "dependency "+dep+" is cancelled, not done", "Reopen the dependency, remove it, or explicitly descope the requirement; a cancelled task is never treated as done.", false, map[string]any{"task": task.ID, "dependency": dep, "dependency_status": dt.Status})
		}
		if targetStatus == "done" && dt.Status != "done" {
			return model.NewError(model.ErrDependency, "dependency "+dep+" is not done (status: "+dt.Status+")", "Finish the dependency first or remove it from depends_on.", false, map[string]any{"task": task.ID, "dependency": dep, "dependency_status": dt.Status})
		}
	}
	return nil
}

func (o *Ops) checkCriteriaForDone(task *model.Task) error {
	if len(task.Acceptance) == 0 {
		return model.NewError(model.ErrCriteria, "cannot close a task without acceptance criteria and fresh evidence", "Add acceptance criteria with checkpoint and verify them; completion is never inferred from worktree changes.", false, map[string]any{"task": task.ID, "criteria": []criterionView{}})
	}
	es := o.W.LoadEvidence()
	views := criteriaViews(o.W, es, task)
	var bad []criterionView
	var names []string
	for _, v := range views {
		if v.Status != "passed" || !v.Fresh {
			bad = append(bad, v)
			names = append(names, v.ID)
		}
	}
	if len(bad) > 0 {
		return model.NewError(model.ErrCriteria, "criteria lack fresh passing evidence: "+strings.Join(names, ", "), "Run verify for the listed criteria on the current code state; the task stays open.", false, map[string]any{"task": task.ID, "criteria": bad})
	}
	return nil
}

func (o *Ops) validateTransition(from, to string) error {
	if from == "" {
		return nil
	}
	if !model.CanTransition(from, to) {
		return model.NewError(model.ErrTransition, fmt.Sprintf("transition %s -> %s is not allowed", from, to), "Use an allowed transition.", false, map[string]any{"from": from, "to": to})
	}
	return nil
}
