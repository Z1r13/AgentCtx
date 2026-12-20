package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"time"

	"github.com/Z1r13/AgentCtx/internal/model"
	"github.com/Z1r13/AgentCtx/internal/ops"
	"github.com/Z1r13/AgentCtx/internal/render"
	"github.com/Z1r13/AgentCtx/internal/store"
)

func findFixture(name string) string {
	candidates := []string{}
	if wd, err := os.Getwd(); err == nil {
		candidates = append(candidates, filepath.Join(wd, "fixtures", name))
	}
	if exe, err := os.Executable(); err == nil {
		dir := filepath.Dir(exe)
		candidates = append(candidates, filepath.Join(dir, "fixtures", name), filepath.Join(dir, "..", "fixtures", name))
	}
	// Walk up from the current directory (supports `go test` and repo runs).
	if wd, err := os.Getwd(); err == nil {
		d := wd
		for i := 0; i < 4; i++ {
			candidates = append(candidates, filepath.Join(d, "fixtures", name))
			d = filepath.Dir(d)
		}
	}
	if env := os.Getenv("AGENTCTX_FIXTURES_DIR"); env != "" {
		candidates = append(candidates, filepath.Join(env, name))
	}
	for _, c := range candidates {
		if st, err := os.Stat(c); err == nil && st.IsDir() {
			abs, _ := filepath.Abs(c)
			return abs
		}
	}
	return ""
}

func copyDirSimple(src, dst string) error {
	return filepath.WalkDir(src, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, rerr := filepath.Rel(src, path)
		if rerr != nil {
			return rerr
		}
		if rel == "." {
			return nil
		}
		if d.IsDir() {
			if d.Name() == ".git" || d.Name() == ".ai" {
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
}

func jsonSize(v any) int {
	b, _ := json.Marshal(v)
	return len(b)
}

func (c *cli) cmdBench(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("bench", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var fixture string
	fs.StringVar(&fixture, "fixture", "shop", "fixture name under fixtures/")
	if err := fs.Parse(args); err != nil {
		return ExitInvalid
	}
	src := findFixture(fixture)
	if src == "" {
		return c.fail(stdout, stderr, model.NewError(model.ErrNotFound, "fixture not found: fixtures/"+fixture, "Run bench from the repository root or pass --fixture.", false, nil))
	}
	tmp, err := os.MkdirTemp("", "agentctx-bench-*")
	if err != nil {
		return c.fail(stdout, stderr, err)
	}
	defer os.RemoveAll(tmp)
	wsDir := filepath.Join(tmp, "project")
	if err := copyDirSimple(src, wsDir); err != nil {
		return c.fail(stdout, stderr, err)
	}
	w, err := store.Open(wsDir)
	if err != nil {
		return c.fail(stdout, stderr, err)
	}
	o := ops.New(w)
	// Measure cold resume (no state).
	t0 := time.Now()
	cold, err := o.Resume(ops.ResumeRequest{Goal: "Продолжи импорт CSV"})
	coldDur := time.Since(t0)
	if err != nil {
		return c.fail(stdout, stderr, err)
	}
	// Create a representative task.
	constraints := []string{"До подтверждения не записывать товары в БД"}
	acceptance := []model.Criterion{{ID: "C1", Text: "Ошибочные строки показаны с номерами"}, {ID: "C2", Text: "Предпросмотр не изменяет базу"}}
	scope := []string{"src/import", "tests/import"}
	refs := []string{"src/import/csv.mjs#validateRow", "tests/import/import.test.mjs"}
	next := "Сверить validateRow с тестами"
	_, err = o.Checkpoint(ops.CheckpointRequest{V: 1, Op: "create", RequestID: "bench-create-001", Goal: "Предпросмотр импорта CSV", Constraints: &constraints, Acceptance: &acceptance, Scope: &scope, Refs: &refs, Next: &next})
	if err != nil {
		return c.fail(stdout, stderr, err)
	}
	t0 = time.Now()
	res, err := o.Resume(ops.ResumeRequest{Goal: "Продолжи импорт CSV"})
	resDur := time.Since(t0)
	if err != nil {
		return c.fail(stdout, stderr, err)
	}
	t0 = time.Now()
	insp, err := o.Inspect(ops.InspectRequest{Symbol: "validateRow", Limit: 5})
	inspDur := time.Since(t0)
	if err != nil {
		return c.fail(stdout, stderr, err)
	}
	// Warm inspect (index present).
	t1 := time.Now()
	insp2, _ := o.Inspect(ops.InspectRequest{Query: "validateRow", Limit: 5})
	insp2Dur := time.Since(t1)
	if insp2 == nil {
		insp2 = insp
	}
	// Baseline: reading all project source files.
	var baselineBytes int
	var baselineFiles []string
	_ = filepath.WalkDir(wsDir, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			if d.Name() == ".git" || d.Name() == ".ai" || d.Name() == "node_modules" {
				return filepath.SkipDir
			}
			return nil
		}
		if d.Type().IsRegular() && !store.SecretFile(d.Name()) {
			if info, err := d.Info(); err == nil {
				baselineBytes += int(info.Size())
				rel, _ := filepath.Rel(wsDir, path)
				baselineFiles = append(baselineFiles, filepath.ToSlash(rel))
			}
		}
		return nil
	})
	sort.Strings(baselineFiles)
	resJSON := jsonSize(res)
	inspJSON := jsonSize(insp)
	textBytes := len(render.ResumeText(res)) + len(render.InspectText(insp))
	toolSchemaBytes := 0
	// schema cost is measured in the MCP package tests; approximate here via
	// the same four-tool payload using an external command is unnecessary.
	resp := map[string]any{
		"v":                              model.APIVersion,
		"kind":                           "deterministic local output-size benchmark; no model calls, no telemetry",
		"fixture":                        fixture,
		"baseline_files":                 baselineFiles,
		"baseline_bytes":                 baselineBytes,
		"baseline_tokens_estimate":       (baselineBytes + 3) / 4,
		"cold_resume":                    map[string]any{"state": cold.State, "bytes": jsonSize(cold), "tokens_estimate": (jsonSize(cold) + 3) / 4, "ms": coldDur.Milliseconds()},
		"resume":                         map[string]any{"bytes": resJSON, "tokens_estimate": (resJSON + 3) / 4, "text_bytes": len(render.ResumeText(res)), "text_tokens_estimate": (len(render.ResumeText(res)) + 3) / 4, "ms": resDur.Milliseconds()},
		"inspect_symbol":                 map[string]any{"bytes": inspJSON, "tokens_estimate": (inspJSON + 3) / 4, "text_bytes": len(render.InspectText(insp)), "text_tokens_estimate": (len(render.InspectText(insp)) + 3) / 4, "ms": inspDur.Milliseconds()},
		"inspect_query_warm":             map[string]any{"bytes": jsonSize(insp2), "ms": insp2Dur.Milliseconds()},
		"resume_plus_inspect_text_bytes": textBytes,
		"resume_plus_inspect_text_tokens_estimate": (textBytes + 3) / 4,
		"reduction_vs_full_read_bytes_ratio": func() float64 {
			if baselineBytes == 0 {
				return 0
			}
			return float64(baselineBytes) / float64(textBytes)
		}(),
		"unit":  "tokens_estimate = ceil(bytes/4); deterministic estimate, not a provider tokenizer",
		"notes": "Measures AgentCtx output size vs reading all fixture files. Does not measure model behavior or money; see docs/BENCHMARK.md for methodology and limitations.",
	}
	_ = toolSchemaBytes
	if c.jsonOut {
		writeJSON(stdout, resp)
	} else {
		fmt.Fprintf(stdout, "bench fixture=%s (local deterministic output sizes)\n", fixture)
		fmt.Fprintf(stdout, "baseline full read: %d bytes (~%d est tokens, %d files)\n", baselineBytes, (baselineBytes+3)/4, len(baselineFiles))
		fmt.Fprintf(stdout, "resume text: %d bytes (~%d est tokens); json: %d bytes; %d ms\n", len(render.ResumeText(res)), (len(render.ResumeText(res))+3)/4, resJSON, resDur.Milliseconds())
		fmt.Fprintf(stdout, "inspect symbol text: %d bytes (~%d est tokens); json: %d bytes; %d ms\n", len(render.InspectText(insp)), (len(render.InspectText(insp))+3)/4, inspJSON, inspDur.Milliseconds())
		fmt.Fprintf(stdout, "resume+inspect text total: %d bytes (~%d est tokens), ratio vs full read %.2fx\n", textBytes, (textBytes+3)/4, resp["reduction_vs_full_read_bytes_ratio"])
		fmt.Fprintln(stdout, "note: output-size measurement only; no model/LLM run, no paid quota used")
	}
	return ExitOK
}
