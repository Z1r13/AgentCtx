package store

import (
	"bytes"
	"os/exec"
	"strings"
	"time"
)

type GitEntry struct {
	Path      string `json:"path"`
	Code      string `json:"code"`
	Staged    bool   `json:"staged"`
	Worktree  bool   `json:"worktree"`
	Untracked bool   `json:"untracked"`
	Conflict  bool   `json:"conflict"`
	Renamed   bool   `json:"renamed,omitempty"`
}

type GitInfo struct {
	Available bool       `json:"available"`
	TopLevel  string     `json:"top_level,omitempty"`
	Head      string     `json:"head,omitempty"`
	Branch    string     `json:"branch,omitempty"`
	Detached  bool       `json:"detached"`
	Merging   bool       `json:"merging"`
	Entries   []GitEntry `json:"entries,omitempty"`
	Dirty     bool       `json:"dirty"`
	Error     string     `json:"error,omitempty"`
}

func gitRun(root string, args ...string) (string, error) {
	cmd := exec.Command("git", append([]string{"-C", root}, args...)...)
	cmd.Env = append(cmd.Environ(), "GIT_OPTIONAL_LOCKS=0")
	var out, errb bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &errb
	if err := cmd.Run(); err != nil {
		return "", err
	}
	return out.String(), nil
}

// GitFacts collects read-only git state. A missing git binary or a
// non-repository workspace is not an error (§3, §7).
func (w *Workspace) GitFacts() GitInfo {
	info := GitInfo{}
	top, err := gitRun(w.Root, "rev-parse", "--show-toplevel")
	if err != nil {
		info.Error = "not a git work tree or git is unavailable"
		return info
	}
	info.Available = true
	info.TopLevel = strings.TrimSpace(top)
	if head, err := gitRun(w.Root, "rev-parse", "--short", "HEAD"); err == nil {
		info.Head = strings.TrimSpace(head)
	}
	if br, err := gitRun(w.Root, "symbolic-ref", "--short", "HEAD"); err == nil {
		info.Branch = strings.TrimSpace(br)
	} else {
		info.Detached = true
	}
	if gitDir, err := gitRun(w.Root, "rev-parse", "--git-dir"); err == nil {
		gd := strings.TrimSpace(gitDir)
		if _, err := gitRun(w.Root, "rev-parse", "--verify", "MERGE_HEAD"); err == nil {
			info.Merging = true
		}
		_ = gd
	}
	status, err := gitRun(w.Root, "status", "--porcelain=v1", "-z", "--untracked-files=all")
	if err == nil {
		info.Entries = parsePorcelainZ(status)
		info.Dirty = len(info.Entries) > 0
	}
	return info
}

func parsePorcelainZ(s string) []GitEntry {
	parts := strings.Split(s, "\x00")
	var out []GitEntry
	for i := 0; i < len(parts); i++ {
		p := parts[i]
		if len(p) < 4 {
			continue
		}
		x, y := p[0], p[1]
		path := p[3:]
		e := GitEntry{Path: path, Code: string([]byte{x, y})}
		e.Staged = x != ' ' && x != '?'
		e.Worktree = y != ' ' && y != '?'
		e.Untracked = x == '?' && y == '?'
		e.Conflict = strings.ContainsAny(string([]byte{x, y}), "U") || (x == 'A' && y == 'A') || (x == 'D' && y == 'D')
		if x == 'R' || x == 'C' || y == 'R' || y == 'C' {
			e.Renamed = true
			if i+1 < len(parts) {
				i++
				e.Path = parts[i]
			}
		}
		out = append(out, e)
	}
	return out
}

// FileStatus classifies a relative path using git status when available and
// otherwise returns "" (unknown/not git).
func (g GitInfo) FileStatus(rel string) string {
	for _, e := range g.Entries {
		if e.Path == rel || strings.HasPrefix(rel, strings.TrimSuffix(e.Path, "/")+"/") {
			if e.Untracked {
				return "untracked"
			}
			if e.Conflict {
				return "conflict"
			}
			if e.Staged && e.Worktree {
				return "staged+worktree"
			}
			if e.Staged {
				return "staged"
			}
			return "worktree"
		}
	}
	return ""
}

// Now returns the current UTC timestamp; isolated for deterministic tests.
func Now() string { return time.Now().UTC().Format(time.RFC3339Nano) }
