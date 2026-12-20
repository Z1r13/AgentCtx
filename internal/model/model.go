// Package model contains the versioned domain types shared by all AgentCtx
// transports and adapters.
package model

const (
	APIVersion     = 1
	SchemaVersion  = 1
	FormatVersion  = 1
	DefaultAIDir   = ".ai"
	AltAIDir       = ".agentctx"
	TaskIDPrefix   = "T-"
	ErrAmbiguous   = "AMBIGUOUS_TASK"
	ErrRevision    = "REVISION_CONFLICT"
	ErrStale       = "STALE_SOURCE"
	ErrBudget      = "BUDGET_TOO_SMALL"
	ErrPermission  = "PERMISSION_DENIED"
	ErrUnsupported = "UNSUPPORTED"
	ErrNotFound    = "TASK_NOT_FOUND"
	ErrInvalid     = "INVALID_REQUEST"
	ErrIdempotency = "IDEMPOTENCY_CONFLICT"
	ErrCriteria    = "CRITERIA_UNVERIFIED"
	ErrDependency  = "DEPENDENCY_UNSATISFIED"
	ErrCycle       = "DEPENDENCY_CYCLE"
	ErrMissingDep  = "DEPENDENCY_MISSING"
	ErrFormat      = "FORMAT_UNSUPPORTED"
	ErrCorrupt     = "DOCUMENT_CORRUPT"
	ErrLoop        = "REPEATED_FAILURE"
	ErrTransition  = "INVALID_TRANSITION"
	ErrInternal    = "INTERNAL_ERROR"
)

// Error is the stable machine-readable error contract. Every operation
// returns this shape on failure.
type Error struct {
	Code      string `json:"code"`
	Reason    string `json:"reason"`
	Next      string `json:"next,omitempty"`
	Retryable bool   `json:"retryable"`
	Details   any    `json:"details,omitempty"`
}

func (e *Error) Error() string { return e.Code + ": " + e.Reason }

func NewError(code, reason, next string, retryable bool, details any) *Error {
	return &Error{Code: code, Reason: reason, Next: next, Retryable: retryable, Details: details}
}

// AsError unwraps an error to the stable contract.
func AsError(err error) *Error {
	if err == nil {
		return nil
	}
	if e, ok := err.(*Error); ok {
		return e
	}
	return NewError(ErrInternal, err.Error(), "Check the local state with `agentctx doctor`.", false, nil)
}

type Criterion struct {
	ID   string `json:"id"`
	Text string `json:"text"`
	Done bool   `json:"done,omitempty"`
}

type Section struct {
	Title string
	Body  string
}

type Task struct {
	Schema         int
	ID             string
	Rev            int
	Status         string
	Scope          []string
	DependsOn      []string
	Goal           string
	Constraints    []string
	Acceptance     []Criterion
	State          string
	Next           string
	Checks         []string
	Refs           []string
	CheckpointHash string
	Sections       []Section
	Path           string
	Hash           string
	ExtraFM        map[string]any
	LastRequest    string
	LastFp         string
}

var Statuses = []string{"backlog", "ready", "active", "blocked", "paused", "verification", "done", "cancelled"}

// AllowedTransitions defines the task state machine (§6).
var AllowedTransitions = map[string][]string{
	"backlog":      {"ready", "cancelled"},
	"ready":        {"active", "blocked", "paused", "cancelled"},
	"active":       {"paused", "blocked", "verification", "done", "cancelled"},
	"blocked":      {"active", "paused", "cancelled"},
	"paused":       {"active", "cancelled"},
	"verification": {"active", "done", "blocked", "cancelled"},
	"done":         {"active", "ready"},
	"cancelled":    {"backlog", "ready", "active"},
}

func ValidStatus(s string) bool {
	for _, v := range Statuses {
		if v == s {
			return true
		}
	}
	return false
}

func CanTransition(from, to string) bool {
	if from == to {
		return true
	}
	for _, v := range AllowedTransitions[from] {
		if v == to {
			return true
		}
	}
	return false
}

// ActiveStatuses are returned by resume; done/cancelled are excluded from the
// normal startup context.
func ActiveStatus(s string) bool {
	return s != "done" && s != "cancelled"
}

type CheckProfile struct {
	Command     string   `toml:"command" json:"command"`
	Args        []string `toml:"args" json:"args,omitempty"`
	Cwd         string   `toml:"cwd,omitempty" json:"cwd,omitempty"`
	TimeoutSec  int      `toml:"timeout_sec,omitempty" json:"timeout_sec,omitempty"`
	Mutating    bool     `toml:"mutating,omitempty" json:"mutating,omitempty"`
	Description string   `toml:"description,omitempty" json:"description,omitempty"`
}

type Config struct {
	Schema    int                     `toml:"schema"`
	ProjectID string                  `toml:"project_id,omitempty"`
	Checks    map[string]CheckProfile `toml:"checks,omitempty"`
}

type Evidence struct {
	Task         string            `json:"task"`
	Criterion    string            `json:"criterion"`
	RequestID    string            `json:"request_id,omitempty"`
	Status       string            `json:"status"` // passed|failed|not_run|stale|unavailable
	CoreVerified bool              `json:"core_verified"`
	CheckID      string            `json:"check_id,omitempty"`
	Profile      string            `json:"profile,omitempty"`
	Command      string            `json:"command,omitempty"`
	Args         []string          `json:"args,omitempty"`
	ExitCode     *int              `json:"exit_code,omitempty"`
	TimedOut     bool              `json:"timed_out,omitempty"`
	Method       string            `json:"method,omitempty"`
	Source       string            `json:"source,omitempty"`
	Limitations  string            `json:"limitations,omitempty"`
	At           string            `json:"at"`
	ScopeHash    string            `json:"scope_hash"`
	FileHashes   map[string]string `json:"file_hashes,omitempty"`
	Summary      string            `json:"summary,omitempty"`
	Truncated    bool              `json:"truncated,omitempty"`
}

type RequestRecord struct {
	Fingerprint string `json:"fingerprint"`
	Response    any    `json:"response"`
}

type WorkspaceLocal struct {
	WorkspaceID string `json:"workspace_id"`
	Root        string `json:"root"`
	ProjectID   string `json:"project_id,omitempty"`
	Updated     string `json:"updated"`
}

func Errorf(code, reason, next string, retryable bool, details any) *Error {
	return NewError(code, reason, next, retryable, details)
}
