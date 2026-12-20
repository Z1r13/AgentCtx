package store

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/BurntSushi/toml"
	"github.com/Z1r13/AgentCtx/internal/model"
)

// Workspace is a trusted project root plus its readable .ai (or fallback)
// directory. It never resolves paths outside Root.
type Workspace struct {
	Root     string
	AIDir    string
	AIDirRel string
	Config   model.Config
	configOK bool
}

// Open resolves the workspace root and the AgentCtx directory.
func Open(root string) (*Workspace, error) {
	if strings.TrimSpace(root) == "" {
		wd, err := os.Getwd()
		if err != nil {
			return nil, err
		}
		root = wd
	}
	abs, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	abs = filepath.Clean(abs)
	st, err := os.Stat(abs)
	if err != nil || !st.IsDir() {
		return nil, model.NewError(model.ErrInvalid, "workspace root is not a directory: "+abs, "Pass --root with an existing project directory.", false, nil)
	}
	aiRel := ResolveAIDirName(abs)
	w := &Workspace{Root: abs, AIDir: filepath.Join(abs, aiRel), AIDirRel: aiRel}
	if err := w.loadConfig(); err != nil {
		return nil, err
	}
	return w, nil
}

// ResolveAIDirName keeps foreign .ai directories intact and uses the
// alternative path when .ai is a file or a non-empty directory that does not
// look like AgentCtx state (§6).
func ResolveAIDirName(root string) string {
	ai := filepath.Join(root, model.DefaultAIDir)
	st, err := os.Stat(ai)
	if err != nil {
		return model.DefaultAIDir
	}
	if !st.IsDir() {
		return model.AltAIDir
	}
	entries, err := os.ReadDir(ai)
	if err != nil {
		return model.AltAIDir
	}
	if len(entries) == 0 {
		return model.DefaultAIDir
	}
	for _, e := range entries {
		switch e.Name() {
		case "config.toml", "project.md", "tasks", "memory", "decisions", "research", "local":
			return model.DefaultAIDir
		}
	}
	return model.AltAIDir
}

func (w *Workspace) ConfigPath() string   { return filepath.Join(w.AIDir, "config.toml") }
func (w *Workspace) LocalDir() string     { return filepath.Join(w.AIDir, "local") }
func (w *Workspace) TasksDir() string     { return filepath.Join(w.AIDir, "tasks") }
func (w *Workspace) MemoryDir() string    { return filepath.Join(w.AIDir, "memory") }
func (w *Workspace) DecisionsDir() string { return filepath.Join(w.AIDir, "decisions") }
func (w *Workspace) ResearchDir() string  { return filepath.Join(w.AIDir, "research") }

func (w *Workspace) Rel(abs string) string {
	rel, err := filepath.Rel(w.Root, abs)
	if err != nil {
		return abs
	}
	return filepath.ToSlash(rel)
}

func (w *Workspace) loadConfig() error {
	data, err := os.ReadFile(w.ConfigPath())
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			w.Config = model.Config{Schema: model.SchemaVersion}
			return nil
		}
		return err
	}
	var cfg model.Config
	if _, err := toml.Decode(string(data), &cfg); err != nil {
		return model.NewError(model.ErrCorrupt, "config.toml cannot be parsed: "+err.Error(), "Fix .ai/config.toml; no files were modified.", false, map[string]any{"path": w.Rel(w.ConfigPath())})
	}
	if cfg.Schema == 0 {
		cfg.Schema = model.SchemaVersion
	}
	if cfg.Schema > model.SchemaVersion {
		return model.NewError(model.ErrFormat, fmt.Sprintf("config schema %d is newer than supported schema %d", cfg.Schema, model.SchemaVersion), "Update AgentCtx or migrate the config; existing files were not modified.", false, map[string]any{"path": w.Rel(w.ConfigPath()), "found": cfg.Schema, "supported": model.SchemaVersion})
	}
	w.Config = cfg
	w.configOK = true
	return nil
}

// EnsureConfig creates .ai/config.toml lazily and assigns a portable project
// ID. Existing human comments are preserved: the project_id line is inserted
// instead of re-encoding the file.
func (w *Workspace) EnsureConfig() error {
	if err := os.MkdirAll(w.AIDir, 0o755); err != nil {
		return err
	}
	data, err := os.ReadFile(w.ConfigPath())
	if errors.Is(err, fs.ErrNotExist) {
		id := NewProjectID()
		w.Config = model.Config{Schema: model.SchemaVersion, ProjectID: id}
		content := fmt.Sprintf("schema = %d\nproject_id = %q\n", model.SchemaVersion, id)
		if err := WriteFileAtomic(w.ConfigPath(), []byte(content), 0o644); err != nil {
			return err
		}
		w.configOK = true
		return nil
	}
	if err != nil {
		return err
	}
	if w.Config.ProjectID != "" {
		return nil
	}
	id := NewProjectID()
	lines := strings.Split(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n")
	insertAt := 0
	for i, l := range lines {
		t := strings.TrimSpace(l)
		if strings.HasPrefix(t, "schema") || strings.HasPrefix(t, "#") || t == "" {
			insertAt = i + 1
			continue
		}
		break
	}
	newLines := append([]string{}, lines[:insertAt]...)
	newLines = append(newLines, fmt.Sprintf("project_id = %q", id))
	newLines = append(newLines, lines[insertAt:]...)
	if err := WriteFileAtomic(w.ConfigPath(), []byte(strings.Join(newLines, "\n")), 0o644); err != nil {
		return err
	}
	w.Config.ProjectID = id
	w.configOK = true
	return nil
}

func NewProjectID() string { return "P-" + randomHex(8) }

func NewWorkspaceID() string { return "W-" + randomHex(8) }

func NewRequestID() string { return "R-" + randomHex(8) }

func randomHex(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		// crypto/rand failure is extremely rare; fall back to time-based value.
		return fmt.Sprintf("%x", time.Now().UnixNano())
	}
	return strings.ToUpper(hex.EncodeToString(b))
}

// EnsureLocal creates the git-ignored local directory and workspace binding.
func (w *Workspace) EnsureLocal() error {
	if err := os.MkdirAll(w.LocalDir(), 0o755); err != nil {
		return err
	}
	gi := filepath.Join(w.LocalDir(), ".gitignore")
	if _, err := os.Stat(gi); errors.Is(err, fs.ErrNotExist) {
		if err := os.WriteFile(gi, []byte("*\n"), 0o644); err != nil {
			return err
		}
	}
	wl := filepath.Join(w.LocalDir(), "workspace.json")
	if _, err := os.Stat(wl); errors.Is(err, fs.ErrNotExist) {
		loc := model.WorkspaceLocal{WorkspaceID: NewWorkspaceID(), Root: w.Root, ProjectID: w.Config.ProjectID, Updated: time.Now().UTC().Format(time.RFC3339)}
		b, _ := json.MarshalIndent(loc, "", "  ")
		if err := WriteFileAtomic(wl, append(b, '\n'), 0o644); err != nil {
			return err
		}
	}
	return nil
}

func (w *Workspace) WorkspaceID() string {
	b, err := os.ReadFile(filepath.Join(w.LocalDir(), "workspace.json"))
	if err != nil {
		return ""
	}
	var loc model.WorkspaceLocal
	if json.Unmarshal(b, &loc) != nil {
		return ""
	}
	return loc.WorkspaceID
}

// SafeJoin resolves a project-relative path and rejects absolute paths,
// traversal, symlinks and junctions escaping Root (§9).
func (w *Workspace) SafeJoin(rel string) (string, error) {
	if rel == "" {
		return w.Root, nil
	}
	rel = filepath.FromSlash(rel)
	if filepath.IsAbs(rel) || strings.HasPrefix(rel, "\\") {
		return "", model.NewError(model.ErrPermission, "absolute paths are not allowed: "+rel, "Use a project-relative path.", false, nil)
	}
	clean := filepath.Clean(rel)
	if clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
		return "", model.NewError(model.ErrPermission, "path escapes the workspace: "+rel, "Use a path inside the workspace.", false, nil)
	}
	abs := filepath.Join(w.Root, clean)
	if err := ensureWithin(w.Root, abs); err != nil {
		return "", err
	}
	// Resolve symlinks of the longest existing ancestor.
	existing := abs
	for {
		if _, err := os.Lstat(existing); err == nil {
			break
		}
		parent := filepath.Dir(existing)
		if parent == existing {
			break
		}
		existing = parent
	}
	if resolved, err := filepath.EvalSymlinks(existing); err == nil {
		if err := ensureWithin(w.Root, resolved); err != nil {
			return "", err
		}
		if existing != abs {
			rest, _ := filepath.Rel(existing, abs)
			resolvedAbs := filepath.Join(resolved, rest)
			if err := ensureWithin(w.Root, resolvedAbs); err != nil {
				return "", err
			}
		}
	}
	return abs, nil
}

func ensureWithin(root, target string) error {
	rr, err := filepath.Abs(root)
	if err != nil {
		return err
	}
	tt, err := filepath.Abs(target)
	if err != nil {
		return err
	}
	if r, err := filepath.EvalSymlinks(rr); err == nil {
		rr = r
	}
	rel, err := filepath.Rel(rr, tt)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return model.NewError(model.ErrPermission, "path resolves outside the workspace: "+target, "Use a path inside the workspace.", false, nil)
	}
	return nil
}

// WriteFileAtomic writes to a temporary file in the same directory, fsyncs
// and replaces the target atomically (§9, §12.6).
func WriteFileAtomic(path string, data []byte, mode os.FileMode) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".agentctx-tmp-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := func() {
		tmp.Close()
		os.Remove(tmpName)
	}
	if _, err := tmp.Write(data); err != nil {
		cleanup()
		return err
	}
	if err := tmp.Sync(); err != nil {
		cleanup()
		return err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmpName)
		return err
	}
	if err := os.Chmod(tmpName, mode); err != nil {
		// Best effort on platforms where chmod is limited.
	}
	if err := os.Rename(tmpName, path); err != nil {
		// Windows can reject replace while another process reads; retry briefly.
		time.Sleep(15 * time.Millisecond)
		if err2 := os.Rename(tmpName, path); err2 != nil {
			os.Remove(tmpName)
			return err2
		}
	}
	return nil
}

// HashBytes returns the full sha256 hex digest.
func HashBytes(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

// HashFile hashes a project-relative file.
func (w *Workspace) HashFile(rel string) (string, error) {
	abs, err := w.SafeJoin(rel)
	if err != nil {
		return "", err
	}
	b, err := os.ReadFile(abs)
	if err != nil {
		return "", err
	}
	return HashBytes(b), nil
}

// ExcludedDir reports directories that are never indexed or fingerprinted.
func ExcludedDir(name string) bool {
	switch name {
	case ".git", ".ai", ".agentctx", "node_modules", "vendor", "dist", "build", "bin", "obj", "target", ".next", ".cache", "coverage", "__pycache__", ".venv", "venv":
		return true
	}
	return false
}

// SecretFile reports files excluded from memory/index/telemetry by default (§9).
func SecretFile(name string) bool {
	lower := strings.ToLower(name)
	base := filepath.Base(lower)
	if base == ".env" || strings.HasPrefix(base, ".env.") || base == ".npmrc" || base == ".netrc" || base == ".git-credentials" || base == "credentials" || base == "credentials.json" || base == "id_rsa" || base == "id_ed25519" {
		return true
	}
	for _, ext := range []string{".pem", ".key", ".p12", ".pfx", ".jks", ".keystore", ".kdbx"} {
		if strings.HasSuffix(base, ext) {
			return true
		}
	}
	if strings.Contains(lower, "secret") && (strings.HasSuffix(base, ".json") || strings.HasSuffix(base, ".yaml") || strings.HasSuffix(base, ".yml") || strings.HasSuffix(base, ".toml") || strings.HasSuffix(base, ".txt")) {
		return true
	}
	return false
}

func isBinary(b []byte) bool {
	n := len(b)
	if n > 8192 {
		n = 8192
	}
	for _, c := range b[:n] {
		if c == 0 {
			return true
		}
	}
	return false
}

// ListFiles walks the workspace skipping excluded dirs and secrets.
func (w *Workspace) ListFiles() ([]string, error) {
	var out []string
	err := filepath.WalkDir(w.Root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		name := d.Name()
		if d.IsDir() {
			if path != w.Root && (ExcludedDir(name) || strings.HasPrefix(name, ".") && name != ".") {
				if name == ".github" || name == ".agents" || name == ".opencode" || name == ".codex" {
					return nil
				}
				return filepath.SkipDir
			}
			return nil
		}
		if SecretFile(name) {
			return nil
		}
		if !d.Type().IsRegular() {
			return nil
		}
		rel, err := filepath.Rel(w.Root, path)
		if err != nil {
			return nil
		}
		out = append(out, filepath.ToSlash(rel))
		return nil
	})
	sort.Strings(out)
	return out, err
}

// ScopeFingerprint hashes the relevant project files for a task. It returns
// the aggregate hash, per-file hashes and files that are absent (important for
// the "uncommitted edits missing on another computer" case, §12.6).
func (w *Workspace) ScopeFingerprint(scope []string, refs []string) (string, map[string]string, []string) {
	entries := map[string]bool{}
	missingSet := map[string]bool{}
	addPath := func(p string) {
		p = strings.TrimSpace(filepath.ToSlash(p))
		if p == "" || strings.HasPrefix(p, "/") || strings.Contains(p, "..") {
			return
		}
		if idx := strings.Index(p, "#"); idx >= 0 {
			p = p[:idx]
		}
		if idx := strings.Index(p, ":"); idx > 0 && !strings.Contains(p[:idx], "/") {
			p = p[:idx]
		}
		entries[p] = true
	}
	hasScope := false
	for _, s := range scope {
		if strings.TrimSpace(s) == "" {
			continue
		}
		hasScope = true
		addPath(s)
	}
	for _, r := range refs {
		addPath(r)
	}
	files := map[string]bool{}
	if !hasScope && len(entries) == 0 {
		if list, err := w.ListFiles(); err == nil {
			for _, f := range list {
				files[f] = true
			}
		}
	} else {
		for e := range entries {
			abs, err := w.SafeJoin(e)
			if err != nil {
				missingSet[e] = true
				continue
			}
			st, err := os.Stat(abs)
			if err != nil {
				missingSet[e] = true
				continue
			}
			if st.IsDir() {
				_ = filepath.WalkDir(abs, func(path string, d fs.DirEntry, err error) error {
					if err != nil {
						return nil
					}
					if d.IsDir() {
						if path != abs && (ExcludedDir(d.Name()) || strings.HasPrefix(d.Name(), ".") && d.Name() != ".github" && d.Name() != ".agents" && d.Name() != ".opencode" && d.Name() != ".codex") {
							return filepath.SkipDir
						}
						return nil
					}
					if !d.Type().IsRegular() || SecretFile(d.Name()) {
						return nil
					}
					rel, err := filepath.Rel(w.Root, path)
					if err == nil {
						files[filepath.ToSlash(rel)] = true
					}
					return nil
				})
			} else if st.Mode().IsRegular() {
				if !SecretFile(filepath.Base(e)) {
					files[filepath.ToSlash(e)] = true
				}
			}
		}
	}
	names := make([]string, 0, len(files)+len(missingSet))
	for f := range files {
		names = append(names, f)
	}
	for m := range missingSet {
		names = append(names, "missing:"+m)
	}
	sort.Strings(names)
	hashes := map[string]string{}
	var b strings.Builder
	for _, f := range names {
		if strings.HasPrefix(f, "missing:") {
			rel := strings.TrimPrefix(f, "missing:")
			hashes[rel] = "missing"
			missingSet[rel] = true
			b.WriteString(rel + "=missing\n")
			continue
		}
		abs, err := w.SafeJoin(f)
		if err != nil {
			continue
		}
		data, err := os.ReadFile(abs)
		if err != nil {
			hashes[f] = "missing"
			missingSet[f] = true
			b.WriteString(f + "=missing\n")
			continue
		}
		h := HashBytes(data)
		hashes[f] = h
		b.WriteString(f + "=" + h + "\n")
	}
	missing := make([]string, 0, len(missingSet))
	for m := range missingSet {
		missing = append(missing, m)
	}
	sort.Strings(missing)
	return HashBytes([]byte(b.String())), hashes, missing
}

// ReadBounded reads a project file up to max bytes.
func (w *Workspace) ReadBounded(rel string, max int) ([]byte, bool, error) {
	abs, err := w.SafeJoin(rel)
	if err != nil {
		return nil, false, err
	}
	st, err := os.Stat(abs)
	if err != nil {
		return nil, false, err
	}
	if st.IsDir() {
		return nil, false, model.NewError(model.ErrInvalid, "path is a directory: "+rel, "Pass a file path or use inspect --query.", false, nil)
	}
	if st.Size() > int64(max) {
		f, err := os.Open(abs)
		if err != nil {
			return nil, false, err
		}
		defer f.Close()
		buf := make([]byte, max)
		n, _ := f.Read(buf)
		return buf[:n], true, nil
	}
	b, err := os.ReadFile(abs)
	if err != nil {
		return nil, false, err
	}
	return b, false, nil
}

// IsBinary exposes the binary check for the indexer.
func IsBinary(b []byte) bool { return isBinary(b) }
