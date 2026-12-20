# AgentCtx CLI and operation reference

All four operations are available identically through CLI and MCP (`internal/ops`).
`--json` prints versioned JSON to stdout; diagnostics go to stderr. Without `--json`
the CLI prints compact model-oriented text (Russian labels, ASCII-safe JSON keys).

Global flags: `--root DIR` / `-C DIR` (repeatable for `mcp`), `--json`.
If `--root` is omitted, the current directory is used, then `AGENTCTX_ROOT`.
`AGENTCTX_CORE_BIN` / `AGENTCTX_ADAPTERS_DIR` affect adapter installation only.

## Operations

### `resume`

```
agentctx resume [--goal G | --task ID] [--budget N] [--base-rev N] [--json]
```

- Returns `state:"new"` with short guidance when no active task matches; writes no
  tracked files.
- Matches goal text against active task cards (`backlog/ready/active/paused/blocked/
  verification`); explicit `--task` works for any status.
- Two or more equivalent matches return `AMBIGUOUS_TASK` with `choices` (id, goal,
  status, rev, reason) — never picks by mtime.
- Returns goal, constraints (task + `.ai/project.md`), confirmed done, acceptance
  status, `changed_since_checkpoint`, `unverified`, `next`, `refs`, `missing`,
  `blockers`, budget usage, `truncated`.
- `--budget N` is an estimate budget (`ceil(JSON bytes/4)`); mandatory content is
  kept; if it cannot fit, `BUDGET_TOO_SMALL` carries the minimal payload. Trimming
  sets `truncated:true` and keeps a continuation path (`--task`, `inspect`).
- `resume`/`inspect` never mutate semantic task state.

### `inspect`

```
agentctx inspect [--query Q] [--path P] [--symbol S] [--ref R] [--cursor C]
                 [--limit N] [--max-lines N] [--offset N] [--full]
                 [--budget N] [--kind code|knowledge|decision|all] [--json]
```

- `--ref path#symbol`, `--ref path:start-end`, `--path path`, `--symbol name`,
  `--query text`; results include provenance (`path`, line range, `hash`/`cursor`).
- Cursors bind to the source hash; changed/renamed/deleted source returns
  `STALE_SOURCE` with the current version/action to refresh.
- Budget trims items/snippets and returns a continuation cursor; mandatory
  knowledge/diagnostics are not hidden.
- Paths outside the workspace, secret files (`.env`, keys, etc.), binary files and
  files >1 MiB are denied with `PERMISSION_DENIED`.
- Searches symbols (TS/JS/C#), text groups, related tests, knowledge and decisions.
  Unknown languages fall back to text mode.

### `checkpoint`

```
agentctx checkpoint --stdin | --data JSON [--json]
```

Request (`v:1`):
```json
{"v":1,"op":"create","request_id":"shop-import-create-001","goal":"...",
 "constraints":["..."],"acceptance":[{"id":"C1","text":"..."}],
 "scope":["src/import"],"refs":["src/import/csv.mjs#validateRow"],
 "depends_on":[],"next":"..."}
```
- `op`: `create | update | close | reopen | cancel` (also `status` field).
- `update`: `task`, `expected_rev` (or `if_match` content hash from a manual-edit
  conflict), changed fields only.
- Deterministic task ID (`T-` + 6 hex from project_id + request_id); `request_id`
  journal makes retries idempotent. Same id + different payload →
  `IDEMPOTENCY_CONFLICT`. Replay returns `idempotent_replay:true`.
- Stale `expected_rev` / manual edit without revision bump → `REVISION_CONFLICT`
  with `current_rev`, `current_hash`, `diff`; no edit is lost.
- Transitions validated (`model.AllowedTransitions`); dependency cycles/missing
  dependencies rejected; `verification`/`done` require dependencies done; a
  cancelled dependency is not done.
- `close` requires every acceptance criterion to have fresh passed evidence,
  otherwise `CRITERIA_UNVERIFIED` names the criteria.
- Response includes `task`, `rev`, `status`, `card`, `hash`, `checkpoint_hash`,
  `remaining`, `unverified`, `next_step`.

### `verify`

```
agentctx verify --stdin | --data JSON [--json]
agentctx verify --task ID --profile NAME [--criteria C1,C2] [--json]
```

- `profile` refers to `[checks.<name>]` in `.ai/config.toml` (`command`, `args`,
  `cwd`, `timeout_sec`, `mutating`). Unknown profile → `UNSUPPORTED`.
- Commands run without a shell (`exec.CommandContext`), bounded output, redacted
  logs in `.ai/local/logs/`.
- Mutating profile requires `confirm_mutating:true` and blocks repeat runs without
  `force_retry` (`PERMISSION_DENIED`).
- Repeated identical failure (same profile/command/scope, >=2 times) returns
  `REPEATED_FAILURE` with attempts unless code changed, `force_retry` or
  `allow_flaky`.
- Evidence is bound to the current scope fingerprint; if files change during the
  run, the result is marked `stale`. Changing source after a pass makes old
  evidence stale and reopens the criterion.
- Agent-reported `manual` checks require `method`; `result` checks require `source`
  and limitations; they are marked `core_verified:false`. Missing command, crash,
  timeout or absent tests never count as passed.
- Card checkboxes/`## Проверки` section are updated; `rev` increments. Exit code 5
  when criteria fail.

## Admin commands

| Command | Purpose |
|---|---|
| `agentctx --version` / `version` | `agentctx 1.0.0 (api v1, schema 1)` |
| `init [--dry-run]` | Create `.ai/config.toml` (no empty folders; idempotent) |
| `doctor [--json]` | Git state, task counts/problems, local cache, warnings |
| `reindex` | Rebuild derived SQLite index from project files |
| `export [--out FILE]` | Portable `.ai` files (excluding `.ai/local`) as JSON |
| `restore (--file F \| --stdin) [--dry-run] [--force]` | Restore portable files; conflicts need `--force` |
| `cache status\|view\|clear [--all]` | View/clear local cache/logs/snapshots; portable data kept |
| `knowledge add --scope S --statement T [--kind K] [--status S] [--refs ...]` | Add/dedupe knowledge entry |
| `knowledge list [--json]` | List knowledge entries with freshness |
| `validate --client opencode\|codex\|antigravity --path DIR [--json]` | Validate adapter package |
| `install\|update --client ... --profile DIR [--dry-run] [--json]` | Install/update adapter |
| `uninstall --client ... --profile DIR [--dry-run] [--json]` | Remove only unmodified owned files |
| `bench [--json]` | Deterministic local output-size benchmark |
| `hooks session-start` | Print short session-start JSON for hosts that support it |
| `hooks snapshot` | Save technical local snapshot before compaction (no semantic edits) |

## MCP

`agentctx mcp [--root DIR ...]` speaks JSON-RPC 2.0 over stdio (newline-delimited JSON
responses; accepts newline JSON or `Content-Length` framed input). Protocol output is
never mixed with logs (logs go to stderr). Only the four tools are exposed; there is
no arbitrary shell tool. Multiple roots are not mixed: calls return `MULTIPLE_ROOTS`
with a short root list. See `docs/MCP.md`.
