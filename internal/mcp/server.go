// Package mcp implements a local stdio MCP server exposing exactly four
// AgentCtx operations (resume, inspect, checkpoint, verify). Protocol output
// goes to stdout only; diagnostics go to stderr (§11, §12.3).
package mcp

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"

	"github.com/Z1r13/AgentCtx/internal/model"
	"github.com/Z1r13/AgentCtx/internal/ops"
	"github.com/Z1r13/AgentCtx/internal/render"
	"github.com/Z1r13/AgentCtx/internal/store"
)

const ServerVersion = "1.0.0"

type Server struct {
	Workspaces []*store.Workspace
	Ops        []*ops.Ops
	Version    string
}

func NewServer(roots []string) (*Server, error) {
	if len(roots) == 0 {
		wd, err := os.Getwd()
		if err != nil {
			return nil, err
		}
		roots = []string{wd}
	}
	s := &Server{Version: ServerVersion}
	for _, r := range roots {
		w, err := store.Open(r)
		if err != nil {
			return nil, err
		}
		s.Workspaces = append(s.Workspaces, w)
		s.Ops = append(s.Ops, ops.New(w))
	}
	return s, nil
}

type rpcRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Data    any    `json:"data,omitempty"`
}

type rpcResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

// Serve runs the stdio loop until EOF or a fatal IO error.
func (s *Server) Serve(r io.Reader, w io.Writer) error {
	br := bufio.NewReaderSize(r, 64*1024)
	for {
		msg, err := readMessage(br)
		if err != nil {
			if err == io.EOF {
				return nil
			}
			return err
		}
		if len(bytes.TrimSpace(msg)) == 0 {
			continue
		}
		var req rpcRequest
		if err := json.Unmarshal(msg, &req); err != nil {
			resp := rpcResponse{JSONRPC: "2.0", ID: json.RawMessage("null"), Error: &rpcError{Code: -32700, Message: "parse error"}}
			writeMessage(w, resp)
			continue
		}
		// Notifications have no id.
		if len(req.ID) == 0 || string(req.ID) == "null" {
			// notifications/initialized, notifications/cancelled, etc.
			continue
		}
		resp := s.handle(req)
		if err := writeMessage(w, resp); err != nil {
			return err
		}
	}
}

func readMessage(br *bufio.Reader) ([]byte, error) {
	// Support both newline-delimited JSON (MCP stdio) and LSP-style
	// Content-Length framing for interoperability.
	for {
		line, err := br.ReadString('\n')
		if err != nil {
			if err == io.EOF && strings.TrimSpace(line) != "" {
				return []byte(strings.TrimSpace(line)), nil
			}
			return nil, err
		}
		trim := strings.TrimSpace(line)
		if trim == "" {
			continue
		}
		if strings.HasPrefix(strings.ToLower(trim), "content-length:") {
			n, perr := strconv.Atoi(strings.TrimSpace(trim[len("content-length:"):]))
			if perr != nil || n < 0 || n > 16*1024*1024 {
				return nil, fmt.Errorf("invalid Content-Length")
			}
			for {
				h, herr := br.ReadString('\n')
				if herr != nil {
					return nil, herr
				}
				if strings.TrimSpace(h) == "" {
					break
				}
			}
			buf := make([]byte, n)
			if _, rerr := io.ReadFull(br, buf); rerr != nil {
				return nil, rerr
			}
			return buf, nil
		}
		return []byte(trim), nil
	}
}

func writeMessage(w io.Writer, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	_, err = w.Write(append(b, '\n'))
	return err
}

func (s *Server) handle(req rpcRequest) rpcResponse {
	resp := rpcResponse{JSONRPC: "2.0", ID: req.ID}
	switch req.Method {
	case "initialize":
		var p struct {
			ProtocolVersion string `json:"protocolVersion"`
		}
		_ = json.Unmarshal(req.Params, &p)
		ver := p.ProtocolVersion
		if ver == "" {
			ver = "2024-11-05"
		}
		resp.Result = map[string]any{
			"protocolVersion": ver,
			"capabilities":    map[string]any{"tools": map[string]any{"listChanged": false}},
			"serverInfo":      map[string]any{"name": "agentctx", "version": s.Version},
			"instructions":    "Project memory and task continuity. Call resume with the goal for continuation or nontrivial work; use inspect for missing code/knowledge, checkpoint to save progress, verify to record criterion evidence.",
		}
	case "ping":
		resp.Result = map[string]any{}
	case "tools/list":
		resp.Result = map[string]any{"tools": Tools()}
	case "tools/call":
		resp.Result = s.handleToolCall(req.Params)
	case "resources/list":
		resp.Result = map[string]any{"resources": []any{}}
	case "prompts/list":
		resp.Result = map[string]any{"prompts": []any{}}
	default:
		resp.Error = &rpcError{Code: -32601, Message: "method not found: " + req.Method}
	}
	return resp
}

func (s *Server) handleToolCall(params json.RawMessage) any {
	var p struct {
		Name      string          `json:"name"`
		Arguments json.RawMessage `json:"arguments"`
	}
	if err := json.Unmarshal(params, &p); err != nil {
		return toolError(model.NewError(model.ErrInvalid, "invalid tools/call params", "Pass name and arguments object.", false, nil))
	}
	if len(s.Ops) > 1 {
		var choices []map[string]any
		for _, w := range s.Workspaces {
			choices = append(choices, map[string]any{"root": w.Root, "ai_dir": w.AIDirRel})
		}
		return toolError(model.NewError("MULTIPLE_ROOTS", "several workspace roots are bound to this MCP server", "Launch one MCP server per workspace root; roots are never mixed or expanded by model arguments.", false, map[string]any{"choices": choices}))
	}
	if len(s.Ops) == 0 {
		return toolError(model.NewError(model.ErrInternal, "no workspace bound", "Launch the MCP server with --root.", false, nil))
	}
	o := s.Ops[0]
	args := p.Arguments
	if len(args) == 0 || string(args) == "null" {
		args = []byte("{}")
	}
	var result any
	var err error
	var text string
	switch p.Name {
	case "resume":
		var req ops.ResumeRequest
		if err = strictDecode(args, &req); err != nil {
			return toolError(model.NewError(model.ErrInvalid, "invalid resume arguments: "+err.Error(), "Check the resume input schema.", false, nil))
		}
		var r *ops.ResumeResponse
		r, err = o.Resume(req)
		if err == nil {
			result = r
			text = render.ResumeText(r)
		}
	case "inspect":
		var req ops.InspectRequest
		if err = strictDecode(args, &req); err != nil {
			return toolError(model.NewError(model.ErrInvalid, "invalid inspect arguments: "+err.Error(), "Check the inspect input schema.", false, nil))
		}
		var r *ops.InspectResponse
		r, err = o.Inspect(req)
		if err == nil {
			result = r
			text = render.InspectText(r)
		}
	case "checkpoint":
		var req ops.CheckpointRequest
		if err = strictDecode(args, &req); err != nil {
			return toolError(model.NewError(model.ErrInvalid, "invalid checkpoint arguments: "+err.Error(), "Check the checkpoint input schema.", false, nil))
		}
		var r *ops.CheckpointResponse
		r, err = o.Checkpoint(req)
		if err == nil {
			result = r
			text = render.CheckpointText(r)
		}
	case "verify":
		var req ops.VerifyRequest
		if err = strictDecode(args, &req); err != nil {
			return toolError(model.NewError(model.ErrInvalid, "invalid verify arguments: "+err.Error(), "Check the verify input schema.", false, nil))
		}
		var r *ops.VerifyResponse
		r, err = o.Verify(req)
		if err == nil {
			result = r
			text = render.VerifyText(r)
		}
	default:
		return toolError(model.NewError(model.ErrUnsupported, "unknown tool: "+p.Name, "Use resume, inspect, checkpoint or verify.", false, nil))
	}
	if err != nil {
		return toolError(err)
	}
	return map[string]any{
		"content":           []map[string]any{{"type": "text", "text": text}},
		"structuredContent": result,
		"isError":           false,
	}
}

func strictDecode(data []byte, v any) error {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return err
	}
	return nil
}

func toolError(err error) map[string]any {
	e := model.AsError(err)
	obj := map[string]any{"v": model.APIVersion, "ok": false, "error": e}
	return map[string]any{
		"content":           []map[string]any{{"type": "text", "text": "ERROR " + e.Code + ": " + e.Reason + "\nnext: " + e.Next}},
		"structuredContent": obj,
		"isError":           true,
	}
}

// Tools returns the four versioned MCP tool definitions with JSON schemas.
func Tools() []map[string]any {
	criterion := map[string]any{
		"type":                 "object",
		"properties":           map[string]any{"id": map[string]any{"type": "string"}, "text": map[string]any{"type": "string"}, "done": map[string]any{"type": "boolean"}},
		"required":             []string{"text"},
		"additionalProperties": false,
	}
	return []map[string]any{
		{
			"name":        "resume",
			"description": "Restore task context: goal, constraints, confirmed progress, drift since checkpoint, unverified criteria, next step and refs. Read-only; returns state=new when no task matches. Pass goal for continuation or task ID for a specific task.",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"v":        map[string]any{"type": "integer", "const": 1},
					"goal":     map[string]any{"type": "string"},
					"task":     map[string]any{"type": "string"},
					"budget":   map[string]any{"type": "integer", "minimum": 1},
					"base_rev": map[string]any{"type": "integer"},
				},
				"additionalProperties": false,
			},
		},
		{
			"name":        "inspect",
			"description": "Read-only lookup of code, symbols, knowledge, decisions and tests with provenance, hashes and line ranges. Use query, path, symbol, ref (path#symbol or path:start-end) or cursor for the next chunk.",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"v":         map[string]any{"type": "integer", "const": 1},
					"query":     map[string]any{"type": "string"},
					"path":      map[string]any{"type": "string"},
					"symbol":    map[string]any{"type": "string"},
					"ref":       map[string]any{"type": "string"},
					"cursor":    map[string]any{"type": "string"},
					"offset":    map[string]any{"type": "integer", "minimum": 0},
					"max_lines": map[string]any{"type": "integer", "minimum": 1, "maximum": 400},
					"full":      map[string]any{"type": "boolean"},
					"limit":     map[string]any{"type": "integer", "minimum": 1, "maximum": 50},
					"budget":    map[string]any{"type": "integer", "minimum": 1},
					"kind":      map[string]any{"type": "string", "enum": []string{"code", "knowledge", "decision", "all"}},
				},
				"additionalProperties": false,
			},
		},
		{
			"name":        "checkpoint",
			"description": "Create or update task state idempotently (request_id), check revision conflicts, validate transitions/dependencies and close only with fresh verified criteria. Pass expected_rev/if_match for updates. Fields omitted on update stay unchanged.",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"v":            map[string]any{"type": "integer", "const": 1},
					"op":           map[string]any{"type": "string", "enum": []string{"create", "update", "close", "reopen", "cancel"}},
					"request_id":   map[string]any{"type": "string"},
					"task":         map[string]any{"type": "string"},
					"expected_rev": map[string]any{"type": "integer", "minimum": 1},
					"if_match":     map[string]any{"type": "string"},
					"goal":         map[string]any{"type": "string"},
					"constraints":  map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
					"acceptance":   map[string]any{"type": "array", "items": criterion},
					"scope":        map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
					"depends_on":   map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
					"refs":         map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
					"next":         map[string]any{"type": "string"},
					"state":        map[string]any{"type": "string"},
					"status":       map[string]any{"type": "string", "enum": model.Statuses},
					"checks":       map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
				},
				"required":             []string{"op"},
				"additionalProperties": false,
			},
		},
		{
			"name":        "verify",
			"description": "Run configured check profiles (no arbitrary shell) or record manual/agent-reported results, bind evidence to the current code state, detect stale evidence and repeated failures. Completion requires fresh passed evidence for every criterion.",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"v":          map[string]any{"type": "integer", "const": 1},
					"task":       map[string]any{"type": "string"},
					"request_id": map[string]any{"type": "string"},
					"profile":    map[string]any{"type": "string"},
					"criteria":   map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
					"checks": map[string]any{
						"type": "array",
						"items": map[string]any{
							"type": "object",
							"properties": map[string]any{
								"id":          map[string]any{"type": "string"},
								"profile":     map[string]any{"type": "string"},
								"criteria":    map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
								"kind":        map[string]any{"type": "string", "enum": []string{"profile", "manual", "result"}},
								"status":      map[string]any{"type": "string", "enum": []string{"passed", "failed", "not_run", "unavailable"}},
								"method":      map[string]any{"type": "string"},
								"source":      map[string]any{"type": "string"},
								"limitations": map[string]any{"type": "string"},
								"evidence":    map[string]any{"type": "string"},
							},
							"additionalProperties": false,
						},
					},
					"confirm_mutating": map[string]any{"type": "boolean"},
					"force_retry":      map[string]any{"type": "boolean"},
					"allow_flaky":      map[string]any{"type": "boolean"},
				},
				"required":             []string{"task"},
				"additionalProperties": false,
			},
		},
	}
}
