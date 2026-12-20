package store

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/Z1r13/AgentCtx/internal/model"
)

// Lock acquires a short-lived per-resource file lock (§9, §12.6). It returns a
// release function.
func (w *Workspace) Lock(name string) (func(), error) {
	if err := w.EnsureLocal(); err != nil {
		return nil, err
	}
	lockDir := filepath.Join(w.LocalDir(), "locks")
	if err := os.MkdirAll(lockDir, 0o755); err != nil {
		return nil, err
	}
	safe := regexp.MustCompile(`[^A-Za-z0-9._-]+`).ReplaceAllString(name, "_")
	path := filepath.Join(lockDir, safe+".lock")
	deadline := time.Now().Add(4 * time.Second)
	for {
		f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
		if err == nil {
			fmt.Fprintf(f, "%d %s\n", os.Getpid(), time.Now().UTC().Format(time.RFC3339Nano))
			f.Close()
			released := false
			return func() {
				if !released {
					released = true
					_ = os.Remove(path)
				}
			}, nil
		}
		if !errors.Is(err, fs.ErrExist) {
			return nil, err
		}
		// Stale lock recovery: a crashed process can leave the lock file.
		if st, serr := os.Stat(path); serr == nil && time.Since(st.ModTime()) > 30*time.Second {
			_ = os.Remove(path)
			continue
		}
		if time.Now().After(deadline) {
			return nil, model.NewError(model.ErrRevision, "task is locked by another AgentCtx process", "Retry the operation in a moment; no files were modified.", true, map[string]any{"lock": w.Rel(path)})
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func (w *Workspace) requestsPath() string { return filepath.Join(w.LocalDir(), "requests.json") }
func (w *Workspace) evidencePath() string { return filepath.Join(w.LocalDir(), "evidence.json") }

// LoadRequests reads the idempotency journal.
func (w *Workspace) LoadRequests() map[string]model.RequestRecord {
	out := map[string]model.RequestRecord{}
	b, err := os.ReadFile(w.requestsPath())
	if err != nil {
		return out
	}
	_ = json.Unmarshal(b, &out)
	if out == nil {
		out = map[string]model.RequestRecord{}
	}
	return out
}

func (w *Workspace) SaveRequests(reqs map[string]model.RequestRecord) error {
	if err := w.EnsureLocal(); err != nil {
		return err
	}
	b, err := json.MarshalIndent(reqs, "", "  ")
	if err != nil {
		return err
	}
	return WriteFileAtomic(w.requestsPath(), append(b, '\n'), 0o644)
}

// EvidenceStore is the local verification journal.
type EvidenceStore struct {
	Tasks map[string]map[string][]model.Evidence `json:"tasks"`
}

func (w *Workspace) LoadEvidence() *EvidenceStore {
	es := &EvidenceStore{Tasks: map[string]map[string][]model.Evidence{}}
	b, err := os.ReadFile(w.evidencePath())
	if err == nil {
		_ = json.Unmarshal(b, es)
		if es.Tasks == nil {
			es.Tasks = map[string]map[string][]model.Evidence{}
		}
	}
	return es
}

func (w *Workspace) SaveEvidence(es *EvidenceStore) error {
	if err := w.EnsureLocal(); err != nil {
		return err
	}
	b, err := json.MarshalIndent(es, "", "  ")
	if err != nil {
		return err
	}
	return WriteFileAtomic(w.evidencePath(), append(b, '\n'), 0o644)
}

func (es *EvidenceStore) Add(ev model.Evidence) {
	if es.Tasks == nil {
		es.Tasks = map[string]map[string][]model.Evidence{}
	}
	if es.Tasks[ev.Task] == nil {
		es.Tasks[ev.Task] = map[string][]model.Evidence{}
	}
	list := append(es.Tasks[ev.Task][ev.Criterion], ev)
	if len(list) > 20 {
		list = list[len(list)-20:]
	}
	es.Tasks[ev.Task][ev.Criterion] = list
}

func (es *EvidenceStore) Latest(task, criterion string) *model.Evidence {
	if es.Tasks == nil {
		return nil
	}
	list := es.Tasks[task][criterion]
	if len(list) == 0 {
		return nil
	}
	ev := list[len(list)-1]
	return &ev
}

// SaveLog writes a bounded redacted local log and returns its relative path.
func (w *Workspace) SaveLog(name string, data []byte, max int) (string, bool) {
	if err := w.EnsureLocal(); err != nil {
		return "", false
	}
	dir := filepath.Join(w.LocalDir(), "logs")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", false
	}
	truncated := false
	if len(data) > max {
		data = data[:max]
		truncated = true
	}
	data = []byte(Redact(string(data)))
	safe := regexp.MustCompile(`[^A-Za-z0-9._-]+`).ReplaceAllString(name, "_")
	path := filepath.Join(dir, safe+".log")
	if err := WriteFileAtomic(path, data, 0o644); err != nil {
		return "", truncated
	}
	return w.Rel(path), truncated
}

// Snapshot writes a small technical recovery point to .ai/local/snapshots.
func (w *Workspace) Snapshot(taskID string, data any) (string, error) {
	if err := w.EnsureLocal(); err != nil {
		return "", err
	}
	dir := filepath.Join(w.LocalDir(), "snapshots")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	b, err := json.MarshalIndent(data, "", "  ")
	if err != nil {
		return "", err
	}
	name := fmt.Sprintf("%s-%d.json", taskID, time.Now().UTC().UnixNano())
	path := filepath.Join(dir, name)
	if err := WriteFileAtomic(path, append(b, '\n'), 0o644); err != nil {
		return "", err
	}
	return w.Rel(path), nil
}

var secretPatterns = []*regexp.Regexp{
	regexp.MustCompile(`(?i)(password|passwd|secret|token|api[_-]?key|authorization)\s*[:=]\s*[^\s"']+`),
	regexp.MustCompile(`\b(sk-[A-Za-z0-9_-]{12,}|ghp_[A-Za-z0-9]{20,}|AKIA[0-9A-Z]{16}|xox[baprs]-[A-Za-z0-9-]{10,})\b`),
	regexp.MustCompile(`(?i)bearer\s+[A-Za-z0-9._-]{16,}`),
	regexp.MustCompile(`-----BEGIN [A-Z ]*PRIVATE KEY-----[\s\S]*?-----END [A-Z ]*PRIVATE KEY-----`),
}

// Redact removes secrets before storing or returning output (§8, §9).
func Redact(s string) string {
	for _, re := range secretPatterns {
		s = re.ReplaceAllStringFunc(s, func(m string) string {
			if strings.Contains(strings.ToLower(m), "password") || strings.Contains(strings.ToLower(m), "token") || strings.Contains(strings.ToLower(m), "secret") || strings.Contains(strings.ToLower(m), "key") || strings.Contains(strings.ToLower(m), "authorization") {
				if idx := strings.IndexAny(m, ":="); idx > 0 {
					return m[:idx+1] + " [REDACTED]"
				}
			}
			return "[REDACTED]"
		})
	}
	return s
}

// FingerprintJSON returns a stable fingerprint for request idempotency.
func FingerprintJSON(v any) string {
	b, _ := json.Marshal(v)
	return HashBytes(b)
}

// SortedKeys returns sorted map keys.
func SortedKeys[T any](m map[string]T) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
