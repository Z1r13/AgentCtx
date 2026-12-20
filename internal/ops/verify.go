package ops

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/Z1r13/AgentCtx/internal/model"
	"github.com/Z1r13/AgentCtx/internal/store"
)

type VerifyCheck struct {
	ID          string   `json:"id,omitempty"`
	Profile     string   `json:"profile,omitempty"`
	Criteria    []string `json:"criteria,omitempty"`
	Kind        string   `json:"kind,omitempty"` // profile|manual|result
	Status      string   `json:"status,omitempty"`
	Method      string   `json:"method,omitempty"`
	Source      string   `json:"source,omitempty"`
	Limitations string   `json:"limitations,omitempty"`
	Evidence    string   `json:"evidence,omitempty"`
}

type VerifyRequest struct {
	V               int           `json:"v,omitempty"`
	Task            string        `json:"task"`
	RequestID       string        `json:"request_id,omitempty"`
	Profile         string        `json:"profile,omitempty"`
	Criteria        []string      `json:"criteria,omitempty"`
	Checks          []VerifyCheck `json:"checks,omitempty"`
	ConfirmMutating bool          `json:"confirm_mutating,omitempty"`
	ForceRetry      bool          `json:"force_retry,omitempty"`
	AllowFlaky      bool          `json:"allow_flaky,omitempty"`
}

type VerifyCheckResult struct {
	ID           string   `json:"id"`
	Kind         string   `json:"kind"`
	Profile      string   `json:"profile,omitempty"`
	Command      string   `json:"command,omitempty"`
	Args         []string `json:"args,omitempty"`
	ExitCode     *int     `json:"exit_code,omitempty"`
	TimedOut     bool     `json:"timed_out,omitempty"`
	Status       string   `json:"status"`
	Summary      string   `json:"summary,omitempty"`
	Log          string   `json:"log,omitempty"`
	CoreVerified bool     `json:"core_verified"`
	Criteria     []string `json:"criteria,omitempty"`
	Method       string   `json:"method,omitempty"`
	Source       string   `json:"source,omitempty"`
	Limitations  string   `json:"limitations,omitempty"`
}

type VerifyResponse struct {
	V                int                 `json:"v"`
	Task             string              `json:"task"`
	Rev              int                 `json:"rev"`
	Hash             string              `json:"hash,omitempty"`
	Status           string              `json:"status"`
	Results          []VerifyCheckResult `json:"results"`
	Criteria         []criterionView     `json:"criteria"`
	Passed           []string            `json:"passed,omitempty"`
	Failed           []string            `json:"failed,omitempty"`
	Stale            []string            `json:"stale,omitempty"`
	Unverified       []string            `json:"unverified,omitempty"`
	Remaining        []string            `json:"remaining,omitempty"`
	ReadyToClose     bool                `json:"ready_to_close"`
	IdempotentReplay bool                `json:"idempotent_replay,omitempty"`
}

type boundedBuffer struct {
	buf       bytes.Buffer
	limit     int
	truncated bool
}

func (b *boundedBuffer) Write(p []byte) (int, error) {
	if b.buf.Len()+len(p) > b.limit {
		remain := b.limit - b.buf.Len()
		if remain > 0 {
			b.buf.Write(p[:remain])
		}
		b.truncated = true
		return len(p), nil
	}
	return b.buf.Write(p)
}

var (
	nodePassRe = regexp.MustCompile(`(?m)^#\s*pass\s+(\d+)`)
	nodeFailRe = regexp.MustCompile(`(?m)^#\s*fail\s+(\d+)`)
	goPassRe   = regexp.MustCompile(`(?m)^--- PASS:`)
	goFailRe   = regexp.MustCompile(`(?m)^--- FAIL:`)
	goOkRe     = regexp.MustCompile(`(?m)^ok\s+\S+`)
	dotnetPass = regexp.MustCompile(`(?i)Passed!.*?Failed:\s*(\d+),\s*Passed:\s*(\d+)`)
	errorLine  = regexp.MustCompile(`(?m)(?:^|\s)([A-Za-z0-9_./\\-]+\.(?:ts|tsx|js|jsx|mjs|cjs|cs|go|py|json)):(\d+)(?::(\d+))?`)
	errorWord  = regexp.MustCompile(`(?im)^.*(?:error|exception|fail(?:ed)?|assert).*$`)
)

func summarizeOutput(command string, args []string, exit *int, stdout, stderr string, timedOut bool, scopeChanged bool) string {
	var parts []string
	if timedOut {
		parts = append(parts, "TIMEOUT")
	}
	if exit != nil {
		parts = append(parts, fmt.Sprintf("exit=%d", *exit))
	}
	if scopeChanged {
		parts = append(parts, "source changed during check; needs recheck")
	}
	combined := stdout + "\n" + stderr
	counts := []string{}
	if m := nodePassRe.FindStringSubmatch(combined); m != nil {
		counts = append(counts, "node pass="+m[1])
	}
	if m := nodeFailRe.FindStringSubmatch(combined); m != nil {
		counts = append(counts, "node fail="+m[1])
	}
	gp := len(goPassRe.FindAllString(combined, -1))
	gf := len(goFailRe.FindAllString(combined, -1))
	if gp > 0 || gf > 0 || goOkRe.MatchString(combined) {
		counts = append(counts, fmt.Sprintf("go pass=%d fail=%d", gp, gf))
	}
	if m := dotnetPass.FindStringSubmatch(combined); m != nil {
		counts = append(counts, fmt.Sprintf("dotnet failed=%s passed=%s", m[1], m[2]))
	}
	if len(counts) > 0 {
		parts = append(parts, "tests: "+strings.Join(counts, ", "))
	}
	// Primary error lines with file:line locations.
	seen := map[string]bool{}
	var errs []string
	for _, m := range errorLine.FindAllStringSubmatch(combined, 8) {
		loc := m[1] + ":" + m[2]
		if m[3] != "" {
			loc += ":" + m[3]
		}
		if !seen[loc] {
			seen[loc] = true
			errs = append(errs, loc)
		}
	}
	if len(errs) > 0 {
		parts = append(parts, "locations: "+strings.Join(errs, ", "))
	}
	var errLines []string
	for _, line := range errorWord.FindAllString(combined, 6) {
		t := strings.TrimSpace(line)
		if t != "" && !seen[t] && len(t) < 240 {
			seen[t] = true
			errLines = append(errLines, t)
		}
	}
	if len(errLines) > 0 {
		parts = append(parts, "errors:\n"+strings.Join(errLines, "\n"))
	}
	// Bounded head/tail for unknown formats.
	if len(parts) == 0 || len(combined) > 4000 {
		text := strings.TrimSpace(combined)
		head := text
		tail := ""
		if len(text) > 2400 {
			head = text[:1200]
			tail = text[len(text)-1200:]
		}
		if len(parts) == 0 {
			parts = append(parts, "output (unknown format):")
		}
		parts = append(parts, head)
		if tail != "" {
			parts = append(parts, "…[middle omitted]…\n"+tail)
		}
	}
	s := store.Redact(strings.Join(parts, "\n"))
	if len(s) > 2000 {
		s = s[:2000] + "\n…[summary truncated]"
	}
	return s
}

func (o *Ops) Verify(req VerifyRequest) (*VerifyResponse, error) {
	w := o.W
	if req.V != 0 && req.V > model.APIVersion {
		return nil, model.NewError(model.ErrUnsupported, fmt.Sprintf("verify protocol version %d is not supported", req.V), "Use protocol v1.", false, nil)
	}
	if strings.TrimSpace(req.Task) == "" {
		return nil, model.NewError(model.ErrInvalid, "verify requires a task ID", "Pass task from resume.", false, nil)
	}
	if req.RequestID == "" {
		req.RequestID = store.NewRequestID()
	}
	fp := store.FingerprintJSON(req)
	reqs := w.LoadRequests()
	if rec, ok := reqs[req.RequestID]; ok {
		if rec.Fingerprint != fp {
			return nil, model.NewError(model.ErrIdempotency, "request_id was already used with a different payload", "Use a new request_id for a different verification.", false, map[string]any{"request_id": req.RequestID})
		}
		var resp VerifyResponse
		b, _ := json.Marshal(rec.Response)
		_ = json.Unmarshal(b, &resp)
		resp.IdempotentReplay = true
		return &resp, nil
	}
	checks := req.Checks
	if len(checks) == 0 && req.Profile != "" {
		checks = []VerifyCheck{{Profile: req.Profile, Criteria: req.Criteria, Kind: "profile"}}
	}
	if len(checks) == 0 {
		return nil, model.NewError(model.ErrInvalid, "verify requires checks or a profile", "Pass checks with an allowed profile or manual/result evidence; arbitrary shell commands are not accepted.", false, nil)
	}
	unlock, err := w.Lock(req.Task)
	if err != nil {
		return nil, err
	}
	defer unlock()
	task, err := w.FindTask(req.Task)
	if err != nil {
		return nil, err
	}
	if task.Status == "cancelled" {
		return nil, model.NewError(model.ErrTransition, "cannot verify a cancelled task", "Reopen the task first.", false, map[string]any{"status": task.Status})
	}
	es := w.LoadEvidence()
	// Crash recovery: the card already carries this request marker (crash
	// after card replace, before journal save). Return the accepted result
	// without re-running the check.
	if task.LastRequest == req.RequestID && task.LastFp == fp {
		views := criteriaViews(w, es, task)
		results := resultsFromEvidence(es, task.ID, req.RequestID)
		resp := buildVerifyResponse(task, results, views)
		resp.Status = task.Status
		resp.IdempotentReplay = true
		reqs = w.LoadRequests()
		reqs[req.RequestID] = model.RequestRecord{Fingerprint: fp, Response: resp}
		_ = w.SaveRequests(reqs)
		return resp, nil
	}
	critMap := map[string]model.Criterion{}
	for _, c := range task.Acceptance {
		critMap[c.ID] = c
	}
	// Crash recovery: evidence already recorded for this request id (crash
	// after evidence save, before card write). Reuse it instead of rerunning a
	// potentially mutating command.
	existing := map[string]bool{}
	for _, byCrit := range es.Tasks[task.ID] {
		for _, ev := range byCrit {
			if ev.RequestID == req.RequestID {
				existing[ev.CheckID+"|"+ev.Criterion] = true
			}
		}
	}
	scopeHash, files, _ := w.ScopeFingerprint(task.Scope, scopeRefsFor(task))
	var results []VerifyCheckResult
	if len(existing) > 0 {
		results = resultsFromEvidence(es, task.ID, req.RequestID)
	} else {
		for i, chk := range checks {
			checkID := chk.ID
			if checkID == "" {
				if chk.Profile != "" {
					checkID = chk.Profile
				} else {
					checkID = fmt.Sprintf("check-%d", i+1)
				}
			}
			kind := strings.ToLower(chk.Kind)
			if kind == "" {
				if chk.Profile != "" {
					kind = "profile"
				} else if chk.Status != "" {
					kind = "result"
				} else {
					kind = "manual"
				}
			}
			if kind != "profile" && kind != "manual" && kind != "result" {
				return nil, model.NewError(model.ErrInvalid, "unknown check kind: "+chk.Kind, "Use profile, manual or result.", false, nil)
			}
			critIDs := chk.Criteria
			if len(critIDs) == 0 {
				if len(req.Criteria) > 0 && len(checks) == 1 {
					critIDs = req.Criteria
				} else {
					for _, c := range task.Acceptance {
						critIDs = append(critIDs, c.ID)
					}
				}
			}
			if len(critIDs) == 0 {
				return nil, model.NewError(model.ErrInvalid, "check "+checkID+" has no criteria to verify", "Add acceptance criteria with checkpoint first.", false, nil)
			}
			for _, cid := range critIDs {
				if _, ok := critMap[cid]; !ok {
					return nil, model.NewError(model.ErrInvalid, "unknown criterion: "+cid, "Use criterion IDs from the task card.", false, map[string]any{"criterion": cid, "known": sortedCriteria(task.Acceptance)})
				}
			}
			res := VerifyCheckResult{ID: checkID, Kind: kind, Profile: chk.Profile, Criteria: critIDs, Method: chk.Method, Source: chk.Source, Limitations: chk.Limitations}
			switch kind {
			case "profile":
				profileName := chk.Profile
				prof, ok := w.Config.Checks[profileName]
				if !ok {
					return nil, model.NewError(model.ErrUnsupported, "check profile is not configured: "+profileName, "Add [checks."+profileName+"] to .ai/config.toml; verify never accepts arbitrary shell commands.", false, map[string]any{"profile": profileName, "configured": store.SortedKeys(w.Config.Checks)})
				}
				res.Profile = profileName
				res.Command = prof.Command
				res.Args = prof.Args
				if prof.Mutating {
					if !req.ConfirmMutating {
						return nil, model.NewError(model.ErrPermission, "check profile "+profileName+" is marked mutating", "Confirm the command is safe to run with confirm_mutating=true; AgentCtx does not rerun potentially mutating checks automatically.", false, map[string]any{"profile": profileName, "mutating": true})
					}
					if prior := findPriorEvidence(es, task.ID, profileName, scopeHash); prior != nil && !req.ForceRetry {
						return nil, model.NewError(model.ErrPermission, "mutating check "+profileName+" was already run on this code state", "Review the prior evidence, then pass force_retry=true only if rerunning is safe.", false, map[string]any{"profile": profileName, "prior_at": prior.At, "prior_status": prior.Status, "scope_hash": scopeHash})
					}
				}
				// Loop guard for repeated failures with identical inputs/state.
				if !req.ForceRetry && !req.AllowFlaky {
					if prior := failedAttempts(es, task.ID, profileName, prof.Command, prof.Args, scopeHash); len(prior) >= 2 {
						var attempts []map[string]any
						for _, p := range prior {
							attempts = append(attempts, map[string]any{"at": p.At, "exit_code": p.ExitCode, "summary": p.Summary})
						}
						return nil, model.NewError(model.ErrLoop, fmt.Sprintf("check %s already failed %d times with unchanged inputs", profileName, len(prior)), "Inspect the prior failures and change the cause, change the code/environment, or pass allow_flaky=true for a deliberate flaky-test check.", false, map[string]any{"profile": profileName, "attempts": attempts})
					}
				}
				timeout := prof.TimeoutSec
				if timeout <= 0 {
					timeout = 120
				}
				if timeout > 600 {
					timeout = 600
				}
				ctx, cancel := context.WithTimeout(context.Background(), time.Duration(timeout)*time.Second)
				cmd := exec.CommandContext(ctx, prof.Command, prof.Args...)
				cmd.Dir = w.Root
				if prof.Cwd != "" {
					cd, cerr := w.SafeJoin(prof.Cwd)
					if cerr != nil {
						cancel()
						return nil, cerr
					}
					cmd.Dir = cd
				}
				cmd.Env = append(os.Environ(), "AGENTCTX_TASK="+task.ID, "AGENTCTX_ROOT="+w.Root, "AGENTCTX_CHECK="+profileName, "AGENTCTX=1")
				var outBuf, errBuf boundedBuffer
				outBuf.limit = 256 * 1024
				errBuf.limit = 256 * 1024
				cmd.Stdout = &outBuf
				cmd.Stderr = &errBuf
				start := time.Now()
				runErr := cmd.Run()
				cancel()
				elapsed := time.Since(start)
				timedOut := errors.Is(ctx.Err(), context.DeadlineExceeded)
				exitCode := 0
				if runErr != nil {
					var ee *exec.ExitError
					if errors.As(runErr, &ee) {
						exitCode = ee.ExitCode()
					} else if timedOut {
						exitCode = 124
					} else {
						exitCode = 127
					}
				}
				// If state changed during the run, the result cannot be trusted as fresh.
				afterHash, _, _ := w.ScopeFingerprint(task.Scope, scopeRefsFor(task))
				changedDuring := afterHash != scopeHash
				status := "passed"
				if runErr != nil {
					status = "failed"
				}
				if changedDuring {
					status = "stale"
				}
				summary := summarizeOutput(prof.Command, prof.Args, &exitCode, outBuf.buf.String(), errBuf.buf.String(), timedOut, changedDuring)
				summary += fmt.Sprintf("\nelapsed=%s", elapsed.Round(time.Millisecond))
				logData := "cmd: " + prof.Command + " " + strings.Join(prof.Args, " ") + "\n" + outBuf.buf.String() + "\n--- stderr ---\n" + errBuf.buf.String()
				logPath, logTrunc := w.SaveLog(task.ID+"-"+profileName, []byte(logData), 64*1024)
				if logPath != "" {
					summary += "\nlog=" + logPath
				}
				res.Status = status
				res.ExitCode = &exitCode
				res.TimedOut = timedOut
				res.Summary = summary
				res.Log = logPath
				res.CoreVerified = true
				// Evidence recorded only if not already recorded by a crashed attempt.
				for _, cid := range critIDs {
					key := checkID + "|" + cid
					if existing[key] {
						continue
					}
					ev := model.Evidence{Task: task.ID, Criterion: cid, RequestID: req.RequestID, Status: status, CoreVerified: true, CheckID: checkID, Profile: profileName, Command: prof.Command, Args: prof.Args, ExitCode: &exitCode, TimedOut: timedOut, At: store.Now(), ScopeHash: scopeHash, FileHashes: files, Summary: summary, Truncated: outBuf.truncated || errBuf.truncated || logTrunc}
					es.Add(ev)
					existing[key] = true
				}
			case "manual", "result":
				status := strings.ToLower(strings.TrimSpace(chk.Status))
				if status == "" {
					return nil, model.NewError(model.ErrInvalid, "check "+checkID+" requires status for "+kind+" evidence", "Use passed, failed, not_run or unavailable.", false, nil)
				}
				switch status {
				case "passed", "failed", "not_run", "unavailable":
				default:
					return nil, model.NewError(model.ErrInvalid, "invalid check status: "+chk.Status, "Use passed, failed, not_run or unavailable.", false, nil)
				}
				method := strings.TrimSpace(chk.Method)
				source := strings.TrimSpace(chk.Source)
				limitations := strings.TrimSpace(chk.Limitations)
				if status == "passed" && (method == "" && source == "") {
					return nil, model.NewError(model.ErrInvalid, "a passed "+kind+" check requires method and source", "Describe how it was checked (method), the source of confirmation and limitations; agent-reported evidence is marked core_verified=false.", false, nil)
				}
				if kind == "manual" && status == "passed" && method == "" {
					return nil, model.NewError(model.ErrInvalid, "manual check requires method", "State the manual procedure, source of confirmation and limitations.", false, nil)
				}
				if limitations == "" {
					limitations = "not specified"
				}
				summary := fmt.Sprintf("%s check: status=%s method=%s source=%s limitations=%s", kind, status, method, source, limitations)
				if chk.Evidence != "" {
					summary += " evidence=" + chk.Evidence
				}
				res.Status = status
				res.Summary = store.Redact(summary)
				res.CoreVerified = false
				res.Method = method
				res.Source = source
				res.Limitations = limitations
				for _, cid := range critIDs {
					key := checkID + "|" + cid
					if existing[key] {
						continue
					}
					es.Add(model.Evidence{Task: task.ID, Criterion: cid, RequestID: req.RequestID, Status: status, CoreVerified: false, CheckID: checkID, Method: method, Source: source, Limitations: limitations, At: store.Now(), ScopeHash: scopeHash, FileHashes: files, Summary: store.Redact(summary)})
					existing[key] = true
				}
			}
			results = append(results, res)
		}
	}
	if err := w.SaveEvidence(es); err != nil {
		return nil, err
	}
	// Update the card: checkboxes reflect only fresh passing evidence; checks
	// section lists the current evidence summary.
	views := criteriaViews(w, es, task)
	for i := range task.Acceptance {
		for _, v := range views {
			if v.ID == task.Acceptance[i].ID {
				task.Acceptance[i].Done = v.Status == "passed" && v.Fresh
			}
		}
	}
	task.Checks = renderChecks(task, views)
	// Preserve checkpoint hash: verification does not reset drift since the
	// last confirmed checkpoint.
	prevRev := task.Rev
	task.Rev++
	task.LastRequest = req.RequestID
	task.LastFp = fp
	hash, err := w.SaveTask(task)
	if err != nil {
		return nil, err
	}
	task.Hash = hash
	_, _ = o.saveCheckpointSnapshot(task)
	resp := buildVerifyResponse(task, results, views)
	resp.Status = task.Status
	// Journal after card write; crash recovery via evidence RequestID and
	// last_request marker.
	reqs = w.LoadRequests()
	reqs[req.RequestID] = model.RequestRecord{Fingerprint: fp, Response: resp}
	if err := w.SaveRequests(reqs); err != nil {
		return nil, err
	}
	_ = prevRev
	return resp, nil
}

func renderChecks(task *model.Task, views []criterionView) []string {
	var out []string
	for _, v := range views {
		mark := "not_run"
		core := "agent-reported"
		ev := ""
		if v.Core {
			core = "core-verified"
		}
		if v.Fresh {
			mark = v.Status
		} else if v.Status != "not_run" {
			mark = "stale"
		}
		if v.Summary != "" {
			first := strings.SplitN(v.Summary, "\n", 2)[0]
			ev = " — " + first
		}
		out = append(out, fmt.Sprintf("- %s: %s (%s, %s)%s", v.ID, mark, core, "fresh", ev))
		if !v.Fresh && v.Status != "not_run" {
			out[len(out)-1] = fmt.Sprintf("- %s: %s (%s, needs recheck)", v.ID, mark, core)
		}
	}
	return out
}

func buildVerifyResponse(task *model.Task, results []VerifyCheckResult, views []criterionView) *VerifyResponse {
	resp := &VerifyResponse{V: model.APIVersion, Task: task.ID, Rev: task.Rev, Hash: task.Hash, Status: task.Status, Results: results, Criteria: views, Unverified: unverifiedLabels(views), Remaining: remainingCriteria(views)}
	for _, v := range views {
		switch {
		case v.Status == "passed" && v.Fresh:
			resp.Passed = append(resp.Passed, v.ID)
		case v.Status == "failed":
			resp.Failed = append(resp.Failed, v.ID)
		case v.Status == "stale":
			resp.Stale = append(resp.Stale, v.ID)
		}
	}
	resp.ReadyToClose = len(task.Acceptance) > 0 && len(resp.Remaining) == 0
	return resp
}

func sortedCriteria(cs []model.Criterion) []string {
	out := make([]string, 0, len(cs))
	for _, c := range cs {
		out = append(out, c.ID)
	}
	return out
}

func resultsFromEvidence(es *store.EvidenceStore, task, requestID string) []VerifyCheckResult {
	byCheck := map[string]*VerifyCheckResult{}
	var order []string
	if es.Tasks == nil {
		return nil
	}
	for _, list := range es.Tasks[task] {
		for _, ev := range list {
			if ev.RequestID != requestID {
				continue
			}
			r, ok := byCheck[ev.CheckID]
			if !ok {
				r = &VerifyCheckResult{ID: ev.CheckID, Kind: "profile", Profile: ev.Profile, Command: ev.Command, Args: ev.Args, ExitCode: ev.ExitCode, TimedOut: ev.TimedOut, Status: ev.Status, Summary: ev.Summary, CoreVerified: ev.CoreVerified, Method: ev.Method, Source: ev.Source, Limitations: ev.Limitations}
				if ev.Command == "" {
					r.Kind = "manual"
				}
				byCheck[ev.CheckID] = r
				order = append(order, ev.CheckID)
			}
			r.Criteria = append(r.Criteria, ev.Criterion)
		}
	}
	sort.Strings(order)
	out := make([]VerifyCheckResult, 0, len(order))
	for _, id := range order {
		out = append(out, *byCheck[id])
	}
	return out
}

func findPriorEvidence(es *store.EvidenceStore, task, profile, scopeHash string) *model.Evidence {
	if es.Tasks == nil {
		return nil
	}
	var latest *model.Evidence
	for _, list := range es.Tasks[task] {
		for i := range list {
			ev := &list[i]
			if ev.Profile == profile && ev.ScopeHash == scopeHash {
				cp := *ev
				if latest == nil || cp.At > latest.At {
					latest = &cp
				}
			}
		}
	}
	return latest
}

func failedAttempts(es *store.EvidenceStore, task, checkID, command string, args []string, scopeHash string) []model.Evidence {
	if es.Tasks == nil {
		return nil
	}
	seen := map[string]bool{}
	var out []model.Evidence
	for _, list := range es.Tasks[task] {
		for _, ev := range list {
			if ev.CoreVerified && ev.CheckID == checkID && ev.Command == command && strings.Join(ev.Args, "\x00") == strings.Join(args, "\x00") && ev.ScopeHash == scopeHash && ev.Status == "failed" {
				key := ev.At + "|" + ev.CheckID + "|" + ev.Criterion
				if seen[key] {
					continue
				}
				seen[key] = true
				out = append(out, ev)
			}
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].At < out[j].At })
	// Deduplicate by timestamp across criteria: one command run creates one
	// evidence per criterion, so collapse to unique timestamps.
	var uniq []model.Evidence
	lastAt := ""
	for _, e := range out {
		if e.At != lastAt {
			uniq = append(uniq, e)
			lastAt = e.At
		}
	}
	return uniq
}

var _ = strconv.Itoa
