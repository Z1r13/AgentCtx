package store

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Z1r13/AgentCtx/internal/model"
)

func TestTaskCardRoundTripPreservesUnknownSectionsAndFrontMatter(t *testing.T) {
	raw := "---\nschema: 1\nid: T-8F2C\nrev: 7\nstatus: active\nscope: [catalog, import]\ndepends_on: []\ncustom_field: keep-me\n---\n\n# Предпросмотр импорта CSV\n\n## Ограничение\n- До подтверждения не записывать товары в БД\n\n## Приёмка\n- [x] C1: Заголовки разобраны\n- [ ] C2: Ошибочные строки показаны\n\n## Состояние\nРазбор готов.\n\n## Дальше\nСверить validateRow.\n\n## Мои заметки\nСвободный текст, который нельзя терять.\n\n## Проверки\n- C1: passed\n"
	task, err := ParseTaskCard([]byte(raw), ".ai/tasks/T-8F2C.md")
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if task.ID != "T-8F2C" || task.Rev != 7 || task.Status != "active" {
		t.Fatalf("unexpected header: %+v", task)
	}
	if task.Goal != "Предпросмотр импорта CSV" {
		t.Fatalf("goal=%q", task.Goal)
	}
	if len(task.Constraints) != 1 || len(task.Acceptance) != 2 || !task.Acceptance[0].Done || task.Acceptance[1].Done {
		t.Fatalf("parsed fields wrong: %+v %+v", task.Constraints, task.Acceptance)
	}
	if task.ExtraFM["custom_field"] != "keep-me" {
		t.Fatalf("extra front matter lost: %+v", task.ExtraFM)
	}
	task.Next = "Новый шаг"
	out := string(RenderTaskCard(task))
	if !strings.Contains(out, "custom_field: keep-me") {
		t.Fatalf("unknown front matter not rendered:\n%s", out)
	}
	if !strings.Contains(out, "## Мои заметки\nСвободный текст, который нельзя терять.") {
		t.Fatalf("unknown section not preserved:\n%s", out)
	}
	if !strings.Contains(out, "- [x] C1: Заголовки разобраны") || !strings.Contains(out, "- [ ] C2: Ошибочные строки показаны") {
		t.Fatalf("acceptance not rendered:\n%s", out)
	}
	again, err := ParseTaskCard([]byte(out), "x")
	if err != nil {
		t.Fatalf("reparse: %v", err)
	}
	if again.Next != "Новый шаг" || len(again.Acceptance) != 2 || again.Goal != task.Goal {
		t.Fatalf("roundtrip mismatch: %+v", again)
	}
}

func TestTaskCardCRLFAndUnicode(t *testing.T) {
	raw := "---\r\nschema: 1\r\nid: T-Тест\r\nrev: 1\r\nstatus: ready\r\n---\r\n\r\n# Задача с юникодом 🚀\r\n\r\n## Дальше\r\nШаг\r\n"
	task, err := ParseTaskCard([]byte(raw), "x.md")
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if task.Goal != "Задача с юникодом 🚀" || task.ID != "T-Тест" {
		t.Fatalf("unicode/CRLF parse failed: %+v", task)
	}
}

func TestCorruptCardReturnsDiagnosticAndLeavesFileUntouched(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, ".ai", "tasks"), 0o755); err != nil {
		t.Fatal(err)
	}
	bad := []byte("not a card at all\n")
	path := filepath.Join(dir, ".ai", "tasks", "T-BAD.md")
	if err := os.WriteFile(path, bad, 0o644); err != nil {
		t.Fatal(err)
	}
	w, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	_, lerr := w.LoadTasks()
	if lerr == nil {
		t.Fatal("expected corrupt diagnostic")
	}
	me, ok := lerr.(*model.Error)
	if !ok || me.Code != model.ErrCorrupt || !strings.Contains(me.Reason, "could not be parsed") {
		t.Fatalf("unexpected error: %#v", lerr)
	}
	details, _ := me.Details.(map[string]any)
	problems, _ := details["problems"].([]map[string]any)
	if len(problems) != 1 || problems[0]["code"] != model.ErrCorrupt {
		t.Fatalf("missing precise diagnostic: %#v", me.Details)
	}
	after, _ := os.ReadFile(path)
	if string(after) != string(bad) {
		t.Fatal("corrupt card was modified")
	}
}

func TestUnknownSchemaRejectedWithoutWrite(t *testing.T) {
	raw := []byte("---\nschema: 99\nid: T-1\nrev: 1\nstatus: active\n---\n\n# x\n")
	_, err := ParseTaskCard(raw, "x.md")
	me, ok := err.(*model.Error)
	if !ok || me.Code != model.ErrFormat {
		t.Fatalf("expected FORMAT_UNSUPPORTED, got %#v", err)
	}
}

func TestForeignAIDirUsesAlternative(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, ".ai"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".ai", "something.txt"), []byte("foreign"), 0o644); err != nil {
		t.Fatal(err)
	}
	w, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if w.AIDirRel != model.AltAIDir {
		t.Fatalf("expected alternate dir, got %s", w.AIDirRel)
	}
	if err := w.EnsureConfig(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, ".agentctx", "config.toml")); err != nil {
		t.Fatalf("config not created in alternate dir: %v", err)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, ".ai", "something.txt")); string(b) != "foreign" {
		t.Fatal("foreign .ai modified")
	}
}

func TestSafeJoinRejectsTraversalAndAbsolute(t *testing.T) {
	dir := t.TempDir()
	w, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"../outside", "a/../../outside", filepath.Join(dir, "..", "x"), "/etc/passwd", "C:\\Windows\\win.ini"} {
		if _, err := w.SafeJoin(p); err == nil {
			t.Fatalf("path %q should be rejected", p)
		}
	}
	if _, err := w.SafeJoin("src/a.ts"); err != nil {
		t.Fatalf("valid path rejected: %v", err)
	}
}

func TestSecretFileExcludedFromList(t *testing.T) {
	dir := t.TempDir()
	os.MkdirAll(filepath.Join(dir, "src"), 0o755)
	os.WriteFile(filepath.Join(dir, "src", "a.ts"), []byte("export const a = 1"), 0o644)
	os.WriteFile(filepath.Join(dir, ".env"), []byte("SECRET=1"), 0o644)
	os.WriteFile(filepath.Join(dir, "src", "key.pem"), []byte("key"), 0o644)
	w, _ := Open(dir)
	files, err := w.ListFiles()
	if err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(files, ",")
	if strings.Contains(joined, ".env") || strings.Contains(joined, "key.pem") {
		t.Fatalf("secret included: %v", files)
	}
	if !strings.Contains(joined, "src/a.ts") {
		t.Fatalf("normal file missing: %v", files)
	}
}

func TestRedactSecrets(t *testing.T) {
	in := "password=hunter2 token: abcdef ghp_123456789012345678901234567890 Bearer abcdefghijklmnopqrstuvwxyz"
	out := Redact(in)
	if strings.Contains(out, "hunter2") || strings.Contains(out, "ghp_123") || strings.Contains(out, "abcdefghijklmnopqrstuvwxyz") {
		t.Fatalf("secret leaked: %s", out)
	}
}

func TestKnowledgeDedupeAndStaleDetection(t *testing.T) {
	dir := t.TempDir()
	os.MkdirAll(filepath.Join(dir, "src"), 0o755)
	os.WriteFile(filepath.Join(dir, "src", "a.ts"), []byte("export function a() {}\n"), 0o644)
	w, _ := Open(dir)
	h, _ := w.HashFile("src/a.ts")
	added, err := w.AppendKnowledge(KnowledgeEntry{Statement: "a is validated", Kind: "requirement", Status: "confirmed", Scope: "import", Origin: "user", Refs: []string{"src/a.ts#a"}, SourceHash: h})
	if err != nil || !added {
		t.Fatalf("append: %v added=%v", err, added)
	}
	added2, err := w.AppendKnowledge(KnowledgeEntry{Statement: "A is validated", Kind: "requirement", Status: "confirmed", Scope: "import", Origin: "user"})
	if err != nil || added2 {
		t.Fatalf("expected dedupe, added=%v err=%v", added2, err)
	}
	entries, err := w.LoadKnowledge()
	if err != nil || len(entries) != 1 {
		t.Fatalf("entries=%v err=%v", entries, err)
	}
	if entries[0].Stale {
		t.Fatal("entry should be fresh")
	}
	os.WriteFile(filepath.Join(dir, "src", "a.ts"), []byte("export function a() { return 1 }\n"), 0o644)
	entries, _ = w.LoadKnowledge()
	if len(entries) != 1 || !entries[0].Stale || entries[0].Freshness != "stale" {
		t.Fatalf("expected stale after source change: %+v", entries)
	}
}
