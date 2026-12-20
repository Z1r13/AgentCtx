// Package render formats compact model-oriented text from operation results.
package render

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/Z1r13/AgentCtx/internal/ops"
)

func ResumeText(r *ops.ResumeResponse) string {
	if r == nil {
		return ""
	}
	var b strings.Builder
	if r.State == "new" {
		fmt.Fprintf(&b, "new: %s\n", r.Guidance)
		if r.Goal != "" {
			fmt.Fprintf(&b, "goal: %s\n", r.Goal)
		}
		return b.String()
	}
	fmt.Fprintf(&b, "%s rev=%d [%s] %s\n", r.Task, r.Rev, r.Status, r.Goal)
	if len(r.Constraints) > 0 {
		b.WriteString("constraints:\n")
		for _, c := range r.Constraints {
			b.WriteString("  - " + c + "\n")
		}
	}
	if len(r.Done) > 0 {
		b.WriteString("done:\n")
		for _, d := range r.Done {
			b.WriteString("  - " + d + "\n")
		}
	}
	if len(r.ChangedSinceCheckpoint) > 0 {
		b.WriteString("changed_since_checkpoint:\n")
		for _, c := range r.ChangedSinceCheckpoint {
			b.WriteString("  - " + c + "\n")
		}
	}
	if len(r.Missing) > 0 {
		b.WriteString("missing:\n")
		for _, m := range r.Missing {
			b.WriteString("  - " + m + "\n")
		}
	}
	if len(r.Unverified) > 0 {
		b.WriteString("unverified:\n")
		for _, u := range r.Unverified {
			b.WriteString("  - " + u + "\n")
		}
	}
	if len(r.Blockers) > 0 {
		b.WriteString("blockers:\n")
		for _, x := range r.Blockers {
			b.WriteString("  - " + x + "\n")
		}
	}
	if r.Next != "" {
		b.WriteString("next: " + r.Next + "\n")
	}
	if len(r.Refs) > 0 {
		b.WriteString("refs: " + strings.Join(r.Refs, ", ") + "\n")
	}
	if r.Note != "" {
		b.WriteString("note: " + r.Note + "\n")
	}
	if r.Truncated {
		b.WriteString("truncated: true (narrow with inspect or raise budget)\n")
	}
	return b.String()
}

func InspectText(r *ops.InspectResponse) string {
	if r == nil {
		return ""
	}
	var b strings.Builder
	for _, it := range r.Items {
		fmt.Fprintf(&b, "[%s] %s", it.Kind, it.Ref)
		if it.Reason != "" {
			fmt.Fprintf(&b, " — %s", it.Reason)
		}
		if it.Hash != "" {
			fmt.Fprintf(&b, " (hash %s)", shortHash(it.Hash))
		}
		if it.Stale {
			b.WriteString(" [STALE]")
		}
		b.WriteString("\n")
		if len(it.Symbols) > 0 {
			for _, s := range it.Symbols {
				fmt.Fprintf(&b, "  %s %s:%d-%d\n", s.Kind, s.Name, s.Line, s.EndLine)
			}
		}
		if it.Snippet != "" {
			b.WriteString(it.Snippet + "\n")
		}
	}
	if r.Truncated {
		b.WriteString("truncated: true")
		if r.Cursor != "" {
			b.WriteString("; continue with cursor " + r.Cursor)
		}
		if r.Next != "" {
			b.WriteString("; " + r.Next)
		}
		b.WriteString("\n")
	}
	if len(r.Items) == 0 {
		b.WriteString("no matches\n")
	}
	return b.String()
}

func CheckpointText(r *ops.CheckpointResponse) string {
	if r == nil {
		return ""
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%s rev=%d [%s] card=%s\n", r.Task, r.Rev, r.Status, r.Card)
	if r.Hash != "" {
		fmt.Fprintf(&b, "hash=%s checkpoint_hash=%s\n", shortHash(r.Hash), shortHash(r.CheckpointHash))
	}
	if r.IdempotentReplay {
		b.WriteString("idempotent_replay=true\n")
	}
	if len(r.Remaining) > 0 {
		b.WriteString("remaining:\n")
		for _, x := range r.Remaining {
			b.WriteString("  - " + x + "\n")
		}
	}
	if len(r.Unverified) > 0 {
		b.WriteString("unverified:\n")
		for _, x := range r.Unverified {
			b.WriteString("  - " + x + "\n")
		}
	}
	if r.NextStep != "" {
		b.WriteString("next: " + r.NextStep + "\n")
	}
	return b.String()
}

func VerifyText(r *ops.VerifyResponse) string {
	if r == nil {
		return ""
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%s rev=%d [%s] ready_to_close=%v\n", r.Task, r.Rev, r.Status, r.ReadyToClose)
	for _, res := range r.Results {
		fmt.Fprintf(&b, "check %s (%s): %s", res.ID, res.Kind, res.Status)
		if res.ExitCode != nil {
			fmt.Fprintf(&b, " exit=%d", *res.ExitCode)
		}
		if res.CoreVerified {
			b.WriteString(" core_verified=true")
		} else {
			b.WriteString(" core_verified=false (agent-reported)")
		}
		b.WriteString("\n")
		if res.Summary != "" {
			b.WriteString("  " + strings.ReplaceAll(res.Summary, "\n", "\n  ") + "\n")
		}
	}
	for _, c := range r.Criteria {
		fmt.Fprintf(&b, "criterion %s: %s — %s\n", c.ID, c.Status, c.Text)
	}
	if len(r.Remaining) > 0 {
		b.WriteString("remaining:\n")
		for _, x := range r.Remaining {
			b.WriteString("  - " + x + "\n")
		}
	}
	return b.String()
}

func shortHash(h string) string {
	if len(h) > 12 {
		return h[:12]
	}
	return h
}

// JSONCompact marshals without indentation for protocol/CLI automation.
func JSONCompact(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}
