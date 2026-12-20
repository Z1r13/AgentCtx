package ops

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/Z1r13/AgentCtx/internal/model"
	"github.com/Z1r13/AgentCtx/internal/store"
)

func copyTree(t *testing.T, src, dst string) {
	t.Helper()
	err := filepath.WalkDir(src, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(src, path)
		if rel == "." {
			return nil
		}
		if d.IsDir() {
			if d.Name() == ".git" || d.Name() == "local" {
				return filepath.SkipDir
			}
			return os.MkdirAll(filepath.Join(dst, rel), 0o755)
		}
		if !d.Type().IsRegular() {
			return nil
		}
		b, rerr := os.ReadFile(path)
		if rerr != nil {
			return rerr
		}
		if err := os.MkdirAll(filepath.Dir(filepath.Join(dst, rel)), 0o755); err != nil {
			return err
		}
		return os.WriteFile(filepath.Join(dst, rel), b, 0o644)
	})
	if err != nil {
		t.Fatalf("copyTree: %v", err)
	}
}

func fixtureCopy(t *testing.T, name string) string {
	t.Helper()
	src, err := filepath.Abs(filepath.Join("..", "..", "fixtures", name))
	if err != nil {
		t.Fatal(err)
	}
	dst := t.TempDir()
	copyTree(t, src, dst)
	return dst
}

func newOps(t *testing.T, root string) *Ops {
	t.Helper()
	w, err := store.Open(root)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	return New(w)
}

func sp(s ...string) *[]string { return &s }
func strp(s string) *string    { return &s }

func createReq(id string) CheckpointRequest {
	return CheckpointRequest{
		V: 1, Op: "create", RequestID: id,
		Goal:        "Предпросмотр импорта CSV",
		Constraints: sp("До подтверждения не записывать товары в БД"),
		Acceptance: &[]model.Criterion{
			{ID: "C1", Text: "Ошибочные строки имеют номера"},
			{ID: "C2", Text: "Предпросмотр не создаёт записей"},
		},
		Scope: sp("src/import", "tests/import"),
		Refs:  sp("src/import/csv.mjs#validateRow", "tests/import/import.test.mjs"),
		Next:  strp("Сверить validateRow с тестами"),
	}
}

func verifyProfile(task, profile, requestID string) VerifyRequest {
	return VerifyRequest{V: 1, Task: task, Profile: profile, Criteria: []string{"C1", "C2"}, RequestID: requestID}
}

func TestMainRecoveryScenario(t *testing.T) {
	root := fixtureCopy(t, "shop")
	o := newOps(t, root)

	// 1. Resume without state returns new and creates no tracked files.
	before := snapshotFiles(t, root)
	r, err := o.Resume(ResumeRequest{Goal: "Продолжи импорт CSV"})
	if err != nil {
		t.Fatal(err)
	}
	if r.State != "new" || r.Task != "" {
		t.Fatalf("expected new, got %+v", r)
	}
	after := snapshotFiles(t, root)
	if len(before) != len(after) {
		t.Fatalf("resume created files: before=%v after=%v", before, after)
	}
	if _, err := os.Stat(filepath.Join(root, ".ai", "tasks")); !os.IsNotExist(err) {
		t.Fatal("resume created .ai/tasks")
	}

	// 2. First checkpoint creates a card.
	c1, err := o.Checkpoint(createReq("shop-create-001"))
	if err != nil {
		t.Fatal(err)
	}
	if c1.Rev != 1 || c1.Task == "" || !strings.HasPrefix(c1.Task, "T-") || c1.Card == "" {
		t.Fatalf("bad create response: %+v", c1)
	}
	if _, err := os.Stat(filepath.Join(root, c1.Card)); err != nil {
		t.Fatalf("card not on disk: %v", err)
	}

	// 3. New process resumes from disk with goal; constraints preserved.
	o2 := newOps(t, root)
	r, err = o2.Resume(ResumeRequest{Goal: "Продолжи импорт CSV"})
	if err != nil {
		t.Fatal(err)
	}
	if r.Task != c1.Task || r.Rev != 1 || r.Status != "active" || r.Goal != "Предпросмотр импорта CSV" {
		t.Fatalf("resume mismatch: %+v", r)
	}
	if len(r.Constraints) != 1 || r.Constraints[0] != "До подтверждения не записывать товары в БД" {
		t.Fatalf("constraint lost: %+v", r.Constraints)
	}
	if len(r.Unverified) != 2 || r.Next == "" || len(r.Refs) == 0 {
		t.Fatalf("resume incomplete: %+v", r)
	}

	// 4. Implement parsing + preview in a new uncommitted file, save progress.
	csvPath := filepath.Join(root, "src", "import", "csv.mjs")
	orig, _ := os.ReadFile(csvPath)
	os.WriteFile(csvPath, append(orig, []byte("\n// implementation step: row errors include line numbers\nexport function previewSummary(p) { return p.valid.length + ' valid, ' + p.errors.length + ' bad'; }\n")...), 0o644)
	newFile := filepath.Join(root, "src", "import", "preview.mjs")
	os.WriteFile(newFile, []byte("export function formatPreview(preview) {\n  return preview.errors.map((e) => `line ${e.line}: ${e.errors.join('; ')}`);\n}\n"), 0o644)
	c2, err := o2.Checkpoint(CheckpointRequest{V: 1, Op: "update", Task: c1.Task, RequestID: "shop-update-002", ExpectedRev: 1, IfMatch: c1.Hash,
		State: strp("Разбор CSV и предпросмотр реализованы; тесты ещё не запускались."),
		Next:  strp("Проверить validateRow, ошибочные строки и отсутствие записи"),
		Refs:  sp("src/import/csv.mjs#validateRow", "src/import/preview.mjs#formatPreview", "tests/import/import.test.mjs"),
	})
	if err != nil {
		t.Fatal(err)
	}
	if c2.Rev != 2 {
		t.Fatalf("expected rev 2, got %+v", c2)
	}

	// 5. Abrupt termination: no close. Between sessions a related rule changes
	// and a foreign user edit appears.
	csvText, _ := os.ReadFile(csvPath)
	csvText = []byte(strings.Replace(string(csvText), `if (!record.sku) errors.push("sku is required");`, `if (!record.sku) errors.push("sku is required");`+"\n  if (record.sku && !/^[A-Z]-\\d+$/.test(record.sku)) errors.push(\"sku must look like A-1\");", 1))
	os.WriteFile(csvPath, csvText, 0o644)
	foreignPath := filepath.Join(root, "USER_NOTES.md")
	foreign := []byte("# Моя заметка\nНе трогать этот файл.\n")
	os.WriteFile(foreignPath, foreign, 0o644)

	// 6. New process (Codex-like) resumes with one call.
	o3 := newOps(t, root)
	r, err = o3.Resume(ResumeRequest{Goal: "Продолжи импорт CSV"})
	if err != nil {
		t.Fatal(err)
	}
	if r.Task != c1.Task || r.Rev != 2 || r.Status != "active" {
		t.Fatalf("unexpected resume: %+v", r)
	}
	if !contains(r.ChangedSinceCheckpoint, "src/import/csv.mjs") {
		t.Fatalf("drift not detected: %+v", r.ChangedSinceCheckpoint)
	}
	if !strings.Contains(r.Next, "Проверить validateRow") {
		t.Fatalf("next step lost: %q", r.Next)
	}
	if len(r.Unverified) != 2 {
		t.Fatalf("criteria should be unverified: %+v", r.Unverified)
	}
	if len(r.Refs) < 3 {
		t.Fatalf("refs missing: %+v", r.Refs)
	}

	// 7. Inspect only the needed symbol.
	ins, err := o3.Inspect(InspectRequest{Symbol: "validateRow", Limit: 2})
	if err != nil {
		t.Fatal(err)
	}
	if len(ins.Items) == 0 || ins.Items[0].Ref != "src/import/csv.mjs#validateRow" || !strings.Contains(ins.Items[0].Snippet, "sku must look like") {
		t.Fatalf("inspect did not return current symbol: %+v", ins.Items)
	}
	if !strings.Contains(ins.Items[0].Snippet, "errors.push") {
		t.Fatalf("snippet incomplete: %s", ins.Items[0].Snippet)
	}

	// 8. Verify tests profile; close succeeds.
	v1, err := o3.Verify(verifyProfile(c1.Task, "tests", "verify-001"))
	if err != nil {
		t.Fatal(err)
	}
	if !v1.ReadyToClose || len(v1.Failed) != 0 || len(v1.Passed) != 2 {
		t.Fatalf("verify failed: %+v", v1)
	}
	for _, res := range v1.Results {
		if !res.CoreVerified {
			t.Fatalf("profile result should be core verified: %+v", res)
		}
	}
	closed, err := o3.Checkpoint(CheckpointRequest{V: 1, Op: "close", Task: c1.Task, RequestID: "close-001", ExpectedRev: v1.Rev, IfMatch: v1.Hash, State: strp("Проверено тестами, задача завершена.")})
	if err != nil {
		t.Fatalf("close failed: %v", err)
	}
	if closed.Status != "done" {
		t.Fatalf("status=%s", closed.Status)
	}
	// Foreign edit preserved.
	if b, err := os.ReadFile(foreignPath); err != nil || string(b) != string(foreign) {
		t.Fatalf("foreign edit was modified: %v %q", err, string(b))
	}
	// Done task is excluded from normal startup context.
	r, err = o3.Resume(ResumeRequest{Goal: "Продолжи импорт CSV"})
	if err != nil {
		t.Fatal(err)
	}
	if r.State != "new" {
		t.Fatalf("done task should not be resumed by goal: %+v", r)
	}
	// Explicit ID still works.
	r, err = o3.Resume(ResumeRequest{Task: c1.Task})
	if err != nil || r.Status != "done" {
		t.Fatalf("explicit done resume: %+v err=%v", r, err)
	}
}

func snapshotFiles(t *testing.T, root string) []string {
	t.Helper()
	var out []string
	_ = filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			if d.Name() == ".git" {
				return filepath.SkipDir
			}
			return nil
		}
		rel, _ := filepath.Rel(root, path)
		out = append(out, filepath.ToSlash(rel))
		return nil
	})
	return out
}

func contains(list []string, want string) bool {
	for _, x := range list {
		if x == want || strings.Contains(x, want) {
			return true
		}
	}
	return false
}

func TestIdempotencyReplayAndConflict(t *testing.T) {
	root := fixtureCopy(t, "shop")
	o := newOps(t, root)
	req := createReq("idem-create")
	c1, err := o.Checkpoint(req)
	if err != nil {
		t.Fatal(err)
	}
	c2, err := o.Checkpoint(req)
	if err != nil {
		t.Fatal(err)
	}
	if !c2.IdempotentReplay || c2.Task != c1.Task || c2.Rev != 1 {
		t.Fatalf("replay mismatch: %+v", c2)
	}
	bad := req
	bad.Goal = "Другая цель"
	_, err = o.Checkpoint(bad)
	me, ok := err.(*model.Error)
	if !ok || me.Code != model.ErrIdempotency {
		t.Fatalf("expected IDEMPOTENCY_CONFLICT, got %#v", err)
	}
	// Files must not duplicate.
	entries, _ := os.ReadDir(filepath.Join(root, ".ai", "tasks"))
	if len(entries) != 1 {
		t.Fatalf("duplicate cards: %d", len(entries))
	}
	// Simulate crash between card replace and journal save for update.
	upd := CheckpointRequest{V: 1, Op: "update", Task: c1.Task, RequestID: "idem-update", ExpectedRev: 1, IfMatch: c1.Hash, Next: strp("Шаг 2")}
	u1, err := o.Checkpoint(upd)
	if err != nil {
		t.Fatal(err)
	}
	if u1.Rev != 2 {
		t.Fatalf("rev=%d", u1.Rev)
	}
	os.Remove(filepath.Join(root, ".ai", "local", "requests.json"))
	u2, err := o.Checkpoint(upd)
	if err != nil {
		t.Fatalf("retry after crash should recover: %v", err)
	}
	if !u2.IdempotentReplay || u2.Rev != 2 {
		t.Fatalf("crash replay mismatch: %+v", u2)
	}
}

func TestRevisionConflictManualEditAndParallelWriters(t *testing.T) {
	root := fixtureCopy(t, "shop")
	o := newOps(t, root)
	c, _ := o.Checkpoint(createReq("rev-create"))
	upd := CheckpointRequest{V: 1, Op: "update", Task: c.Task, RequestID: "rev-u1", ExpectedRev: 1, IfMatch: c.Hash, Next: strp("Первый")}
	u1, err := o.Checkpoint(upd)
	if err != nil {
		t.Fatal(err)
	}
	stale := CheckpointRequest{V: 1, Op: "update", Task: c.Task, RequestID: "rev-u2", ExpectedRev: 1, IfMatch: c.Hash, Next: strp("Второй")}
	_, err = o.Checkpoint(stale)
	me, ok := err.(*model.Error)
	if !ok || me.Code != model.ErrRevision {
		t.Fatalf("expected REVISION_CONFLICT, got %#v", err)
	}
	// Card still has the first writer's value.
	cur, _ := o.W.FindTask(c.Task)
	if cur.Next != "Первый" || cur.Rev != 2 {
		t.Fatalf("card overwritten: %+v", cur)
	}
	// Manual edit without rev bump must be detected and left untouched.
	cardPath := filepath.Join(root, c.Card)
	raw, _ := os.ReadFile(cardPath)
	manual := strings.Replace(string(raw), "Первый", "Ручная правка", 1)
	os.WriteFile(cardPath, []byte(manual), 0o644)
	_, err = o.Checkpoint(CheckpointRequest{V: 1, Op: "update", Task: c.Task, RequestID: "rev-u3", ExpectedRev: 2, IfMatch: u1.Hash, Next: strp("Третий")})
	me, ok = err.(*model.Error)
	if !ok || me.Code != model.ErrRevision {
		t.Fatalf("manual edit not detected with if_match: %#v", err)
	}
	_, err = o.Checkpoint(CheckpointRequest{V: 1, Op: "update", Task: c.Task, RequestID: "rev-u4", ExpectedRev: 2, Next: strp("Четвертый")})
	me, ok = err.(*model.Error)
	if !ok || me.Code != model.ErrRevision {
		t.Fatalf("manual edit not detected with snapshot: %#v", err)
	}
	after, _ := os.ReadFile(cardPath)
	if string(after) != manual {
		t.Fatal("manual edit was overwritten")
	}
	// Parallel writers with the same base revision: exactly one wins.
	r2 := newOps(t, root)
	var wg sync.WaitGroup
	var mu sync.Mutex
	results := []error{}
	base, _ := r2.W.FindTask(c.Task)
	for i, next := range []string{"A", "B"} {
		wg.Add(1)
		go func(i int, next string) {
			defer wg.Done()
			_, e := r2.Checkpoint(CheckpointRequest{V: 1, Op: "update", Task: base.ID, RequestID: "parallel-" + next, ExpectedRev: base.Rev, IfMatch: base.Hash, Next: strp(next)})
			mu.Lock()
			results = append(results, e)
			mu.Unlock()
		}(i, next)
	}
	wg.Wait()
	success, conflicts := 0, 0
	for _, e := range results {
		if e == nil {
			success++
		} else if me, ok := e.(*model.Error); ok && me.Code == model.ErrRevision {
			conflicts++
		} else {
			t.Fatalf("unexpected error: %#v", e)
		}
	}
	if success != 1 || conflicts != 1 {
		t.Fatalf("parallel results success=%d conflicts=%d errors=%v", success, conflicts, results)
	}
}

func TestAmbiguityDependenciesAndTransitions(t *testing.T) {
	root := fixtureCopy(t, "shop")
	o := newOps(t, root)
	a, err := o.Checkpoint(CheckpointRequest{V: 1, Op: "create", RequestID: "amb-a", Goal: "Импорт CSV", Acceptance: &[]model.Criterion{{ID: "C1", Text: "ok"}}})
	if err != nil {
		t.Fatal(err)
	}
	_, err = o.Checkpoint(CheckpointRequest{V: 1, Op: "create", RequestID: "amb-b", Goal: "Импорт CSV товаров", Acceptance: &[]model.Criterion{{ID: "C1", Text: "ok"}}})
	if err != nil {
		t.Fatal(err)
	}
	_, err = o.Resume(ResumeRequest{Goal: "Импорт CSV"})
	me, ok := err.(*model.Error)
	if !ok || me.Code != model.ErrAmbiguous {
		t.Fatalf("expected AMBIGUOUS_TASK, got %#v", err)
	}
	choices, _ := me.Details.(map[string]any)["choices"].([]ResumeChoice)
	if len(choices) != 2 {
		t.Fatalf("choices=%+v", me.Details)
	}
	r, err := o.Resume(ResumeRequest{Goal: "Настроить Docker"})
	if err != nil || r.State != "new" {
		t.Fatalf("unrelated goal should be new: %+v %v", r, err)
	}
	r, err = o.Resume(ResumeRequest{Task: a.Task})
	if err != nil || r.Task != a.Task {
		t.Fatalf("explicit resume failed: %+v %v", r, err)
	}

	// Dependencies: missing, cycle, cancelled not done.
	_, err = o.Checkpoint(CheckpointRequest{V: 1, Op: "create", RequestID: "dep-missing", Goal: "Задача с отсутствующей зависимостью", DependsOn: sp("T-NOPE")})
	me, ok = err.(*model.Error)
	if !ok || me.Code != model.ErrMissingDep {
		t.Fatalf("expected DEPENDENCY_MISSING, got %#v", err)
	}
	c, err := o.Checkpoint(CheckpointRequest{V: 1, Op: "create", RequestID: "dep-c", Goal: "Зависимая задача", DependsOn: sp(a.Task), Acceptance: &[]model.Criterion{{ID: "C1", Text: "ok"}}})
	if err != nil {
		t.Fatal(err)
	}
	_, err = o.Checkpoint(CheckpointRequest{V: 1, Op: "update", Task: a.Task, RequestID: "dep-cycle", ExpectedRev: a.Rev, IfMatch: a.Hash, DependsOn: sp(c.Task)})
	me, ok = err.(*model.Error)
	if !ok || me.Code != model.ErrCycle {
		t.Fatalf("expected DEPENDENCY_CYCLE, got %#v", err)
	}
	// Manual verification of B's single criterion.
	vb, err := o.Verify(VerifyRequest{V: 1, Task: c.Task, RequestID: "dep-vb", Checks: []VerifyCheck{{ID: "manual", Kind: "manual", Criteria: []string{"C1"}, Status: "passed", Method: "manual inspection", Source: "reviewer", Limitations: "one fixture"}}})
	if err != nil || !vb.ReadyToClose {
		t.Fatalf("manual verify failed: %+v %v", vb, err)
	}
	_, err = o.Checkpoint(CheckpointRequest{V: 1, Op: "close", Task: c.Task, RequestID: "dep-close1", ExpectedRev: vb.Rev, IfMatch: vb.Hash})
	me, ok = err.(*model.Error)
	if !ok || me.Code != model.ErrDependency {
		t.Fatalf("expected dependency error, got %#v", err)
	}
	// Cancel dependency: still not done.
	_, err = o.Checkpoint(CheckpointRequest{V: 1, Op: "cancel", Task: a.Task, RequestID: "dep-cancel", ExpectedRev: a.Rev, IfMatch: a.Hash})
	if err != nil {
		t.Fatal(err)
	}
	_, err = o.Checkpoint(CheckpointRequest{V: 1, Op: "close", Task: c.Task, RequestID: "dep-close2", ExpectedRev: vb.Rev, IfMatch: vb.Hash})
	me, ok = err.(*model.Error)
	if !ok || me.Code != model.ErrDependency || !strings.Contains(me.Reason, "cancelled") {
		t.Fatalf("cancelled dependency must not count as done: %#v", err)
	}
	// Reopen dependency, verify and close it, then close dependent.
	ar, err := o.Checkpoint(CheckpointRequest{V: 1, Op: "reopen", Task: a.Task, RequestID: "dep-reopen", ExpectedRev: 2, IfMatch: "wrong-but-lenient"})
	_ = ar
	_ = err
	curA, _ := o.W.FindTask(a.Task)
	_, err = o.Checkpoint(CheckpointRequest{V: 1, Op: "reopen", Task: a.Task, RequestID: "dep-reopen2", ExpectedRev: curA.Rev, IfMatch: curA.Hash})
	if err != nil {
		t.Fatalf("reopen failed: %v", err)
	}
	va, err := o.Verify(VerifyRequest{V: 1, Task: a.Task, RequestID: "dep-va", Checks: []VerifyCheck{{ID: "manual", Kind: "manual", Criteria: []string{"C1"}, Status: "passed", Method: "inspection", Source: "reviewer", Limitations: "none"}}})
	if err != nil || !va.ReadyToClose {
		t.Fatalf("verify A: %+v %v", va, err)
	}
	_, err = o.Checkpoint(CheckpointRequest{V: 1, Op: "close", Task: a.Task, RequestID: "dep-closeA", ExpectedRev: va.Rev, IfMatch: va.Hash})
	if err != nil {
		t.Fatal(err)
	}
	curC, _ := o.W.FindTask(c.Task)
	_, err = o.Checkpoint(CheckpointRequest{V: 1, Op: "close", Task: c.Task, RequestID: "dep-closeC", ExpectedRev: curC.Rev, IfMatch: curC.Hash})
	if err != nil {
		t.Fatalf("close C after dependency done: %v", err)
	}

	// Invalid transition: backlog -> done, reopen active, cancel done.
	d, err := o.Checkpoint(CheckpointRequest{V: 1, Op: "create", RequestID: "trans-d", Goal: "Backlog задача", Status: "backlog"})
	if err != nil {
		t.Fatal(err)
	}
	_, err = o.Checkpoint(CheckpointRequest{V: 1, Op: "close", Task: d.Task, RequestID: "trans-close", ExpectedRev: d.Rev, IfMatch: d.Hash})
	me, ok = err.(*model.Error)
	if !ok || me.Code != model.ErrTransition {
		t.Fatalf("expected INVALID_TRANSITION, got %#v", err)
	}
	_, err = o.Checkpoint(CheckpointRequest{V: 1, Op: "reopen", Task: a.Task, RequestID: "trans-reopen", ExpectedRev: va.Rev + 1, IfMatch: ""})
	_ = err
	curD, _ := o.W.FindTask(d.Task)
	_, err = o.Checkpoint(CheckpointRequest{V: 1, Op: "reopen", Task: d.Task, RequestID: "trans-reopen-d", ExpectedRev: curD.Rev, IfMatch: curD.Hash})
	me, ok = err.(*model.Error)
	if !ok || me.Code != model.ErrTransition {
		t.Fatalf("reopen active should fail: %#v", err)
	}
}

func TestVerifyFreshnessCloseGateAndNegatives(t *testing.T) {
	root := fixtureCopy(t, "shop")
	o := newOps(t, root)
	c, _ := o.Checkpoint(createReq("ver-create"))
	// Close before verification names the criteria and leaves the task open.
	_, err := o.Checkpoint(CheckpointRequest{V: 1, Op: "close", Task: c.Task, RequestID: "ver-close-early", ExpectedRev: c.Rev, IfMatch: c.Hash})
	me, ok := err.(*model.Error)
	if !ok || me.Code != model.ErrCriteria || !strings.Contains(me.Reason, "C1") || !strings.Contains(me.Reason, "C2") {
		t.Fatalf("expected CRITERIA_UNVERIFIED naming C1/C2, got %#v", err)
	}
	cur, _ := o.W.FindTask(c.Task)
	if cur.Status != "active" || cur.Rev != 1 {
		t.Fatalf("rejected close modified card: %+v", cur)
	}
	// Unknown profile is unsupported; no arbitrary commands.
	_, err = o.Verify(VerifyRequest{V: 1, Task: c.Task, Profile: "shell", Criteria: []string{"C1"}})
	me, ok = err.(*model.Error)
	if !ok || me.Code != model.ErrUnsupported {
		t.Fatalf("expected UNSUPPORTED, got %#v", err)
	}
	// Manual passed without method/source rejected.
	_, err = o.Verify(VerifyRequest{V: 1, Task: c.Task, Checks: []VerifyCheck{{Kind: "manual", Status: "passed", Criteria: []string{"C1"}}}})
	me, ok = err.(*model.Error)
	if !ok || me.Code != model.ErrInvalid {
		t.Fatalf("expected INVALID_REQUEST, got %#v", err)
	}
	// Passing profile.
	v, err := o.Verify(verifyProfile(c.Task, "tests", "ver-1"))
	if err != nil || !v.ReadyToClose {
		t.Fatalf("verify: %+v %v", v, err)
	}
	// Change code after passing test: evidence becomes stale.
	csvPath := filepath.Join(root, "src", "import", "csv.mjs")
	b, _ := os.ReadFile(csvPath)
	os.WriteFile(csvPath, append(b, []byte("\n// rule change after passing test\n")...), 0o644)
	r, _ := o.Resume(ResumeRequest{Task: c.Task})
	if len(r.Unverified) != 2 || !strings.Contains(strings.Join(r.Unverified, " "), "stale") {
		t.Fatalf("stale evidence not reported: %+v", r.Unverified)
	}
	if !contains(r.ChangedSinceCheckpoint, "src/import/csv.mjs") {
		t.Fatalf("drift missing: %+v", r.ChangedSinceCheckpoint)
	}
	_, err = o.Checkpoint(CheckpointRequest{V: 1, Op: "close", Task: c.Task, RequestID: "ver-close-stale", ExpectedRev: v.Rev, IfMatch: v.Hash})
	me, ok = err.(*model.Error)
	if !ok || me.Code != model.ErrCriteria {
		t.Fatalf("stale evidence allowed close: %#v", err)
	}
	// Re-verify fresh, then close.
	v2, err := o.Verify(verifyProfile(c.Task, "tests", "ver-2"))
	if err != nil || !v2.ReadyToClose {
		t.Fatalf("reverify: %+v %v", v2, err)
	}
	cl, err := o.Checkpoint(CheckpointRequest{V: 1, Op: "close", Task: c.Task, RequestID: "ver-close-ok", ExpectedRev: v2.Rev, IfMatch: v2.Hash})
	if err != nil || cl.Status != "done" {
		t.Fatalf("close: %+v %v", cl, err)
	}
}

func TestMutatingPermissionAndLoopGuard(t *testing.T) {
	root := fixtureCopy(t, "shop")
	cfg := filepath.Join(root, ".ai", "config.toml")
	b, _ := os.ReadFile(cfg)
	extra := `
[checks.mut]
command = "node"
args = ["-e", "console.log('mutating ok')"]
mutating = true

[checks.failing]
command = "node"
args = ["-e", "process.exit(3)"]
`
	os.WriteFile(cfg, append(b, []byte(extra)...), 0o644)
	o := newOps(t, root)
	c, err := o.Checkpoint(createReq("mut-create"))
	if err != nil {
		t.Fatal(err)
	}
	_, err = o.Verify(VerifyRequest{V: 1, Task: c.Task, Profile: "mut", Criteria: []string{"C1"}, RequestID: "mut-1"})
	me, ok := err.(*model.Error)
	if !ok || me.Code != model.ErrPermission {
		t.Fatalf("mutating without confirmation should be denied: %#v", err)
	}
	if _, err = o.Verify(VerifyRequest{V: 1, Task: c.Task, Profile: "mut", Criteria: []string{"C1"}, RequestID: "mut-2", ConfirmMutating: true}); err != nil {
		t.Fatalf("confirmed mutating check failed: %v", err)
	}
	_, err = o.Verify(VerifyRequest{V: 1, Task: c.Task, Profile: "mut", Criteria: []string{"C1"}, RequestID: "mut-3", ConfirmMutating: true})
	me, ok = err.(*model.Error)
	if !ok || me.Code != model.ErrPermission {
		t.Fatalf("mutating rerun without force should be denied: %#v", err)
	}
	if _, err = o.Verify(VerifyRequest{V: 1, Task: c.Task, Profile: "mut", Criteria: []string{"C1"}, RequestID: "mut-4", ConfirmMutating: true, ForceRetry: true}); err != nil {
		t.Fatalf("forced rerun failed: %v", err)
	}
	// Loop guard.
	for i, id := range []string{"fail-1", "fail-2"} {
		resp, err := o.Verify(VerifyRequest{V: 1, Task: c.Task, Profile: "failing", Criteria: []string{"C2"}, RequestID: id})
		if err != nil {
			t.Fatalf("failing run %d should return a result, got %v", i, err)
		}
		if len(resp.Failed) == 0 {
			t.Fatalf("expected failed criterion: %+v", resp)
		}
	}
	_, err = o.Verify(VerifyRequest{V: 1, Task: c.Task, Profile: "failing", Criteria: []string{"C2"}, RequestID: "fail-3"})
	me, ok = err.(*model.Error)
	if !ok || me.Code != model.ErrLoop {
		t.Fatalf("expected REPEATED_FAILURE, got %#v", err)
	}
	// Changing code allows another attempt.
	f, _ := os.ReadFile(filepath.Join(root, "src", "import", "csv.mjs"))
	os.WriteFile(filepath.Join(root, "src", "import", "csv.mjs"), append(f, []byte("\n// change\n")...), 0o644)
	if _, err = o.Verify(VerifyRequest{V: 1, Task: c.Task, Profile: "failing", Criteria: []string{"C2"}, RequestID: "fail-4"}); err != nil {
		t.Fatalf("retry after code change should be allowed: %v", err)
	}
}

func TestInspectCursorStaleBudgetKnowledgeAndCSharp(t *testing.T) {
	root := fixtureCopy(t, "shop")
	o := newOps(t, root)
	c, _ := o.Checkpoint(createReq("insp-create"))
	// Budget too small on resume and inspect.
	_, err := o.Resume(ResumeRequest{Task: c.Task, Budget: 20})
	me, ok := err.(*model.Error)
	if !ok || me.Code != model.ErrBudget {
		t.Fatalf("expected BUDGET_TOO_SMALL, got %#v", err)
	}
	rb, err := o.Resume(ResumeRequest{Task: c.Task, Budget: 400})
	if err != nil {
		t.Fatal(err)
	}
	if rb.Truncated && len(rb.Constraints) == 0 {
		t.Fatal("critical constraint hidden by budget")
	}
	if EstTokens(rb) > 400 {
		t.Fatalf("resume exceeded budget: %d > 400", EstTokens(rb))
	}
	_, err = o.Inspect(InspectRequest{Query: "validateRow", Budget: 5})
	me, ok = err.(*model.Error)
	if !ok || me.Code != model.ErrBudget {
		t.Fatalf("expected inspect BUDGET_TOO_SMALL, got %#v", err)
	}
	// Cursor stale after source change.
	chunk, err := o.Inspect(InspectRequest{Path: "src/import/csv.mjs", Full: true, MaxLines: 5})
	if err != nil || chunk.Cursor == "" || !chunk.Truncated {
		t.Fatalf("expected chunk cursor: %+v %v", chunk, err)
	}
	next, err := o.Inspect(InspectRequest{Cursor: chunk.Cursor})
	if err != nil || len(next.Items) != 1 || next.Items[0].StartLine != 6 {
		t.Fatalf("cursor continuation failed: %+v %v", next, err)
	}
	csvPath := filepath.Join(root, "src", "import", "csv.mjs")
	b, _ := os.ReadFile(csvPath)
	os.WriteFile(csvPath, append(b, []byte("\n// edited\n")...), 0o644)
	_, err = o.Inspect(InspectRequest{Cursor: chunk.Cursor})
	me, ok = err.(*model.Error)
	if !ok || me.Code != model.ErrStale {
		t.Fatalf("expected STALE_SOURCE, got %#v", err)
	}
	// Stale symbol ref.
	_, err = o.Inspect(InspectRequest{Ref: "src/import/csv.mjs#renamedSymbol"})
	me, ok = err.(*model.Error)
	if !ok || me.Code != model.ErrStale {
		t.Fatalf("expected STALE_SOURCE for renamed symbol, got %#v", err)
	}
	// Traversal and secrets denied.
	os.WriteFile(filepath.Join(root, ".env"), []byte("TOKEN=secret\n"), 0o644)
	_, err = o.Inspect(InspectRequest{Path: "../outside.txt"})
	me, ok = err.(*model.Error)
	if !ok || me.Code != model.ErrPermission {
		t.Fatalf("traversal not denied: %#v", err)
	}
	_, err = o.Inspect(InspectRequest{Path: ".env"})
	me, ok = err.(*model.Error)
	if !ok || me.Code != model.ErrPermission {
		t.Fatalf("secret file not denied: %#v", err)
	}
	// Knowledge + decision inspect with stale flag.
	h, _ := o.W.HashFile("src/import/csv.mjs")
	if added, err := o.W.AppendKnowledge(store.KnowledgeEntry{Statement: "Preview must not write to the database", Kind: "requirement", Status: "confirmed", Scope: "import", Origin: "user", Refs: []string{"src/import/csv.mjs#validateRow"}, SourceHash: h}); err != nil || !added {
		t.Fatalf("knowledge add: %v", err)
	}
	os.MkdirAll(filepath.Join(root, ".ai", "decisions"), 0o755)
	os.WriteFile(filepath.Join(root, ".ai", "decisions", "D-001.md"), []byte("# CSV preview separated from apply\n\nDecision: preview is pure.\n"), 0o644)
	ki, err := o.Inspect(InspectRequest{Query: "Preview database", Kind: "knowledge"})
	if err != nil || len(ki.Items) == 0 || ki.Items[0].Kind != "knowledge" {
		t.Fatalf("knowledge inspect failed: %+v %v", ki, err)
	}
	di, err := o.Inspect(InspectRequest{Query: "preview pure", Kind: "decision"})
	if err != nil || len(di.Items) == 0 || di.Items[0].Kind != "decision" {
		t.Fatalf("decision inspect failed: %+v %v", di, err)
	}
	os.WriteFile(csvPath, append(b, []byte("\n// stale knowledge\n")...), 0o644)
	ki, _ = o.Inspect(InspectRequest{Query: "Preview database", Kind: "knowledge"})
	if len(ki.Items) == 0 || !ki.Items[0].Stale {
		t.Fatalf("stale knowledge not flagged: %+v", ki)
	}
	// C# fixture: partial classes, overloads, same-name classes.
	uRoot := fixtureCopy(t, "unity")
	u := newOps(t, uRoot)
	items, err := u.Inspect(InspectRequest{Symbol: "Item", Limit: 10})
	if err != nil || len(items.Items) < 2 {
		t.Fatalf("same-name C# classes: %+v %v", items, err)
	}
	adds, err := u.Inspect(InspectRequest{Symbol: "AddItem", Limit: 10})
	if err != nil || len(adds.Items) != 2 {
		t.Fatalf("C# overloads: %+v %v", adds, err)
	}
	parts, err := u.Inspect(InspectRequest{Symbol: "InventoryService", Limit: 10})
	if err != nil || len(parts.Items) != 2 {
		t.Fatalf("C# partial classes: %+v %v", parts, err)
	}
	// Unknown language text mode.
	os.WriteFile(filepath.Join(uRoot, "notes.xyz"), []byte("custom language marker alpha-beta\n"), 0o644)
	txt, err := u.Inspect(InspectRequest{Query: "alpha-beta"})
	if err != nil || len(txt.Items) == 0 {
		t.Fatalf("text mode search failed: %+v %v", txt, err)
	}
}

func TestPortabilityCacheDeleteAndTrackedOnlyCopy(t *testing.T) {
	root := fixtureCopy(t, "shop")
	o := newOps(t, root)
	c, err := o.Checkpoint(createReq("port-create"))
	if err != nil {
		t.Fatal(err)
	}
	// Uncommitted implementation file referenced by the task.
	os.WriteFile(filepath.Join(root, "src", "import", "preview.mjs"), []byte("export function formatPreview(p) { return p.valid.length; }\n"), 0o644)
	c2, err := o.Checkpoint(CheckpointRequest{V: 1, Op: "update", Task: c.Task, RequestID: "port-u1", ExpectedRev: 1, IfMatch: c.Hash, Refs: sp("src/import/csv.mjs#validateRow", "src/import/preview.mjs", "tests/import/import.test.mjs"), State: strp("Готово к проверке")})
	if err != nil {
		t.Fatal(err)
	}
	v, err := o.Verify(verifyProfile(c.Task, "tests", "port-v1"))
	if err != nil || !v.ReadyToClose {
		t.Fatalf("verify: %+v %v", v, err)
	}
	// Delete the whole local cache: portable card and knowledge survive, evidence is gone.
	if err := os.RemoveAll(filepath.Join(root, ".ai", "local")); err != nil {
		t.Fatal(err)
	}
	o2 := newOps(t, root)
	r, err := o2.Resume(ResumeRequest{Goal: "Продолжи импорт CSV"})
	if err != nil {
		t.Fatal(err)
	}
	if r.Task != c.Task || r.Rev != v.Rev || len(r.Constraints) != 1 {
		t.Fatalf("portable state lost after cache delete: %+v", r)
	}
	if len(r.Unverified) != 2 {
		t.Fatalf("evidence should be absent after cache delete: %+v", r.Unverified)
	}
	// Rebuild index and verify again.
	if _, err := o2.Inspect(InspectRequest{Query: "validateRow"}); err != nil {
		t.Fatalf("inspect after cache delete: %v", err)
	}
	v2, err := o2.Verify(verifyProfile(c.Task, "tests", "port-v2"))
	if err != nil || !v2.ReadyToClose {
		t.Fatalf("verify after cache delete: %+v %v", v2, err)
	}
	// Copy only tracked/portable files (no local cache, no uncommitted preview.mjs).
	copyDir := t.TempDir()
	copyTree(t, root, copyDir) // copyTree skips .git and local
	os.Remove(filepath.Join(copyDir, "src", "import", "preview.mjs"))
	o3 := newOps(t, copyDir)
	r3, err := o3.Resume(ResumeRequest{Goal: "Продолжи импорт CSV"})
	if err != nil {
		t.Fatal(err)
	}
	if r3.Task != c.Task {
		t.Fatalf("portable task missing in copy: %+v", r3)
	}
	if !contains(r3.Missing, "src/import/preview.mjs") {
		t.Fatalf("missing uncommitted file not reported: missing=%+v changed=%+v", r3.Missing, r3.ChangedSinceCheckpoint)
	}
	if len(r3.Unverified) != 2 {
		t.Fatalf("criteria should not be fresh in copy: %+v", r3.Unverified)
	}
	cur, _ := o3.W.FindTask(c.Task)
	_, err = o3.Checkpoint(CheckpointRequest{V: 1, Op: "close", Task: c.Task, RequestID: "port-close", ExpectedRev: cur.Rev, IfMatch: cur.Hash})
	me, ok := err.(*model.Error)
	if !ok || me.Code != model.ErrCriteria {
		t.Fatalf("copy without implementation must not close: %#v", err)
	}
	_ = c2
}

func TestNoGitWorkspaceAndProjectConstraints(t *testing.T) {
	root := t.TempDir()
	os.WriteFile(filepath.Join(root, "main.go"), []byte("package main\nfunc main() {}\n"), 0o644)
	os.MkdirAll(filepath.Join(root, ".ai"), 0o755)
	os.WriteFile(filepath.Join(root, ".ai", "project.md"), []byte("# Project\n\n## Ограничения\n- Не менять публичный API\n"), 0o644)
	o := newOps(t, root)
	if g := o.W.GitFacts(); g.Available {
		t.Fatalf("expected no git: %+v", g)
	}
	c, err := o.Checkpoint(CheckpointRequest{V: 1, Op: "create", RequestID: "nogit", Goal: "Локальная задача", Acceptance: &[]model.Criterion{{ID: "C1", Text: "ok"}}})
	if err != nil {
		t.Fatal(err)
	}
	r, err := o.Resume(ResumeRequest{Task: c.Task})
	if err != nil {
		t.Fatal(err)
	}
	if !contains(r.Constraints, "Не менять публичный API") {
		t.Fatalf("project constraint not included: %+v", r.Constraints)
	}
}
