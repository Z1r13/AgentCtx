package main

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/Z1r13/AgentCtx/internal/index"
	"github.com/Z1r13/AgentCtx/internal/model"
	"github.com/Z1r13/AgentCtx/internal/store"
)

func (c *cli) cmdInit(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("init", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var dryRun bool
	fs.BoolVar(&dryRun, "dry-run", false, "show planned actions without writing")
	if err := fs.Parse(args); err != nil {
		return ExitInvalid
	}
	w, err := store.Open(c.root)
	if err != nil {
		return c.fail(stdout, stderr, err)
	}
	type action struct {
		Action string `json:"action"`
		Path   string `json:"path"`
		Reason string `json:"reason,omitempty"`
	}
	var actions []action = []action{}
	cfgPath := w.Rel(w.ConfigPath())
	if _, err := os.Stat(w.ConfigPath()); os.IsNotExist(err) {
		actions = append(actions, action{Action: "create", Path: cfgPath, Reason: "config with schema version and a new portable project_id"})
	} else if err == nil && w.Config.ProjectID == "" {
		actions = append(actions, action{Action: "update", Path: cfgPath, Reason: "add missing portable project_id, preserving existing content"})
	}
	if w.AIDirRel != model.DefaultAIDir {
		actions = append(actions, action{Action: "info", Path: w.AIDirRel, Reason: ".ai is occupied by foreign content; using the alternative directory"})
	}
	if !dryRun {
		if err := w.EnsureConfig(); err != nil {
			return c.fail(stdout, stderr, err)
		}
	}
	res := map[string]any{"v": model.APIVersion, "ok": true, "dry_run": dryRun, "root": w.Root, "ai_dir": w.AIDirRel, "config": cfgPath, "actions": actions, "project_id": w.Config.ProjectID}
	if dryRun {
		res["planned"] = len(actions)
	} else {
		res["project_id"] = w.Config.ProjectID
	}
	if c.jsonOut {
		writeJSON(stdout, res)
	} else {
		if len(actions) == 0 {
			fmt.Fprintf(stdout, "init: %s already initialized (project_id=%s)\n", cfgPath, w.Config.ProjectID)
		}
		for _, a := range actions {
			fmt.Fprintf(stdout, "%s %s — %s\n", a.Action, a.Path, a.Reason)
		}
	}
	return ExitOK
}

func (c *cli) cmdDoctor(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("doctor", flag.ContinueOnError)
	fs.SetOutput(stderr)
	if err := fs.Parse(args); err != nil {
		return ExitInvalid
	}
	w, err := store.Open(c.root)
	if err != nil {
		// Doctor must still report structured diagnostics for broken configs.
		e := model.AsError(err)
		if c.jsonOut {
			writeJSON(stdout, map[string]any{"v": model.APIVersion, "ok": false, "problems": []string{e.Code + ": " + e.Reason}, "error": e})
		} else {
			fmt.Fprintf(stderr, "doctor: %s: %s\n", e.Code, e.Reason)
		}
		return exitForError(e)
	}
	problems := []string{}
	warnings := []string{}
	git := w.GitFacts()
	cfgExists := false
	if _, err := os.Stat(w.ConfigPath()); err == nil {
		cfgExists = true
	}
	tasks, taskErr := w.LoadTasks()
	statusCounts := map[string]int{}
	var activeIDs []string
	for _, t := range tasks {
		statusCounts[t.Status]++
		if model.ActiveStatus(t.Status) {
			activeIDs = append(activeIDs, t.ID)
		}
	}
	if taskErr != nil {
		if e, ok := taskErr.(*model.Error); ok {
			problems = append(problems, e.Code+": "+e.Reason)
		} else {
			problems = append(problems, taskErr.Error())
		}
	}
	localExists := false
	if st, err := os.Stat(w.LocalDir()); err == nil && st.IsDir() {
		localExists = true
	}
	idxPath := filepath.Join(w.LocalDir(), "index.db")
	idxInfo := map[string]any{"exists": false}
	if st, err := os.Stat(idxPath); err == nil {
		idxInfo = map[string]any{"exists": true, "size": st.Size()}
	}
	profiles := store.SortedKeys(w.Config.Checks)
	if len(profiles) == 0 {
		warnings = append(warnings, "no check profiles configured in .ai/config.toml; verify can still record manual/result evidence")
	}
	if !git.Available {
		warnings = append(warnings, "git not available: using local identity and file fingerprints")
	}
	if git.Merging {
		warnings = append(warnings, "git merge is in progress")
	}
	if git.Detached {
		warnings = append(warnings, "detached HEAD")
	}
	adapters := map[string]bool{}
	for _, p := range []string{".opencode/plugins/agentctx", ".agents/plugins/agentctx", ".codex/plugins/agentctx"} {
		if st, err := os.Stat(filepath.Join(w.Root, filepath.FromSlash(p))); err == nil && st.IsDir() {
			adapters[p] = true
		}
	}
	res := map[string]any{
		"v":              model.APIVersion,
		"ok":             len(problems) == 0,
		"version":        Version,
		"root":           w.Root,
		"ai_dir":         w.AIDirRel,
		"config_exists":  cfgExists,
		"config_schema":  w.Config.Schema,
		"format_version": model.FormatVersion,
		"project_id":     w.Config.ProjectID,
		"git":            git,
		"tasks": map[string]any{
			"count":     len(tasks),
			"by_status": statusCounts,
			"active":    activeIDs,
		},
		"local": map[string]any{
			"exists":    localExists,
			"index":     idxInfo,
			"evidence":  fileExists(filepath.Join(w.LocalDir(), "evidence.json")),
			"logs":      dirCount(filepath.Join(w.LocalDir(), "logs")),
			"snapshots": dirCount(filepath.Join(w.LocalDir(), "snapshots")),
		},
		"check_profiles":        profiles,
		"adapters_in_workspace": adapters,
		"problems":              problems,
		"warnings":              warnings,
	}
	if c.jsonOut {
		writeJSON(stdout, res)
	} else {
		fmt.Fprintf(stdout, "agentctx %s — %s\n", Version, w.Root)
		fmt.Fprintf(stdout, "ai_dir=%s config=%v project_id=%s\n", w.AIDirRel, cfgExists, w.Config.ProjectID)
		fmt.Fprintf(stdout, "tasks=%d active=%d git=%v dirty=%v\n", len(tasks), len(activeIDs), git.Available, git.Dirty)
		for _, p := range problems {
			fmt.Fprintln(stdout, "PROBLEM: "+p)
		}
		for _, x := range warnings {
			fmt.Fprintln(stdout, "warning: "+x)
		}
		if len(problems) == 0 {
			fmt.Fprintln(stdout, "status: ok")
		}
	}
	if len(problems) > 0 {
		return ExitInvalid
	}
	return ExitOK
}

func fileExists(p string) bool {
	st, err := os.Stat(p)
	return err == nil && !st.IsDir()
}

func dirCount(dir string) int {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return 0
	}
	n := 0
	for _, e := range entries {
		if !e.IsDir() {
			n++
		}
	}
	return n
}

func (c *cli) cmdReindex(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("reindex", flag.ContinueOnError)
	fs.SetOutput(stderr)
	if err := fs.Parse(args); err != nil {
		return ExitInvalid
	}
	w, _, err := c.open()
	if err != nil {
		return c.fail(stdout, stderr, err)
	}
	ix, err := index.Open(w)
	if err != nil {
		return c.fail(stdout, stderr, err)
	}
	defer ix.Close()
	stats, err := ix.Resync()
	if err != nil {
		return c.fail(stdout, stderr, err)
	}
	res := map[string]any{"v": model.APIVersion, "ok": true, "root": w.Root, "index": w.Rel(filepath.Join(w.LocalDir(), "index.db")), "stats": stats}
	if c.jsonOut {
		writeJSON(stdout, res)
	} else {
		fmt.Fprintf(stdout, "reindexed %d files (%d updated, %d removed, %d symbols)\n", stats.Files, stats.Updated, stats.Removed, stats.Symbols)
	}
	return ExitOK
}

type exportBundle struct {
	V         int               `json:"v"`
	Format    int               `json:"format"`
	Exported  string            `json:"exported_at"`
	ProjectID string            `json:"project_id,omitempty"`
	Files     map[string]string `json:"files"`
}

func (c *cli) cmdExport(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("export", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var out string
	fs.StringVar(&out, "out", "", "write bundle to file instead of stdout")
	if err := fs.Parse(args); err != nil {
		return ExitInvalid
	}
	w, _, err := c.open()
	if err != nil {
		return c.fail(stdout, stderr, err)
	}
	bundle := exportBundle{V: model.APIVersion, Format: model.FormatVersion, Exported: store.Now(), ProjectID: w.Config.ProjectID, Files: map[string]string{}}
	if st, err := os.Stat(w.AIDir); err == nil && st.IsDir() {
		_ = filepath.WalkDir(w.AIDir, func(path string, d os.DirEntry, err error) error {
			if err != nil {
				return nil
			}
			if d.IsDir() {
				if path == w.AIDir && d.Name() == filepath.Base(w.AIDir) {
					return nil
				}
				if d.Name() == "local" {
					return filepath.SkipDir
				}
				return nil
			}
			if !d.Type().IsRegular() {
				return nil
			}
			rel, rerr := filepath.Rel(w.Root, path)
			if rerr != nil {
				return nil
			}
			b, rerr := os.ReadFile(path)
			if rerr != nil || len(b) > 4*1024*1024 {
				return nil
			}
			bundle.Files[filepath.ToSlash(rel)] = string(b)
			return nil
		})
	}
	data, _ := json.MarshalIndent(bundle, "", "  ")
	if out != "" {
		if err := store.WriteFileAtomic(out, append(data, '\n'), 0o644); err != nil {
			return c.fail(stdout, stderr, err)
		}
		if c.jsonOut {
			writeJSON(stdout, map[string]any{"v": model.APIVersion, "ok": true, "out": out, "files": len(bundle.Files)})
		} else {
			fmt.Fprintf(stdout, "exported %d files to %s\n", len(bundle.Files), out)
		}
		return ExitOK
	}
	_, _ = stdout.Write(append(data, '\n'))
	return ExitOK
}

func (c *cli) cmdRestore(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("restore", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var file string
	var dryRun, force, useStdin bool
	fs.StringVar(&file, "file", "", "bundle file")
	fs.BoolVar(&dryRun, "dry-run", false, "show actions without writing")
	fs.BoolVar(&force, "force", false, "overwrite differing existing files")
	fs.BoolVar(&useStdin, "stdin", false, "read bundle from stdin")
	if err := fs.Parse(args); err != nil {
		return ExitInvalid
	}
	var raw []byte
	var err error
	if file != "" {
		raw, err = os.ReadFile(file)
	} else if useStdin {
		raw, err = io.ReadAll(io.LimitReader(stdin, 16*1024*1024))
	} else {
		return c.fail(stdout, stderr, model.NewError(model.ErrInvalid, "restore requires --file or --stdin", "Pass an exported bundle.", false, nil))
	}
	if err != nil {
		return c.fail(stdout, stderr, err)
	}
	var bundle exportBundle
	if err := json.Unmarshal(raw, &bundle); err != nil {
		return c.fail(stdout, stderr, model.NewError(model.ErrInvalid, "invalid export bundle: "+err.Error(), "Pass a bundle produced by agentctx export.", false, nil))
	}
	if bundle.V > model.APIVersion {
		return c.fail(stdout, stderr, model.NewError(model.ErrFormat, "bundle version is newer than supported", "Update AgentCtx before restoring.", false, map[string]any{"bundle_v": bundle.V, "supported": model.APIVersion}))
	}
	w, _, err := c.open()
	if err != nil {
		return c.fail(stdout, stderr, err)
	}
	actions := []map[string]any{}
	var conflicts []string
	planned := map[string][]byte{}
	for rel, content := range bundle.Files {
		norm := filepath.ToSlash(rel)
		if strings.HasPrefix(norm, model.DefaultAIDir+"/") {
			norm = strings.TrimPrefix(norm, model.DefaultAIDir+"/")
		} else if strings.HasPrefix(norm, model.AltAIDir+"/") {
			norm = strings.TrimPrefix(norm, model.AltAIDir+"/")
		} else {
			conflicts = append(conflicts, rel+" (outside .ai)")
			continue
		}
		if strings.HasPrefix(norm, "local/") || norm == "local" {
			continue
		}
		// Allow only known portable files/directories.
		allowed := norm == "config.toml" || norm == "project.md" || strings.HasPrefix(norm, "tasks/") || strings.HasPrefix(norm, "memory/") || strings.HasPrefix(norm, "decisions/") || strings.HasPrefix(norm, "research/")
		if !allowed {
			conflicts = append(conflicts, rel+" (unsupported path)")
			continue
		}
		targetRel := filepath.ToSlash(filepath.Join(w.AIDirRel, filepath.FromSlash(norm)))
		abs, serr := w.SafeJoin(targetRel)
		if serr != nil {
			conflicts = append(conflicts, rel+" (unsafe path)")
			continue
		}
		cur, rerr := os.ReadFile(abs)
		if rerr == nil {
			if string(cur) == content {
				continue
			}
			if !force {
				conflicts = append(conflicts, targetRel)
				continue
			}
			actions = append(actions, map[string]any{"action": "overwrite", "path": targetRel})
		} else {
			actions = append(actions, map[string]any{"action": "create", "path": targetRel})
		}
		planned[abs] = []byte(content)
	}
	if len(conflicts) > 0 {
		return c.fail(stdout, stderr, model.NewError(model.ErrRevision, "restore would overwrite differing files or hit unsupported paths", "Re-run with --force to overwrite listed files; existing files were left untouched.", false, map[string]any{"conflicts": conflicts}))
	}
	if !dryRun {
		keys := make([]string, 0, len(planned))
		for k := range planned {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			if err := store.WriteFileAtomic(k, planned[k], 0o644); err != nil {
				return c.fail(stdout, stderr, err)
			}
		}
	}
	res := map[string]any{"v": model.APIVersion, "ok": true, "dry_run": dryRun, "actions": actions, "restored": len(planned), "root": w.Root}
	if c.jsonOut {
		writeJSON(stdout, res)
	} else {
		for _, a := range actions {
			fmt.Fprintf(stdout, "%v %v\n", a["action"], a["path"])
		}
		fmt.Fprintf(stdout, "restored %d file(s) (dry_run=%v)\n", len(planned), dryRun)
	}
	return ExitOK
}

func (c *cli) cmdCache(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		return c.fail(stdout, stderr, model.NewError(model.ErrInvalid, "cache requires a subcommand: status, view, clear", "Use agentctx cache status|view|clear.", false, nil))
	}
	sub := args[0]
	fs := flag.NewFlagSet("cache "+sub, flag.ContinueOnError)
	fs.SetOutput(stderr)
	var all bool
	var file string
	fs.BoolVar(&all, "all", false, "include workspace binding, evidence and request journal")
	fs.StringVar(&file, "file", "", "view a specific local file (bounded, redacted)")
	if err := fs.Parse(args[1:]); err != nil {
		return ExitInvalid
	}
	w, _, err := c.open()
	if err != nil {
		return c.fail(stdout, stderr, err)
	}
	local := w.LocalDir()
	switch sub {
	case "status", "view":
		type fileInfo struct {
			Path string `json:"path"`
			Size int64  `json:"size"`
		}
		files := []fileInfo{}
		var total int64
		if st, err := os.Stat(local); err == nil && st.IsDir() {
			_ = filepath.WalkDir(local, func(path string, d os.DirEntry, err error) error {
				if err != nil || d.IsDir() {
					return nil
				}
				if info, err := d.Info(); err == nil {
					files = append(files, fileInfo{Path: w.Rel(path), Size: info.Size()})
					total += info.Size()
				}
				return nil
			})
		}
		sort.Slice(files, func(i, j int) bool { return files[i].Path < files[j].Path })
		if sub == "view" && file != "" {
			abs, serr := w.SafeJoin(filepath.ToSlash(filepath.Join(w.AIDirRel, "local", filepath.FromSlash(file))))
			if serr != nil {
				return c.fail(stdout, stderr, serr)
			}
			b, rerr := os.ReadFile(abs)
			if rerr != nil {
				return c.fail(stdout, stderr, model.NewError(model.ErrInvalid, "local file not found: "+file, "Use cache view to list local files.", false, nil))
			}
			if len(b) > 8192 {
				b = b[:8192]
			}
			if c.jsonOut {
				writeJSON(stdout, map[string]any{"v": model.APIVersion, "path": w.Rel(abs), "content": store.Redact(string(b))})
			} else {
				fmt.Fprint(stdout, store.Redact(string(b)))
			}
			return ExitOK
		}
		res := map[string]any{"v": model.APIVersion, "ok": true, "local_dir": w.Rel(local), "exists": len(files) > 0, "files": files, "total_bytes": total, "workspace_id": w.WorkspaceID()}
		if c.jsonOut {
			writeJSON(stdout, res)
		} else {
			fmt.Fprintf(stdout, "%s (%d files, %d bytes)\n", w.Rel(local), len(files), total)
			for _, f := range files {
				fmt.Fprintf(stdout, "  %s (%d bytes)\n", f.Path, f.Size)
			}
		}
		return ExitOK
	case "clear":
		removed := []string{}
		if all {
			if st, err := os.Stat(local); err == nil && st.IsDir() {
				if err := os.RemoveAll(local); err != nil {
					return c.fail(stdout, stderr, err)
				}
				removed = append(removed, w.Rel(local))
			}
		} else {
			targets := []string{
				filepath.Join(local, "index.db"),
				filepath.Join(local, "index.db-wal"),
				filepath.Join(local, "index.db-shm"),
				filepath.Join(local, "logs"),
				filepath.Join(local, "snapshots"),
				filepath.Join(local, "requests.json"),
			}
			for _, t := range targets {
				if _, err := os.Stat(t); err == nil {
					if err := os.RemoveAll(t); err != nil {
						return c.fail(stdout, stderr, err)
					}
					removed = append(removed, w.Rel(t))
				}
			}
		}
		res := map[string]any{"v": model.APIVersion, "ok": true, "removed": removed, "all": all, "portable_memory": "preserved"}
		if c.jsonOut {
			writeJSON(stdout, res)
		} else {
			fmt.Fprintf(stdout, "cleared %d local cache item(s); portable .ai memory preserved\n", len(removed))
		}
		return ExitOK
	default:
		return c.fail(stdout, stderr, model.NewError(model.ErrInvalid, "unknown cache subcommand: "+sub, "Use status, view or clear.", false, nil))
	}
}

func (c *cli) cmdKnowledge(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		return c.fail(stdout, stderr, model.NewError(model.ErrInvalid, "knowledge requires a subcommand: add, list", "Use agentctx knowledge add|list.", false, nil))
	}
	sub := args[0]
	fs := flag.NewFlagSet("knowledge "+sub, flag.ContinueOnError)
	fs.SetOutput(stderr)
	var scope, statement, kind, status, origin, refs, sourceHash, verified string
	fs.StringVar(&scope, "scope", "", "scope/module")
	fs.StringVar(&statement, "statement", "", "short statement")
	fs.StringVar(&kind, "kind", "fact", "requirement|fact|decision|invariant|preference|hypothesis|failed_attempt|verification_result")
	fs.StringVar(&status, "status", "candidate", "candidate|confirmed|needs_recheck|rejected|superseded|archived")
	fs.StringVar(&origin, "origin", "", "origin (user, test, agent, doc)")
	fs.StringVar(&refs, "refs", "", "comma-separated refs")
	fs.StringVar(&sourceHash, "source-hash", "", "source hash for freshness")
	fs.StringVar(&verified, "verified", "", "verification date (YYYY-MM-DD)")
	if err := fs.Parse(args[1:]); err != nil {
		return ExitInvalid
	}
	w, _, err := c.open()
	if err != nil {
		return c.fail(stdout, stderr, err)
	}
	if sub == "list" {
		entries, err := w.LoadKnowledge()
		if err != nil {
			return c.fail(stdout, stderr, err)
		}
		if c.jsonOut {
			writeJSON(stdout, map[string]any{"v": model.APIVersion, "entries": entries})
		} else {
			for _, e := range entries {
				fmt.Fprintf(stdout, "%s [%s/%s] %s (%s, freshness=%s)\n", e.ID, e.Kind, e.Status, e.Statement, e.Scope, e.Freshness)
			}
			if len(entries) == 0 {
				fmt.Fprintln(stdout, "no knowledge entries")
			}
		}
		return ExitOK
	}
	if sub == "add" {
		if strings.TrimSpace(statement) == "" || strings.TrimSpace(scope) == "" {
			return c.fail(stdout, stderr, model.NewError(model.ErrInvalid, "knowledge add requires --scope and --statement", "Pass scope and statement.", false, nil))
		}
		var refList []string
		for _, r := range strings.Split(refs, ",") {
			if t := strings.TrimSpace(r); t != "" {
				refList = append(refList, t)
			}
		}
		e := store.KnowledgeEntry{Statement: statement, Kind: kind, Status: status, Scope: scope, Origin: origin, Refs: refList, SourceHash: sourceHash, Verified: verified}
		added, err := w.AppendKnowledge(e)
		if err != nil {
			return c.fail(stdout, stderr, err)
		}
		res := map[string]any{"v": model.APIVersion, "ok": true, "added": added, "deduplicated": !added, "scope": scope}
		if c.jsonOut {
			writeJSON(stdout, res)
		} else if added {
			fmt.Fprintf(stdout, "added knowledge entry to scope %s\n", scope)
		} else {
			fmt.Fprintf(stdout, "duplicate statement in scope %s; existing entry preserved\n", scope)
		}
		return ExitOK
	}
	return c.fail(stdout, stderr, model.NewError(model.ErrInvalid, "unknown knowledge subcommand: "+sub, "Use add or list.", false, nil))
}

func (c *cli) cmdHooks(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		return c.fail(stdout, stderr, model.NewError(model.ErrInvalid, "hooks requires a subcommand: session-start, snapshot", "Use agentctx hooks session-start or hooks snapshot.", false, nil))
	}
	switch args[0] {
	case "session-start":
		msg := "Для продолжения или нетривиальной задачи вызови resume с целью. Проверь ограничения и расхождения. Через inspect добери только недостающие сведения. Выполни ближайший проверяемый шаг. Сохрани существенное изменение через checkpoint. Проверь критерии через verify и зафиксируй фактический итог. Если работа прервана, оставь конкретный следующий шаг. Для простой локальной правки без нужды в продолжении используй кратчайший безопасный путь."
		writeJSON(stdout, map[string]any{"injectSteps": []map[string]any{{"userMessage": msg}}})
		return ExitOK
	case "snapshot":
		w, err := store.Open(c.root)
		if err != nil {
			return c.fail(stdout, stderr, err)
		}
		tasks, terr := w.LoadTasks()
		if terr != nil || len(tasks) == 0 {
			writeJSON(stdout, map[string]any{"v": model.APIVersion, "ok": true, "skipped": true, "reason": "no task state to snapshot"})
			return ExitOK
		}
		_ = w.EnsureConfig()
		var list []map[string]any
		for _, t := range tasks {
			list = append(list, map[string]any{"task": t.ID, "rev": t.Rev, "status": t.Status, "next": t.Next, "checkpoint_hash": t.CheckpointHash, "hash": t.Hash})
		}
		path, serr := w.Snapshot("precompact", map[string]any{"v": model.APIVersion, "at": store.Now(), "reason": "pre-compaction technical snapshot", "tasks": list, "git": w.GitFacts()})
		if serr != nil {
			return c.fail(stdout, stderr, serr)
		}
		writeJSON(stdout, map[string]any{"v": model.APIVersion, "ok": true, "snapshot": path, "tasks": len(tasks)})
		return ExitOK
	default:
		return c.fail(stdout, stderr, model.NewError(model.ErrInvalid, "unknown hooks subcommand: "+args[0], "Use hooks session-start or hooks snapshot.", false, nil))
	}
}

// ensure bytes import used (for future admin helpers)
var _ = bytes.MinRead
