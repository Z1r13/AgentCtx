# Architecture

```
                 ┌─────────────────────────────┐
OpenCode plugin ─┤                             │
Codex plugin ────┤  adapters (thin, per client)│
Antigravity ─────┤                             │
CLI ─────────────┤  cmd/agentctx               │
Other MCP client ┤  internal/mcp (stdio)       │
                 └──────────────┬──────────────┘
                                │ one implementation
                     internal/ops  (resume/inspect/checkpoint/verify)
                     │        │             │
          internal/store   internal/index   internal/render
          Markdown+YAML    SQLite (derived) text for models
          locks/atomic     TS/JS/C# symbols
          knowledge        text search
```

- **Domain logic** (`internal/model`, `internal/ops`) is separated from filesystem,
  Git, index, protocol and adapters. Internal functions never branch on editor/model
  name; client capabilities live in adapters.
- **Portable data** = `.ai/*.md` (tasks, memory, decisions, project constraints)
  and `.ai/config.toml`. **Derived/local** = `.ai/local/` (SQLite index, locks,
  snapshots, logs, request journal), gitignored by a generated `.gitignore`.
- **One core binary** serves CLI and MCP. Adapters call the binary (OpenCode spawns
  `agentctx <op> --root ... --json`) or point the host at `agentctx mcp` (Codex,
  Antigravity, generic MCP).
- **Atomicity**: per-task lock file (`.ai/local/locks`), write temp in same
  directory + atomic rename, request journal and card `last_request`/`last_fp`
  for idempotent replay and crash recovery. Revision + content hash/snapshot
  detect manual edits.
- **Context**: deterministic scoring (direct refs/symbols/tests/knowledge/text),
  no embeddings; budget measured in `ceil(JSON bytes/4)` labeled estimate.
- **Verification**: allow-listed project check profiles; evidence bound to scope
  fingerprint (file hashes + missing list); freshness recomputed on read.
- **Security**: workspace containment (absolute/traversal/symlink/junction),
  excluded/secret files, redaction, bounded logs, no network telemetry, no shell
  through MCP.

## Replacements from the default stack (§11)

- **Rust → Go 1.26**: local Rust toolchain lacked MSVC `link.exe`; Go produces a
  single native binary for Windows/macOS/Linux and keeps contracts intact.
- **Tree-sitter → built-in syntactic extractor**: TS/JS and C# declarations/ranges
  are extracted deterministically with a lightweight parser (classes, partial
  classes, overloads, methods, properties) and text fallback for unknown languages;
  LSP is not required for the verified scenarios.
- **SQLite** via pure-Go `modernc.org/sqlite` (no CGO), used only for derived index.
- **TOML** via `BurntSushi/toml` for config; Markdown/YAML for portable memory;
  JSON for protocol and versioned automation output.
