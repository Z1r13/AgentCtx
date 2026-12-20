package main

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/Z1r13/AgentCtx/internal/mcp"
	"github.com/Z1r13/AgentCtx/internal/model"
	"github.com/Z1r13/AgentCtx/internal/ops"
	"github.com/Z1r13/AgentCtx/internal/render"
	"github.com/Z1r13/AgentCtx/internal/store"
)

const Version = "1.0.0"

const (
	ExitOK         = 0
	ExitSystem     = 1
	ExitInvalid    = 2
	ExitConflict   = 3
	ExitPermission = 4
	ExitChecks     = 5
)

type cli struct {
	root    string
	roots   []string
	jsonOut bool
}

func main() {
	os.Exit(run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
}

func run(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	c := &cli{}
	var rest []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "--root" || a == "-C":
			if i+1 >= len(args) {
				fmt.Fprintln(stderr, "error: --root requires a directory")
				return ExitInvalid
			}
			c.roots = append(c.roots, args[i+1])
			c.root = args[i+1]
			i++
		case strings.HasPrefix(a, "--root="):
			c.root = strings.TrimPrefix(a, "--root=")
			c.roots = append(c.roots, c.root)
		case a == "--json":
			c.jsonOut = true
		default:
			rest = append(rest, a)
		}
	}
	if len(rest) == 0 || rest[0] == "--help" || rest[0] == "-h" || rest[0] == "help" {
		printUsage(stdout)
		return ExitOK
	}
	cmd := rest[0]
	cmdArgs := rest[1:]
	switch cmd {
	case "--version", "-v", "version":
		return c.version(stdout)
	case "resume":
		return c.cmdResume(cmdArgs, stdout, stderr)
	case "inspect":
		return c.cmdInspect(cmdArgs, stdout, stderr)
	case "checkpoint":
		return c.cmdCheckpoint(cmdArgs, stdin, stdout, stderr)
	case "verify":
		return c.cmdVerify(cmdArgs, stdin, stdout, stderr)
	case "mcp":
		return c.cmdMCP(cmdArgs, stdin, stdout, stderr)
	case "init":
		return c.cmdInit(cmdArgs, stdout, stderr)
	case "doctor":
		return c.cmdDoctor(cmdArgs, stdout, stderr)
	case "reindex":
		return c.cmdReindex(cmdArgs, stdout, stderr)
	case "export":
		return c.cmdExport(cmdArgs, stdout, stderr)
	case "restore":
		return c.cmdRestore(cmdArgs, stdin, stdout, stderr)
	case "cache":
		return c.cmdCache(cmdArgs, stdout, stderr)
	case "install", "update":
		return c.cmdInstall(cmdArgs, stdout, stderr)
	case "uninstall":
		return c.cmdUninstall(cmdArgs, stdout, stderr)
	case "validate":
		return c.cmdValidate(cmdArgs, stdout, stderr)
	case "knowledge":
		return c.cmdKnowledge(cmdArgs, stdout, stderr)
	case "bench":
		return c.cmdBench(cmdArgs, stdout, stderr)
	case "hooks":
		return c.cmdHooks(cmdArgs, stdout, stderr)
	default:
		fmt.Fprintf(stderr, "error: unknown command %q\n", cmd)
		printUsage(stderr)
		return ExitInvalid
	}
}

func printUsage(w io.Writer) {
	fmt.Fprintf(w, `agentctx %s — local project memory and task continuity for coding agents

Agent operations (same implementation as MCP tools):
  resume      [--goal G | --task ID] [--budget N]
  inspect     [--query Q] [--path P] [--symbol S] [--ref R] [--cursor C]
              [--limit N] [--max-lines N] [--offset N] [--full] [--budget N] [--kind K]
  checkpoint  --stdin | --data JSON
  verify      --stdin | --data JSON | --task ID --profile NAME [--criteria C1,C2]
  mcp         [--root DIR ...]

Administration:
  version | init [--dry-run] | doctor | reindex | export [--out FILE]
  restore (--file FILE | --stdin) [--dry-run] [--force]
  cache (status | clear | view) [--all]
  install|update --client opencode|codex|antigravity|mcp --profile DIR [--dry-run]
  uninstall --client ... --profile DIR [--dry-run]
  validate --client ... --path DIR
  knowledge add --scope S --statement TEXT [--kind K] [--status S] [--refs ...]
  bench [--json] | hooks session-start

Global flags: --root DIR  --json
`, Version)
}

func (c *cli) open() (*store.Workspace, *ops.Ops, error) {
	root := c.root
	if root == "" {
		root = os.Getenv("AGENTCTX_ROOT")
	}
	w, err := store.Open(root)
	if err != nil {
		return nil, nil, err
	}
	return w, ops.New(w), nil
}

func (c *cli) version(stdout io.Writer) int {
	if c.jsonOut {
		writeJSON(stdout, map[string]any{"v": model.APIVersion, "name": "agentctx", "version": Version, "api": model.APIVersion, "schema": model.SchemaVersion})
	} else {
		fmt.Fprintf(stdout, "agentctx %s (api v%d, schema %d)\n", Version, model.APIVersion, model.SchemaVersion)
	}
	return ExitOK
}

func exitForError(e *model.Error) int {
	switch e.Code {
	case model.ErrRevision, model.ErrStale, model.ErrAmbiguous, model.ErrIdempotency, model.ErrDependency, model.ErrCycle, model.ErrMissingDep, "MULTIPLE_ROOTS":
		return ExitConflict
	case model.ErrPermission:
		return ExitPermission
	case model.ErrCriteria, model.ErrLoop:
		return ExitChecks
	case model.ErrInternal:
		return ExitSystem
	default:
		return ExitInvalid
	}
}

func (c *cli) fail(stdout, stderr io.Writer, err error) int {
	e := model.AsError(err)
	if c.jsonOut {
		writeJSON(stdout, map[string]any{"v": model.APIVersion, "ok": false, "error": e})
	} else {
		fmt.Fprintf(stderr, "error [%s]: %s\n", e.Code, e.Reason)
		if e.Next != "" {
			fmt.Fprintf(stderr, "next: %s\n", e.Next)
		}
		if e.Retryable {
			fmt.Fprintln(stderr, "retryable: true")
		}
	}
	return exitForError(e)
}

func writeJSON(w io.Writer, v any) {
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(v)
}

func (c *cli) cmdResume(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("resume", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var req ops.ResumeRequest
	fs.StringVar(&req.Goal, "goal", "", "goal or continuation phrase")
	fs.StringVar(&req.Task, "task", "", "task ID")
	fs.IntVar(&req.Budget, "budget", 0, "response budget estimate (bytes/4)")
	fs.IntVar(&req.BaseRev, "base-rev", 0, "known base revision")
	if err := fs.Parse(args); err != nil {
		return ExitInvalid
	}
	if req.Goal == "" && fs.NArg() > 0 {
		req.Goal = strings.Join(fs.Args(), " ")
	}
	_, o, err := c.open()
	if err != nil {
		return c.fail(stdout, stderr, err)
	}
	r, err := o.Resume(req)
	if err != nil {
		return c.fail(stdout, stderr, err)
	}
	if c.jsonOut {
		writeJSON(stdout, r)
	} else {
		fmt.Fprint(stdout, render.ResumeText(r))
	}
	return ExitOK
}

func (c *cli) cmdInspect(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("inspect", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var req ops.InspectRequest
	fs.StringVar(&req.Query, "query", "", "text or symbol query")
	fs.StringVar(&req.Path, "path", "", "project-relative file path")
	fs.StringVar(&req.Symbol, "symbol", "", "symbol name")
	fs.StringVar(&req.Ref, "ref", "", "path#symbol or path:start-end")
	fs.StringVar(&req.Cursor, "cursor", "", "continuation cursor")
	fs.IntVar(&req.Limit, "limit", 5, "max items")
	fs.IntVar(&req.MaxLines, "max-lines", 0, "max lines per excerpt")
	fs.IntVar(&req.Offset, "offset", 0, "0-based line offset")
	fs.BoolVar(&req.Full, "full", false, "return file excerpt instead of outline")
	fs.IntVar(&req.Budget, "budget", 0, "response budget estimate (bytes/4)")
	fs.StringVar(&req.Kind, "kind", "", "code|knowledge|decision|all")
	if err := fs.Parse(args); err != nil {
		return ExitInvalid
	}
	if req.Query == "" && req.Path == "" && req.Symbol == "" && req.Ref == "" && req.Cursor == "" && fs.NArg() > 0 {
		req.Query = strings.Join(fs.Args(), " ")
	}
	_, o, err := c.open()
	if err != nil {
		return c.fail(stdout, stderr, err)
	}
	r, err := o.Inspect(req)
	if err != nil {
		return c.fail(stdout, stderr, err)
	}
	if c.jsonOut {
		writeJSON(stdout, r)
	} else {
		fmt.Fprint(stdout, render.InspectText(r))
	}
	return ExitOK
}

func readInput(stdin io.Reader, data string) ([]byte, error) {
	if data != "" {
		return []byte(data), nil
	}
	b, err := io.ReadAll(io.LimitReader(stdin, 4*1024*1024))
	if err != nil {
		return nil, err
	}
	if len(bytes.TrimSpace(b)) == 0 {
		return nil, model.NewError(model.ErrInvalid, "no JSON input on stdin", "Pass --stdin with a JSON body or --data JSON.", false, nil)
	}
	return b, nil
}

func strictDecode(data []byte, v any) error {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return model.NewError(model.ErrInvalid, "invalid JSON request: "+err.Error(), "Check the versioned request schema (v=1).", false, nil)
	}
	return nil
}

func (c *cli) cmdCheckpoint(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("checkpoint", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var useStdin bool
	var data string
	fs.BoolVar(&useStdin, "stdin", false, "read JSON request from stdin")
	fs.StringVar(&data, "data", "", "inline JSON request")
	if err := fs.Parse(args); err != nil {
		return ExitInvalid
	}
	if !useStdin && data == "" {
		return c.fail(stdout, stderr, model.NewError(model.ErrInvalid, "checkpoint requires --stdin or --data", "Pass a v1 JSON request such as {\"v\":1,\"op\":\"create\",...}.", false, nil))
	}
	raw, err := readInput(stdin, data)
	if err != nil {
		return c.fail(stdout, stderr, err)
	}
	var req ops.CheckpointRequest
	if err := strictDecode(raw, &req); err != nil {
		return c.fail(stdout, stderr, err)
	}
	_, o, err := c.open()
	if err != nil {
		return c.fail(stdout, stderr, err)
	}
	r, err := o.Checkpoint(req)
	if err != nil {
		return c.fail(stdout, stderr, err)
	}
	if c.jsonOut {
		writeJSON(stdout, r)
	} else {
		fmt.Fprint(stdout, render.CheckpointText(r))
	}
	return ExitOK
}

func (c *cli) cmdVerify(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("verify", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var useStdin bool
	var data, task, profile, criteria string
	var requestID string
	var confirmMut, forceRetry, allowFlaky bool
	fs.BoolVar(&useStdin, "stdin", false, "read JSON request from stdin")
	fs.StringVar(&data, "data", "", "inline JSON request")
	fs.StringVar(&task, "task", "", "task ID")
	fs.StringVar(&profile, "profile", "", "configured check profile name")
	fs.StringVar(&criteria, "criteria", "", "comma-separated criterion IDs")
	fs.StringVar(&requestID, "request-id", "", "idempotency key")
	fs.BoolVar(&confirmMut, "confirm-mutating", false, "allow a profile marked mutating")
	fs.BoolVar(&forceRetry, "force-retry", false, "retry after repeated failure or mutating recheck")
	fs.BoolVar(&allowFlaky, "allow-flaky", false, "deliberate flaky-test recheck")
	if err := fs.Parse(args); err != nil {
		return ExitInvalid
	}
	var req ops.VerifyRequest
	if useStdin || data != "" {
		raw, err := readInput(stdin, data)
		if err != nil {
			return c.fail(stdout, stderr, err)
		}
		if err := strictDecode(raw, &req); err != nil {
			return c.fail(stdout, stderr, err)
		}
	} else {
		if task == "" || profile == "" {
			return c.fail(stdout, stderr, model.NewError(model.ErrInvalid, "verify requires --stdin/--data or --task and --profile", "Pass a v1 JSON request or --task ID --profile NAME.", false, nil))
		}
		req = ops.VerifyRequest{V: model.APIVersion, Task: task, Profile: profile, RequestID: requestID, ConfirmMutating: confirmMut, ForceRetry: forceRetry, AllowFlaky: allowFlaky}
		if criteria != "" {
			for _, x := range strings.Split(criteria, ",") {
				if t := strings.TrimSpace(x); t != "" {
					req.Criteria = append(req.Criteria, t)
				}
			}
		}
	}
	_, o, err := c.open()
	if err != nil {
		return c.fail(stdout, stderr, err)
	}
	r, err := o.Verify(req)
	if err != nil {
		return c.fail(stdout, stderr, err)
	}
	if c.jsonOut {
		writeJSON(stdout, r)
	} else {
		fmt.Fprint(stdout, render.VerifyText(r))
	}
	if len(r.Failed) > 0 {
		return ExitChecks
	}
	for _, res := range r.Results {
		if res.Status == "failed" {
			return ExitChecks
		}
	}
	return ExitOK
}

func (c *cli) cmdMCP(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("mcp", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var roots multiFlag
	roots = append(roots, c.roots...)
	if len(roots) == 0 && c.root != "" {
		roots = append(roots, c.root)
	}
	if len(roots) == 0 {
		if env := os.Getenv("AGENTCTX_ROOT"); env != "" {
			roots = append(roots, env)
		}
	}
	fs.Var(&roots, "root", "workspace root (repeatable)")
	if err := fs.Parse(args); err != nil {
		return ExitInvalid
	}
	srv, err := mcp.NewServer(roots)
	if err != nil {
		fmt.Fprintln(stderr, "agentctx mcp: "+err.Error())
		return ExitSystem
	}
	if err := srv.Serve(stdin, stdout); err != nil {
		fmt.Fprintln(stderr, "agentctx mcp: "+err.Error())
		return ExitSystem
	}
	return ExitOK
}

type multiFlag []string

func (m *multiFlag) String() string { return strings.Join(*m, ",") }
func (m *multiFlag) Set(v string) error {
	*m = append(*m, v)
	return nil
}
