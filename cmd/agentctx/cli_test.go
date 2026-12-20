package main

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func copyShop(t *testing.T) string {
	t.Helper()
	src, _ := filepath.Abs(filepath.Join("..", "..", "fixtures", "shop"))
	dst := t.TempDir()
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
		t.Fatal(err)
	}
	return dst
}

func runCLI(t *testing.T, stdin string, args ...string) (int, string, string) {
	t.Helper()
	var out, errb bytes.Buffer
	code := run(args, strings.NewReader(stdin), &out, &errb)
	return code, out.String(), errb.String()
}

func TestCLIJSONExitCodesAndStdoutClean(t *testing.T) {
	root := copyShop(t)
	code, out, errOut := runCLI(t, "", "--root", root, "resume", "--goal", "Продолжи импорт CSV", "--json")
	if code != 0 || errOut != "" {
		t.Fatalf("resume code=%d stderr=%q", code, errOut)
	}
	var r map[string]any
	if err := json.Unmarshal([]byte(out), &r); err != nil {
		t.Fatalf("stdout not clean JSON: %v\n%s", err, out)
	}
	if r["state"] != "new" {
		t.Fatalf("expected new: %v", r)
	}
	create := `{"v":1,"op":"create","request_id":"cli-create-1","goal":"Предпросмотр импорта CSV","constraints":["До подтверждения не записывать товары в БД"],"acceptance":[{"id":"C1","text":"Ошибочные строки имеют номера"}],"scope":["src/import","tests/import"],"refs":["src/import/csv.mjs#validateRow"],"next":"Проверить тесты"}`
	code, out, _ = runCLI(t, create, "--root", root, "checkpoint", "--stdin", "--json")
	if code != 0 {
		t.Fatalf("checkpoint code=%d out=%s", code, out)
	}
	var cp map[string]any
	if err := json.Unmarshal([]byte(out), &cp); err != nil {
		t.Fatalf("checkpoint stdout: %v %s", err, out)
	}
	task := cp["task"].(string)
	// Invalid request -> exit 2.
	code, out, _ = runCLI(t, `{"v":1,"op":"bogus"}`, "--root", root, "checkpoint", "--stdin", "--json")
	if code != ExitInvalid || !strings.Contains(out, "INVALID_REQUEST") {
		t.Fatalf("expected invalid exit 2: code=%d out=%s", code, out)
	}
	// Conflict -> exit 3.
	code, out, _ = runCLI(t, `{"v":1,"op":"update","task":"`+task+`","request_id":"cli-stale","expected_rev":99,"if_match":"x","next":"y"}`, "--root", root, "checkpoint", "--stdin", "--json")
	if code != ExitConflict || !strings.Contains(out, "REVISION_CONFLICT") {
		t.Fatalf("expected conflict exit 3: code=%d out=%s", code, out)
	}
	// Permission -> exit 4 (secret file).
	os.WriteFile(filepath.Join(root, ".env"), []byte("SECRET=1\n"), 0o644)
	code, out, _ = runCLI(t, "", "--root", root, "inspect", "--path", ".env", "--json")
	if code != ExitPermission || !strings.Contains(out, "PERMISSION_DENIED") {
		t.Fatalf("expected permission exit 4: code=%d out=%s", code, out)
	}
	// Failed check -> exit 5 but full JSON result still printed.
	code, out, _ = runCLI(t, "", "--root", root, "verify", "--task", task, "--profile", "tests", "--criteria", "C1", "--json")
	if code != 0 {
		t.Fatalf("verify should pass: code=%d out=%s", code, out)
	}
	// Unknown profile -> exit 2.
	code, out, _ = runCLI(t, "", "--root", root, "verify", "--task", task, "--profile", "nope", "--json")
	if code != ExitInvalid || !strings.Contains(out, "UNSUPPORTED") {
		t.Fatalf("expected unsupported exit 2: code=%d out=%s", code, out)
	}
	// Manual failed check -> exit 5.
	failBody := `{"v":1,"task":"` + task + `","request_id":"cli-manual-fail","checks":[{"id":"manual","kind":"manual","criteria":["C1"],"status":"failed","method":"review","source":"tester","limitations":"fixture"}]}`
	code, out, _ = runCLI(t, failBody, "--root", root, "verify", "--stdin", "--json")
	if code != ExitChecks || !strings.Contains(out, `"failed":["C1"]`) {
		t.Fatalf("expected checks exit 5: code=%d out=%s", code, out)
	}
}

func TestCLIAdminCommands(t *testing.T) {
	root := copyShop(t)
	// init dry-run writes nothing, then init is idempotent.
	os.RemoveAll(filepath.Join(root, ".ai"))
	code, out, _ := runCLI(t, "", "--root", root, "init", "--dry-run", "--json")
	if code != 0 || !strings.Contains(out, `"dry_run":true`) {
		t.Fatalf("init dry-run: code=%d out=%s", code, out)
	}
	if _, err := os.Stat(filepath.Join(root, ".ai", "config.toml")); !os.IsNotExist(err) {
		t.Fatal("init --dry-run wrote config")
	}
	code, out, _ = runCLI(t, "", "--root", root, "init", "--json")
	if code != 0 || !strings.Contains(out, `"project_id":"P-`) {
		t.Fatalf("init: code=%d out=%s", code, out)
	}
	code, out, _ = runCLI(t, "", "--root", root, "init", "--json")
	if code != 0 || !strings.Contains(out, `"actions":[]`) {
		t.Fatalf("second init should be no-op: %s", out)
	}
	// doctor.
	code, out, _ = runCLI(t, "", "--root", root, "doctor", "--json")
	if code != 0 || !strings.Contains(out, `"ok":true`) {
		t.Fatalf("doctor: code=%d out=%s", code, out)
	}
	// checkpoint + inspect + knowledge + export/restore + cache + hooks snapshot.
	create := `{"v":1,"op":"create","request_id":"admin-create","goal":"Задача администрирования","acceptance":[{"id":"C1","text":"ok"}],"scope":["src/import"]}`
	code, out, _ = runCLI(t, create, "--root", root, "checkpoint", "--stdin", "--json")
	if code != 0 {
		t.Fatalf("checkpoint: %d %s", code, out)
	}
	code, out, _ = runCLI(t, "", "--root", root, "knowledge", "add", "--scope", "import", "--statement", "Preview is pure", "--kind", "requirement", "--status", "confirmed", "--json")
	if code != 0 || !strings.Contains(out, `"added":true`) {
		t.Fatalf("knowledge add: %d %s", code, out)
	}
	code, out, _ = runCLI(t, "", "--root", root, "knowledge", "add", "--scope", "import", "--statement", "Preview is pure", "--json")
	if code != 0 || !strings.Contains(out, `"deduplicated":true`) {
		t.Fatalf("knowledge dedupe: %d %s", code, out)
	}
	code, out, _ = runCLI(t, "", "--root", root, "knowledge", "list", "--json")
	if code != 0 || !strings.Contains(out, "Preview is pure") {
		t.Fatalf("knowledge list: %s", out)
	}
	// export + restore.
	bundlePath := filepath.Join(t.TempDir(), "bundle.json")
	code, out, _ = runCLI(t, "", "--root", root, "export", "--out", bundlePath, "--json")
	if code != 0 || !strings.Contains(out, `"files"`) {
		t.Fatalf("export: %d %s", code, out)
	}
	taskFiles, _ := filepath.Glob(filepath.Join(root, ".ai", "tasks", "*.md"))
	if len(taskFiles) == 0 {
		t.Fatal("no task card to test restore")
	}
	os.RemoveAll(filepath.Join(root, ".ai", "tasks"))
	code, out, _ = runCLI(t, "", "--root", root, "restore", "--file", bundlePath, "--dry-run", "--json")
	if code != 0 || !strings.Contains(out, `"dry_run":true`) {
		t.Fatalf("restore dry-run: %d %s", code, out)
	}
	if _, err := os.Stat(taskFiles[0]); !os.IsNotExist(err) {
		t.Fatal("restore dry-run wrote files")
	}
	code, out, _ = runCLI(t, "", "--root", root, "restore", "--file", bundlePath, "--json")
	if code != 0 || !strings.Contains(out, `"restored":1`) {
		t.Fatalf("restore: %d %s", code, out)
	}
	// Restore conflict without force when file differs.
	os.WriteFile(taskFiles[0], []byte("changed"), 0o644)
	code, out, _ = runCLI(t, "", "--root", root, "restore", "--file", bundlePath, "--json")
	if code != ExitConflict || !strings.Contains(out, "REVISION_CONFLICT") {
		t.Fatalf("restore conflict: %d %s", code, out)
	}
	if b, _ := os.ReadFile(taskFiles[0]); string(b) != "changed" {
		t.Fatal("restore overwrote conflicting file without force")
	}
	code, out, _ = runCLI(t, "", "--root", root, "restore", "--file", bundlePath, "--force", "--json")
	if code != 0 {
		t.Fatalf("restore force: %d %s", code, out)
	}
	// reindex + cache status/clear.
	code, out, _ = runCLI(t, "", "--root", root, "reindex", "--json")
	if code != 0 || !strings.Contains(out, `"ok":true`) {
		t.Fatalf("reindex: %d %s", code, out)
	}
	code, out, _ = runCLI(t, "", "--root", root, "cache", "status", "--json")
	if code != 0 || !strings.Contains(out, "index.db") {
		t.Fatalf("cache status: %d %s", code, out)
	}
	code, out, _ = runCLI(t, "", "--root", root, "cache", "clear", "--json")
	if code != 0 || !strings.Contains(out, `"portable_memory":"preserved"`) {
		t.Fatalf("cache clear: %d %s", code, out)
	}
	if _, err := os.Stat(taskFiles[0]); err != nil {
		t.Fatalf("cache clear removed portable task: %v", err)
	}
	// hooks.
	code, out, _ = runCLI(t, "", "hooks", "session-start")
	if code != 0 || !strings.Contains(out, "injectSteps") || !strings.Contains(out, "resume") {
		t.Fatalf("hooks session-start: %d %s", code, out)
	}
	code, out, _ = runCLI(t, "", "--root", root, "hooks", "snapshot", "--json")
	if code != 0 || !strings.Contains(out, "snapshot") {
		t.Fatalf("hooks snapshot: %d %s", code, out)
	}
	// bench deterministic output.
	code, out, _ = runCLI(t, "", "bench", "--fixture", "shop", "--json")
	if code != 0 || !strings.Contains(out, "tokens_estimate") {
		t.Fatalf("bench: %d %s", code, out)
	}
	// version.
	code, out, _ = runCLI(t, "", "--version", "--json")
	if code != 0 || !strings.Contains(out, `"version":"1.0.0"`) {
		t.Fatalf("version: %d %s", code, out)
	}
}

func setupAdaptersEnv(t *testing.T) {
	t.Helper()
	adapters, _ := filepath.Abs(filepath.Join("..", "..", "adapters"))
	t.Setenv("AGENTCTX_ADAPTERS_DIR", adapters)
}

func TestInstallUninstallPreservesForeignAndProjectData(t *testing.T) {
	setupAdaptersEnv(t)
	// Build a real core binary once for copied bin checks.
	core := filepath.Join(t.TempDir(), "agentctx.exe")
	if code, out, errs := runExternal("go", []string{"build", "-o", core, "./cmd/agentctx"}, filepath.Join("..", "..")); code != 0 {
		t.Fatalf("build core: %s %s", out, errs)
	}
	t.Setenv("AGENTCTX_CORE_BIN", core)
	project := copyShop(t)
	// Create project memory to prove uninstall never touches it.
	create := `{"v":1,"op":"create","request_id":"uninst-create","goal":"Сохранить память проекта","acceptance":[{"id":"C1","text":"ok"}]}`
	if code, out, _ := runCLI(t, create, "--root", project, "checkpoint", "--stdin", "--json"); code != 0 {
		t.Fatalf("seed task: %d %s", code, out)
	}
	cards, _ := filepath.Glob(filepath.Join(project, ".ai", "tasks", "*.md"))
	if len(cards) != 1 {
		t.Fatalf("cards=%v", cards)
	}

	// --- OpenCode ---
	ocProfile := t.TempDir()
	os.WriteFile(filepath.Join(ocProfile, "opencode.json"), []byte(`{"theme":"foreign"}`), 0o644)
	os.MkdirAll(filepath.Join(ocProfile, "plugins", "foreign"), 0o755)
	os.WriteFile(filepath.Join(ocProfile, "plugins", "foreign", "index.js"), []byte("foreign"), 0o644)
	for i := 0; i < 2; i++ {
		code, out, errs := runCLI(t, "", "install", "--client", "opencode", "--profile", ocProfile, "--json")
		if code != 0 {
			t.Fatalf("opencode install %d: %d %s %s", i, code, out, errs)
		}
	}
	if _, err := os.Stat(filepath.Join(ocProfile, "plugins", "agentctx.js")); err != nil {
		t.Fatalf("opencode plugin missing: %v", err)
	}
	if _, err := os.Stat(filepath.Join(ocProfile, "bin", "agentctx.exe")); err != nil {
		t.Fatalf("opencode bin missing: %v", err)
	}
	if _, err := os.Stat(filepath.Join(ocProfile, "skills", "agentctx", "SKILL.md")); err != nil {
		t.Fatalf("opencode skill missing: %v", err)
	}
	if b, _ := os.ReadFile(filepath.Join(ocProfile, "opencode.json")); string(b) != `{"theme":"foreign"}` {
		t.Fatal("foreign opencode setting modified")
	}
	if _, err := os.Stat(filepath.Join(ocProfile, "plugins", "foreign", "index.js")); err != nil {
		t.Fatal("foreign plugin removed")
	}
	// Simulate a user modification of an owned file: uninstall must keep it.
	modified := filepath.Join(ocProfile, "plugins", "agentctx.js")
	os.WriteFile(modified, []byte("// user modification\n"), 0o644)
	code, out, _ := runCLI(t, "", "uninstall", "--client", "opencode", "--profile", ocProfile, "--json")
	if code != 0 || !strings.Contains(out, "kept_modified") || !strings.Contains(out, "plugins/agentctx.js") {
		t.Fatalf("opencode uninstall: %d %s", code, out)
	}
	if _, err := os.Stat(modified); err != nil {
		t.Fatal("modified file should be kept")
	}
	if _, err := os.Stat(filepath.Join(ocProfile, "bin", "agentctx.exe")); !os.IsNotExist(err) {
		t.Fatal("owned unmodified bin should be removed")
	}
	if _, err := os.Stat(filepath.Join(ocProfile, "plugins", "foreign", "index.js")); err != nil {
		t.Fatal("foreign plugin removed on uninstall")
	}
	// Reinstall works after uninstall.
	code, out, _ = runCLI(t, "", "install", "--client", "opencode", "--profile", ocProfile, "--json")
	if code != 0 {
		t.Fatalf("opencode reinstall: %d %s", code, out)
	}

	// --- Codex ---
	cxHome := t.TempDir()
	os.MkdirAll(filepath.Join(cxHome, ".codex"), 0o755)
	os.WriteFile(filepath.Join(cxHome, ".codex", "config.toml"), []byte("model = \"foreign-model\"\n"), 0o644)
	os.MkdirAll(filepath.Join(cxHome, ".agents", "plugins"), 0o755)
	os.WriteFile(filepath.Join(cxHome, ".agents", "plugins", "marketplace.json"), []byte(`{"name":"personal","interface":{"displayName":"Personal"},"plugins":[{"name":"other","source":{"source":"local","path":"./other"}}]}`), 0o644)
	for i := 0; i < 2; i++ {
		code, out, errs := runCLI(t, "", "install", "--client", "codex", "--profile", cxHome, "--json")
		if code != 0 {
			t.Fatalf("codex install %d: %d %s %s", i, code, out, errs)
		}
	}
	mkBytes, _ := os.ReadFile(filepath.Join(cxHome, ".agents", "plugins", "marketplace.json"))
	var mk map[string]any
	if err := json.Unmarshal(mkBytes, &mk); err != nil {
		t.Fatal(err)
	}
	if mk["name"] != "personal" {
		t.Fatalf("foreign marketplace name changed: %v", mk["name"])
	}
	plugins := mk["plugins"].([]any)
	if len(plugins) != 2 {
		t.Fatalf("marketplace entries duplicated or lost: %v", plugins)
	}
	cfg, _ := os.ReadFile(filepath.Join(cxHome, ".codex", "config.toml"))
	if strings.Count(string(cfg), `[plugins."agentctx@personal"]`) != 1 {
		t.Fatalf("config block duplicated or missing:\n%s", cfg)
	}
	if strings.Count(string(cfg), `[marketplaces.personal]`) != 1 {
		t.Fatalf("marketplace block duplicated or missing:\n%s", cfg)
	}
	if !strings.Contains(string(cfg), `model = "foreign-model"`) {
		t.Fatalf("foreign config lost:\n%s", cfg)
	}
	mcpCfg, _ := os.ReadFile(filepath.Join(cxHome, ".codex", "plugins", "cache", "personal", "agentctx", "local", ".mcp.json"))
	if strings.Contains(string(mcpCfg), "__AGENTCTX_BIN__") || !strings.Contains(string(mcpCfg), "agentctx.exe") {
		t.Fatalf("mcp.json binary placeholder not rewritten: %s", mcpCfg)
	}
	if _, err := os.Stat(filepath.Join(cxHome, ".codex", "plugins", "agentctx", "skills", "agentctx", "SKILL.md")); err != nil {
		t.Fatalf("codex skill missing: %v", err)
	}
	if _, err := os.Stat(filepath.Join(cxHome, ".codex", "plugins", "agentctx", ".codex-plugin", "plugin.json")); err != nil {
		t.Fatalf("codex manifest missing: %v", err)
	}
	if _, err := os.Stat(filepath.Join(cxHome, ".codex", "plugins", "cache", "personal", "agentctx", "local", "bin", "agentctx.exe")); err != nil {
		t.Fatalf("codex bundled bin missing: %v", err)
	}
	if _, err := os.Stat(filepath.Join(cxHome, ".codex", "plugins", "cache", "personal", "agentctx", "local", "skills", "agentctx", "SKILL.md")); err != nil {
		t.Fatalf("codex cache skill missing: %v", err)
	}
	// Uninstall: remove agentctx entry/block, preserve foreign ones.
	code, out, _ = runCLI(t, "", "uninstall", "--client", "codex", "--profile", cxHome, "--json")
	if code != 0 {
		t.Fatalf("codex uninstall: %d %s", code, out)
	}
	mkBytes, _ = os.ReadFile(filepath.Join(cxHome, ".agents", "plugins", "marketplace.json"))
	json.Unmarshal(mkBytes, &mk)
	plugins = mk["plugins"].([]any)
	if len(plugins) != 1 || plugins[0].(map[string]any)["name"] != "other" {
		t.Fatalf("codex uninstall marketplace wrong: %v", plugins)
	}
	cfg, _ = os.ReadFile(filepath.Join(cxHome, ".codex", "config.toml"))
	if strings.Contains(string(cfg), "agentctx") || !strings.Contains(string(cfg), `model = "foreign-model"`) {
		t.Fatalf("codex uninstall config wrong:\n%s", cfg)
	}
	if strings.Contains(string(cfg), "personal") && strings.Contains(string(cfg), "[marketplaces.personal]") {
		t.Fatalf("marketplace block should be removed on uninstall:\n%s", cfg)
	}
	if _, err := os.Stat(filepath.Join(cxHome, ".codex", "plugins", "agentctx")); !os.IsNotExist(err) {
		t.Fatal("codex plugin dir should be removed")
	}
	if _, err := os.Stat(filepath.Join(cxHome, ".codex", "plugins", "cache", "personal", "agentctx", "local")); !os.IsNotExist(err) {
		t.Fatal("codex cache plugin dir should be removed")
	}

	// Fresh Codex profile: creates marketplace and config, removes them on uninstall.
	cxFresh := t.TempDir()
	code, out, _ = runCLI(t, "", "install", "--client", "codex", "--profile", cxFresh, "--json")
	if code != 0 {
		t.Fatalf("codex fresh install: %d %s", code, out)
	}
	if _, err := os.Stat(filepath.Join(cxFresh, ".codex", "config.toml")); err != nil {
		t.Fatal("fresh codex config not created")
	}
	code, out, _ = runCLI(t, "", "uninstall", "--client", "codex", "--profile", cxFresh, "--json")
	if code != 0 {
		t.Fatalf("codex fresh uninstall: %d %s", code, out)
	}
	if _, err := os.Stat(filepath.Join(cxFresh, ".codex", "config.toml")); !os.IsNotExist(err) {
		t.Fatal("fresh created config should be removed")
	}
	if _, err := os.Stat(filepath.Join(cxFresh, ".agents", "plugins", "marketplace.json")); !os.IsNotExist(err) {
		t.Fatal("fresh created marketplace should be removed")
	}

	// --- Antigravity ---
	agHome := t.TempDir()
	// Pre-existing foreign plugin must be preserved.
	os.MkdirAll(filepath.Join(agHome, ".gemini", "config", "plugins", "foreign"), 0o755)
	os.WriteFile(filepath.Join(agHome, ".gemini", "config", "plugins", "foreign", "plugin.json"), []byte("{}"), 0o644)
	for i := 0; i < 2; i++ {
		code, out, errs := runCLI(t, "", "install", "--client", "antigravity", "--profile", agHome, "--json")
		if code != 0 {
			t.Fatalf("antigravity install %d: %d %s %s", i, code, out, errs)
		}
	}
	agDir := filepath.Join(agHome, ".gemini", "config", "plugins", "agentctx")
	if res, err := validateClientPackage("antigravity", agDir); err != nil || res["ok"] != true {
		t.Fatalf("installed antigravity package invalid: %v %v", res, err)
	}
	agMcp, _ := os.ReadFile(filepath.Join(agDir, "mcp_config.json"))
	if strings.Contains(string(agMcp), "__AGENTCTX_BIN__") || !strings.Contains(string(agMcp), "agentctx.exe") {
		t.Fatalf("antigravity mcp_config placeholder not rewritten: %s", agMcp)
	}
	if _, err := os.Stat(filepath.Join(agDir, "bin", "agentctx.exe")); err != nil {
		t.Fatalf("antigravity bin missing: %v", err)
	}
	code, out, _ = runCLI(t, "", "uninstall", "--client", "antigravity", "--profile", agHome, "--json")
	if code != 0 {
		t.Fatalf("antigravity uninstall: %d %s", code, out)
	}
	if _, err := os.Stat(agDir); !os.IsNotExist(err) {
		t.Fatal("antigravity plugin dir should be removed")
	}
	if _, err := os.Stat(filepath.Join(agHome, ".gemini", "config", "plugins", "foreign", "plugin.json")); err != nil {
		t.Fatal("foreign antigravity plugin removed")
	}

	// --- generic MCP ---
	mcpProfile := t.TempDir()
	code, out, _ = runCLI(t, "", "install", "--client", "mcp", "--profile", mcpProfile, "--json")
	if code != 0 {
		t.Fatalf("mcp install: %d %s", code, out)
	}
	mcpBytes, _ := os.ReadFile(filepath.Join(mcpProfile, "agentctx-mcp.json"))
	if !strings.Contains(string(mcpBytes), "agentctx") || !strings.Contains(string(mcpBytes), `"mcp"`) {
		t.Fatalf("mcp config wrong: %s", mcpBytes)
	}
	code, out, _ = runCLI(t, "", "uninstall", "--client", "mcp", "--profile", mcpProfile, "--json")
	if code != 0 {
		t.Fatalf("mcp uninstall: %d %s", code, out)
	}
	if _, err := os.Stat(filepath.Join(mcpProfile, "agentctx-mcp.json")); !os.IsNotExist(err) {
		t.Fatal("mcp config should be removed")
	}

	// Project memory untouched by all install/uninstall operations.
	if _, err := os.Stat(cards[0]); err != nil {
		t.Fatalf("project card lost: %v", err)
	}
}

func TestValidatePackages(t *testing.T) {
	adapters, _ := filepath.Abs(filepath.Join("..", "..", "adapters"))
	for _, client := range []string{"opencode", "codex", "antigravity"} {
		dir := filepath.Join(adapters, client)
		res, err := validateClientPackage(client, dir)
		if err != nil {
			t.Fatalf("%s validate error: %v", client, err)
		}
		if res["ok"] != true {
			t.Fatalf("%s package invalid: %v", client, res["problems"])
		}
	}
	// Tampered antigravity package must fail validation.
	bad := t.TempDir()
	os.WriteFile(filepath.Join(bad, "plugin.json"), []byte(`{"$schema":"https://antigravity.google/schemas/v1/plugin.json","name":"Bad Name","displayName":"AgentCtx Plugin","version":"x","description":""}`), 0o644)
	res, _ := validateClientPackage("antigravity", bad)
	if res["ok"] == true {
		t.Fatal("invalid antigravity package passed validation")
	}
	// CLI validate exit code.
	code, out, _ := runCLI(t, "", "validate", "--client", "codex", "--path", filepath.Join(adapters, "codex"), "--json")
	if code != 0 || !strings.Contains(out, `"ok":true`) {
		t.Fatalf("validate CLI: %d %s", code, out)
	}
}

// TestCLIMCPTransportSwitch verifies that a task created through the CLI is
// visible through an independent MCP process, that an MCP update is visible
// back through the CLI with the same ID and revision, and vice versa.
func TestCLIMCPTransportSwitch(t *testing.T) {
	root := copyShop(t)
	create := `{"v":1,"op":"create","request_id":"switch-cli-create","goal":"Предпросмотр импорта CSV","constraints":["До подтверждения не записывать товары в БД"],"acceptance":[{"id":"C1","text":"Ошибочные строки имеют номера"}],"scope":["src/import"],"next":"Проверить validateRow"}`
	code, out, _ := runCLI(t, create, "--root", root, "checkpoint", "--stdin", "--json")
	if code != 0 {
		t.Fatalf("CLI create failed: %d %s", code, out)
	}
	var created map[string]any
	if err := json.Unmarshal([]byte(out), &created); err != nil {
		t.Fatal(err)
	}
	task := created["task"].(string)
	mcpInput := strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2024-11-05","capabilities":{},"clientInfo":{"name":"switch-test","version":"1"}}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"resume","arguments":{"v":1,"task":"` + task + `"}}}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"checkpoint","arguments":{"v":1,"op":"update","task":"` + task + `","request_id":"switch-mcp-update","expected_rev":1,"next":"MCP updated next step"}}}`,
	}, "\n") + "\n"
	code, out, _ = runCLI(t, mcpInput, "--root", root, "mcp")
	if code != 0 {
		t.Fatalf("MCP process failed: %d %s", code, out)
	}
	var resumeResp, updateResp map[string]any
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "{") {
			continue
		}
		var msg map[string]any
		if err := json.Unmarshal([]byte(line), &msg); err != nil {
			continue
		}
		switch msg["id"] {
		case float64(2):
			resumeResp = msg
		case float64(3):
			updateResp = msg
		}
	}
	if resumeResp == nil || updateResp == nil {
		t.Fatalf("missing MCP responses: %s", out)
	}
	if strings.Contains(fmtJSON(resumeResp), "isError\":true") {
		t.Fatalf("MCP resume failed: %s", fmtJSON(resumeResp))
	}
	if !strings.Contains(fmtJSON(resumeResp), task) || !strings.Contains(fmtJSON(resumeResp), `"rev":1`) {
		t.Fatalf("MCP resume did not see CLI task/rev: %s", fmtJSON(resumeResp))
	}
	if strings.Contains(fmtJSON(updateResp), "isError\":true") || !strings.Contains(fmtJSON(updateResp), `"rev":2`) {
		t.Fatalf("MCP update failed: %s", fmtJSON(updateResp))
	}
	// CLI sees the MCP update with same ID and rev.
	code, out, _ = runCLI(t, "", "--root", root, "resume", "--task", task, "--json")
	if code != 0 {
		t.Fatalf("CLI resume failed: %d %s", code, out)
	}
	var resumed map[string]any
	if err := json.Unmarshal([]byte(out), &resumed); err != nil {
		t.Fatal(err)
	}
	if resumed["task"] != task || resumed["rev"] != float64(2) || resumed["next"] != "MCP updated next step" {
		t.Fatalf("CLI did not see MCP update: %v", resumed)
	}
}

func fmtJSON(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

// runExternal runs an external command (used only to build the core binary in tests).
func runExternal(name string, args []string, dir string) (int, string, string) {
	cmd := exec.Command(name, args...)
	cmd.Dir = dir
	var out, errb bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &errb
	err := cmd.Run()
	code := 0
	if err != nil {
		if ee, ok := err.(*exec.ExitError); ok {
			code = ee.ExitCode()
		} else {
			code = 1
		}
	}
	return code, out.String(), errb.String()
}
