# MCP server

AgentCtx ships a local stdio MCP server: `agentctx mcp --root <workspace>`.
Protocol: JSON-RPC 2.0, MCP `2024-11-05` (echoes the client's `protocolVersion`).
Output is newline-delimited JSON on stdout; diagnostics never go to stdout.

## Tools

| Tool | Purpose |
|---|---|
| `resume` | `{v, goal?, task?, budget?, base_rev?}` → compact task state/drift/next |
| `inspect` | `{v, query?, path?, symbol?, ref?, cursor?, ...}` → sourced excerpts |
| `checkpoint` | `{v, op, request_id, ...}` → confirmed rev, conflicts, remaining |
| `verify` | `{v, task, request_id?, profile?, criteria?, checks?, ...}` → evidence statuses |

Results use MCP `content` (compact text) and `structuredContent` (versioned JSON).
Errors set `isError:true` with stable code, reason, next action, retryable flag.

## Generic MCP client config

```json
{
  "mcpServers": {
    "agentctx": {
      "command": "/absolute/path/to/agentctx",
      "args": ["mcp", "--root", "/absolute/path/to/project"]
    }
  }
}
```

`agentctx install --client mcp --profile <dir>` generates such a file with absolute
paths (`<dir>/agentctx-mcp.json`) and copies the core binary to `<dir>/bin/`.

## Security properties

- No shell/exec tool; check commands come only from project `.ai/config.toml`
  `[checks.*]` profiles and mutating profiles require explicit confirmation.
- Roots are fixed at launch (`--root`) or from the client's workspace; model
  arguments cannot expand them.
- Path containment, secret-file denial, bounded outputs and redacted logs apply.
- Read-only operations (`resume`, `inspect`) do not modify task state; writes are
  locked/atomic and idempotent.

## Independent client test

`internal/mcp/mcp_test.go` starts the server as a separate process and performs
`initialize` → `tools/list` → `tools/call` for all four tools, including error and
multi-root cases. `cmd/agentctx/cli_test.go:TestCLIMCPTransportSwitch` creates a task
via CLI, reads/updates it via a separate MCP process, then reads it again via CLI
with the same ID and revision.
