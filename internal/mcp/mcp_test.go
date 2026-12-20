package mcp

import (
	"bufio"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func copyFixture(t *testing.T) string {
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

type rpcClient struct {
	t      *testing.T
	enc    *json.Encoder
	reader *bufio.Reader
	w      io.WriteCloser
	nextID int
}

func startClient(t *testing.T, roots ...string) (*rpcClient, func()) {
	t.Helper()
	srv, err := NewServer(roots)
	if err != nil {
		t.Fatal(err)
	}
	c2sR, c2sW := io.Pipe()
	s2cR, s2cW := io.Pipe()
	done := make(chan struct{})
	go func() {
		_ = srv.Serve(c2sR, s2cW)
		s2cW.Close()
		close(done)
	}()
	c := &rpcClient{t: t, enc: json.NewEncoder(c2sW), reader: bufio.NewReaderSize(s2cR, 1024*1024), w: c2sW}
	cleanup := func() {
		c2sW.Close()
		s2cR.Close()
		select {
		case <-done:
		case <-time.After(2 * time.Second):
		}
	}
	return c, cleanup
}

func (c *rpcClient) request(method string, params any) map[string]any {
	c.t.Helper()
	c.nextID++
	req := map[string]any{"jsonrpc": "2.0", "id": c.nextID, "method": method}
	if params != nil {
		req["params"] = params
	}
	if err := c.enc.Encode(req); err != nil {
		c.t.Fatalf("encode %s: %v", method, err)
	}
	line, err := c.reader.ReadBytes('\n')
	if err != nil {
		c.t.Fatalf("read response %s: %v", method, err)
	}
	var resp map[string]any
	if err := json.Unmarshal(line, &resp); err != nil {
		c.t.Fatalf("decode %s: %v (%s)", method, err, string(line))
	}
	return resp
}

func (c *rpcClient) notify(method string, params any) {
	c.t.Helper()
	req := map[string]any{"jsonrpc": "2.0", "method": method}
	if params != nil {
		req["params"] = params
	}
	if err := c.enc.Encode(req); err != nil {
		c.t.Fatalf("notify: %v", err)
	}
}

func (c *rpcClient) callTool(name string, args map[string]any) map[string]any {
	c.t.Helper()
	resp := c.request("tools/call", map[string]any{"name": name, "arguments": args})
	if e, ok := resp["error"]; ok {
		c.t.Fatalf("protocol error calling %s: %v", name, e)
	}
	result, ok := resp["result"].(map[string]any)
	if !ok {
		c.t.Fatalf("bad tool result: %v", resp)
	}
	return result
}

func structured(t *testing.T, result map[string]any) map[string]any {
	t.Helper()
	sc, ok := result["structuredContent"].(map[string]any)
	if !ok {
		t.Fatalf("missing structuredContent: %v", result)
	}
	return sc
}

func TestMCPHandshakeListAndAllFourTools(t *testing.T) {
	root := copyFixture(t)
	c, cleanup := startClient(t, root)
	defer cleanup()

	init := c.request("initialize", map[string]any{"protocolVersion": "2025-06-18", "capabilities": map[string]any{}, "clientInfo": map[string]any{"name": "independent-test-client", "version": "1"}})
	res, ok := init["result"].(map[string]any)
	if !ok {
		t.Fatalf("initialize failed: %v", init)
	}
	if res["protocolVersion"] != "2025-06-18" {
		t.Fatalf("protocol version: %v", res)
	}
	if _, ok := res["capabilities"].(map[string]any)["tools"]; !ok {
		t.Fatalf("missing tools capability: %v", res)
	}
	c.notify("notifications/initialized", nil)

	list := c.request("tools/list", nil)
	tools := list["result"].(map[string]any)["tools"].([]any)
	if len(tools) != 4 {
		t.Fatalf("expected exactly 4 tools, got %d", len(tools))
	}
	names := map[string]bool{}
	for _, tt := range tools {
		m := tt.(map[string]any)
		name := m["name"].(string)
		names[name] = true
		if m["inputSchema"] == nil || m["description"] == "" {
			t.Fatalf("tool missing schema/description: %v", m)
		}
	}
	for _, want := range []string{"resume", "inspect", "checkpoint", "verify"} {
		if !names[want] {
			t.Fatalf("missing tool %s: %v", want, names)
		}
	}
	if names["shell"] || names["bash"] {
		t.Fatal("arbitrary shell tool must not be exposed")
	}

	// resume -> new
	r1 := structured(t, c.callTool("resume", map[string]any{"goal": "Продолжи импорт CSV"}))
	if r1["state"] != "new" {
		t.Fatalf("expected new: %v", r1)
	}

	// checkpoint create
	cp := structured(t, c.callTool("checkpoint", map[string]any{
		"op": "create", "request_id": "mcp-create-1", "goal": "Предпросмотр импорта CSV",
		"constraints": []any{"До подтверждения не записывать товары в БД"},
		"acceptance":  []any{map[string]any{"id": "C1", "text": "Ошибочные строки имеют номера"}, map[string]any{"id": "C2", "text": "Предпросмотр не создаёт записей"}},
		"scope":       []any{"src/import", "tests/import"},
		"refs":        []any{"src/import/csv.mjs#validateRow", "tests/import/import.test.mjs"},
		"next":        "Проверить validateRow",
	}))
	task, _ := cp["task"].(string)
	if task == "" || cp["rev"].(float64) != 1 {
		t.Fatalf("create result: %v", cp)
	}

	// resume -> active with constraint
	r2 := structured(t, c.callTool("resume", map[string]any{"goal": "Продолжи импорт CSV"}))
	if r2["task"] != task || r2["rev"].(float64) != 1 {
		t.Fatalf("resume after create: %v", r2)
	}
	cs, _ := json.Marshal(r2["constraints"])
	if !strings.Contains(string(cs), "товары") {
		t.Fatalf("constraint missing: %s", cs)
	}

	// inspect symbol
	ins := structured(t, c.callTool("inspect", map[string]any{"symbol": "validateRow", "limit": 2}))
	items, _ := ins["items"].([]any)
	if len(items) == 0 || !strings.Contains(mustJSON(items[0]), "src/import/csv.mjs#validateRow") {
		t.Fatalf("inspect result: %v", ins)
	}

	// verify profile via MCP
	ver := structured(t, c.callTool("verify", map[string]any{"task": task, "profile": "tests", "criteria": []any{"C1", "C2"}, "request_id": "mcp-verify-1"}))
	if ver["ready_to_close"] != true {
		t.Fatalf("verify result: %v", ver)
	}

	// checkpoint close with verify rev/hash
	cl := structured(t, c.callTool("checkpoint", map[string]any{"op": "close", "task": task, "request_id": "mcp-close-1", "expected_rev": ver["rev"], "if_match": ver["hash"]}))
	if cl["status"] != "done" {
		t.Fatalf("close result: %v", cl)
	}

	// Error path: revision conflict returned as isError with stable code.
	bad := c.callTool("checkpoint", map[string]any{"op": "update", "task": task, "request_id": "mcp-stale", "expected_rev": 1, "if_match": "old", "next": "x"})
	if bad["isError"] != true {
		t.Fatalf("expected isError: %v", bad)
	}
	sc := structured(t, bad)
	errObj := sc["error"].(map[string]any)
	if errObj["code"] != "REVISION_CONFLICT" {
		t.Fatalf("expected REVISION_CONFLICT: %v", errObj)
	}
	if _, ok := errObj["retryable"]; !ok {
		t.Fatalf("error missing retryable: %v", errObj)
	}
	// Unknown tool -> error result, not protocol crash.
	unk := c.callTool("shell", map[string]any{"cmd": "dir"})
	if unk["isError"] != true {
		t.Fatalf("unknown tool should error: %v", unk)
	}
	// Unknown method -> JSON-RPC error.
	unknown := c.request("no/such/method", nil)
	if unknown["error"] == nil {
		t.Fatalf("expected protocol error: %v", unknown)
	}
	// Server still responsive.
	if pong := c.request("ping", nil); pong["result"] == nil {
		t.Fatalf("ping failed: %v", pong)
	}
}

func TestMCPMultipleRootsDoNotMix(t *testing.T) {
	r1 := copyFixture(t)
	r2 := copyFixture(t)
	c, cleanup := startClient(t, r1, r2)
	defer cleanup()
	c.request("initialize", map[string]any{"protocolVersion": "2025-06-18"})
	res := c.callTool("resume", map[string]any{"goal": "x"})
	if res["isError"] != true {
		t.Fatalf("expected multiple roots error: %v", res)
	}
	sc := structured(t, res)
	if sc["error"].(map[string]any)["code"] != "MULTIPLE_ROOTS" {
		t.Fatalf("unexpected: %v", sc)
	}
}

func mustJSON(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}
