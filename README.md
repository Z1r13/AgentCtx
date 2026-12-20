# AgentCtx

Local-first project memory and task continuity for AI coding agents. One executable
core + CLI + stdio MCP server + three installable adapters (OpenCode, Codex,
Antigravity). Portable knowledge lives in your project as plain UTF-8 Markdown under
`.ai/`; the SQLite index is only a disposable local cache.

The agent interface is four operations: **`resume`**, **`inspect`**, **`checkpoint`**,
**`verify`**. Administration stays in the CLI and is not advertised to the model.

## Product status (2026-12-20)

| Component | Status | Evidence |
|---|---|---|
| Core + CLI (`bin/agentctx.exe`) | Implemented, built, tested | `go test ./...`, `docs/ACCEPTANCE.md` |
| MCP stdio server (4 tools) | Implemented, tested with independent client | `internal/mcp/mcp_test.go`, CLI↔MCP test |
| OpenCode adapter | Built, installed, **discovered and tool-called by real OpenCode 1.19.6** with an isolated mock model provider; instruction injected and skills present in prompt | `tests/real/opencode_mock_provider.mjs` |
| Codex adapter | Built, installed, **plugin/skills/MCP discovered and tool-called by real Codex CLI 0.130.0-alpha.5** with an isolated mock model provider | `tests/real/codex_mock_provider.mjs`, `tests/real/codex_probe.mjs` |
| Antigravity adapter | Implemented + manifest/schema contract validation; real `agy` CLI is **not installed** on this machine → real install/validation NOT_RUN | `agentctx validate --client antigravity`, `docs/ACCEPTANCE.md` |
| Install/update/uninstall/doctor | Implemented + tested in isolated profiles | `cmd/agentctx/cli_test.go` |
| Packaging | Built for Windows amd64 (`dist/`) | `scripts/build.ps1`, `dist/SHA256SUMS.txt` |

No real paid LLM was called; real-client probes use an isolated mock model provider
(clearly marked) to exercise the actual client process, plugin/skill discovery, MCP
transport and AgentCtx core. See `docs/COMPATIBILITY.md` and `docs/ACCEPTANCE.md` for
the exact split between real-client, contract, and imitation tests.

## Repository layout

```
cmd/agentctx/          CLI entrypoint (ops, admin, install, MCP, bench, validate)
internal/model/        Versioned API types, task states, transitions, error codes
internal/store/        Workspace discovery, Markdown/YAML cards, atomic writes, locks, knowledge
internal/index/        Disposable SQLite index, symbol extraction (TS/JS/C#), text search
internal/ops/          resume / inspect / checkpoint / verify implementation
internal/verify/       (in ops) allowed check profiles, output summary, freshness, loop guard
internal/mcp/          stdio MCP server (newline JSON + Content-Length input)
internal/render/       Compact model-facing text renderers
adapters/opencode/     Native OpenCode plugin (dual V1/V2 entrypoint) + package.json
adapters/codex/        Agent Plugins package (plugin.json, .codex-plugin, mcp.json, skills)
adapters/antigravity/  Antigravity native plugin dir (plugin.json, mcp_config.json, logo, skills)
skills/                Canonical skill sources (agentctx, research)
fixtures/shop/         JS/TS shop fixture (CSV import preview, node tests)
fixtures/unity/        C# Unity fixture (partial classes, overloads, same-name types)
tests/real/            Real-client probes (isolated profiles + mock model provider)
docs/                  Architecture, compatibility, benchmark, acceptance, state
scripts/               build.ps1 / build.sh, verify_clients.ps1 / .sh
```

## Build and test

Requirements: Go 1.26+ and Node.js 24+ (Node is only needed for adapter tests and
the OpenCode adapter runtime). No Rust toolchain is required; the core is Go because
the local Rust toolchain lacked the MSVC linker (§11 replacement allowance).

```powershell
# Windows
./scripts/build.ps1        # go test, go build, node adapter tests, validate, package
```

```sh
# Linux / macOS
sh scripts/build.sh
```

Direct commands:

```sh
go test ./... -count=1
go build -trimpath -o bin/agentctx ./cmd/agentctx   # bin/agentctx.exe on Windows
AGENTCTX_BIN=$PWD/bin/agentctx node --test adapters/opencode/test/plugin.test.mjs
```

Build outputs (already produced on this machine):

- `dist/agentctx-1.0.0-windows-amd64/` — unpack-and-run bundle: `bin/agentctx.exe`,
  `adapters/{opencode,codex,antigravity}`, `skills/`, `fixtures/`, `docs/`, `LICENSE`,
  `README.md`, `THIRD_PARTY_NOTICES.md`, `SHA256SUMS.txt`
- `dist/packages/agentctx-core-1.0.0-windows-amd64.zip`
- `dist/packages/agentctx-opencode-1.0.0.zip`
- `dist/packages/agentctx-codex-1.0.0.zip`
- `dist/packages/agentctx-antigravity-1.0.0.zip`
- `dist/SHA256SUMS.txt`

The bundle is self-contained: unpack it anywhere (no original source tree needed)
and run `bin/agentctx.exe`. The installer looks for adapters in
`AGENTCTX_ADAPTERS_DIR`, `--source`, next to the binary (`../adapters`), or the
current directory's `adapters/`.

## Install adapters

The installer writes only its own files, records SHA-256 ownership in
`<profile>/.agentctx-install.json`, preserves foreign settings, supports `--dry-run`,
is idempotent (reinstall/update removes stale owned files, no duplicates), and
`uninstall` removes only unmodified owned files — project `.ai/` data is never
touched.

### OpenCode (tested with 1.19.6)

```powershell
# Project-local profile (recommended; plugin is auto-discovered from .opencode/plugins)
bin\agentctx.exe install --client opencode --profile .opencode --json
# Global profile: --profile $HOME\.config\opencode
```

Layout: `<profile>/plugins/agentctx.js` (direct plugin file discovered by 1.19.6),
`<profile>/bin/agentctx.exe`, `<profile>/skills/agentctx/SKILL.md`,
`<profile>/skills/research/SKILL.md`. The plugin registers four native tools in the
`agentctx` namespace (`agentctx_resume`, `agentctx_inspect`, `agentctx_checkpoint`,
`agentctx_verify`), injects a short stable instruction through the system/context
hook, and runs `agentctx hooks snapshot` before compaction. It does **not** also
register the MCP server (no duplicate tools). Restart OpenCode after install.
See `docs/CLIENTS.md#opencode`.

### Codex (tested with CLI 0.130.0-alpha.5)

```powershell
bin\agentctx.exe install --client codex --profile $HOME --json
# Isolated profile: --profile <temp-home> with USERPROFILE/HOME/CODEX_HOME set for tests
codex plugin marketplace add $HOME
codex mcp list        # shows agentctx enabled (stdio); in sessions tools appear as mcp__agentctx__{resume,inspect,checkpoint,verify}
```

The installer places the source plugin in `~/.codex/plugins/agentctx`, the installed
copy Codex actually loads in `~/.codex/plugins/cache/agentctx-local/agentctx/local/`,
registers a personal marketplace entry in `~/.agents/plugins/marketplace.json`, and
adds `[plugins."agentctx@agentctx-local"] enabled = true` and the marketplace block
to `~/.codex/config.toml` while preserving foreign entries. The MCP binary path is
rewritten to the cache location. See `docs/CLIENTS.md#codex`.

### Antigravity (contract-validated; `agy` CLI not installed here)

```powershell
bin\agentctx.exe validate --client antigravity --path adapters/antigravity --json
bin\agentctx.exe install --client antigravity --profile $HOME --json
# installs into <profile>/.gemini/config/plugins/agentctx/
# When agy is available:
agy plugin validate --strict <profile>\.gemini\config\plugins\agentctx
agy plugin install <profile>\.gemini\config\plugins\agentctx
```

The plugin directory is standalone: native `plugin.json` (`$schema`
`https://antigravity.google/schemas/v1/plugin.json`, `additionalProperties:false`),
`mcp_config.json` with the AgentCtx stdio server, `assets/logo.svg` (128×128),
and `skills/{agentctx,research}/SKILL.md` whose frontmatter names match folders. No
other clients' files are placed inside it. See `docs/CLIENTS.md#antigravity`.

### Any other MCP client

```powershell
bin\agentctx.exe install --client mcp --profile <dir> --json
```

Produces `<dir>/bin/agentctx.exe` and `<dir>/agentctx-mcp.json` with an absolute
stdio command. Or configure manually (see `docs/MCP.md`). Without MCP, the CLI and
plain `.ai/*.md` files remain fully usable (3 compatibility levels in
`docs/CLIENTS.md`).

## Using the agent interface

All four operations share one implementation for CLI and MCP. `--json` returns
versioned JSON on stdout; diagnostics go to stderr; text mode is compact for models.
`resume` and `inspect` never change semantic task state and create no tracked files.

```powershell
# Resume (no task yet -> state:"new", guidance only, no files created)
agentctx resume --goal "Продолжи импорт CSV" --json

# Create/checkpoint a task (stdin or --data JSON)
@'
{"v":1,"op":"create","request_id":"shop-import-create-001",
 "goal":"Предпросмотр импорта CSV",
 "constraints":["До подтверждения не записывать товары в БД"],
 "acceptance":[{"id":"C1","text":"Ошибочные строки имеют номера"},
               {"id":"C2","text":"Предпросмотр не создаёт записей"}],
 "scope":["src/import","tests/import"],
 "refs":["src/import/csv.mjs#validateRow","tests/import/import.test.mjs"],
 "next":"Найти validateRow и тесты импорта"}
'@ | agentctx checkpoint --stdin --json

# Inspect a symbol/path/query (returns provenance + stale cursor checks)
agentctx inspect --query "validateRow" --limit 5 --json

# Run an allowed check profile from .ai/config.toml and bind evidence to code state
agentctx verify --task T-XXXXXX --profile tests --criteria C1,C2 --json

# Close only with fresh passing evidence (otherwise CRITERIA_UNVERIFIED)
'{"v":1,"op":"close","task":"T-XXXXXX","request_id":"close-1","expected_rev":2}' | agentctx checkpoint --stdin --json
```

MCP tool names are `resume`, `inspect`, `checkpoint`, `verify`; `checkpoint`/`verify`
accept the same JSON objects as CLI `--stdin`. MCP never exposes a shell; check
commands come only from project `.ai/config.toml` `[checks.<name>]` profiles and
mutating profiles require `confirm_mutating`.

Administration (CLI only): `--version`, `init [--dry-run]`, `doctor --json`,
`reindex`, `export`, `restore`, `cache status|view|clear`, `knowledge add|list`,
`validate`, `bench`, `hooks session-start|snapshot`, `install|update`, `uninstall`.

Exit codes: `0` success, `1` system failure, `2` invalid/unsupported request,
`3` conflict (revision/idempotency/corrupt doc), `4` permission denied,
`5` checks failed.

## Project data layout

Created lazily, only when needed (no empty folders/templates):

```
.ai/config.toml          project settings, project_id, [checks.*] profiles
.ai/project.md           durable constraints and pointers (optional, human-edited)
.ai/tasks/<id>.md        task card: YAML front matter + Russian/English sections
.ai/memory/<scope>.md    verified knowledge entries with provenance/freshness
.ai/decisions/<id>.md    decisions with alternatives/consequences/superseded_by
.ai/research/<id>/       research conclusion + appendices (on demand)
.ai/local/               gitignored: index.db, locks/, logs/, snapshots/, requests.json
```

Task cards and knowledge are human-editable Markdown; unknown front-matter keys and
unknown sections are preserved on write. Manual edits without a revision bump are
detected via content hash/snapshot and produce `REVISION_CONFLICT` with the current
version instead of silently overwriting. Corrupted cards are left untouched with a
`DOCUMENT_CORRUPT` diagnostic. If `.ai` already exists as a foreign non-directory or
non-AgentCtx directory, the core falls back to `.agentctx/`.

## Design highlights

- **Task lifecycle**: `backlog → ready → active → paused/blocked/verification →
  done/cancelled`, reopen/cancel tested; dependency graph detects cycles/missing deps;
  a cancelled dependency never satisfies `done`; `done` requires at least one fresh
  passed evidence per criterion and is excluded from normal startup resume.
- **Freshness**: verification evidence is bound to a scope fingerprint (relative
  files, hashes, missing list); changing source marks evidence `stale` and reopens
  `unverified` criteria. Code changes alone never prove authorship or completion.
- **Idempotency & crash safety**: deterministic request fingerprints; same
  `request_id` + same payload replays without duplicate writes; same id + different
  payload → `IDEMPOTENCY_CONFLICT`; crash between card write and request journal is
  recovered via card `last_request`/`last_fp`; locks + atomic temp-file replace.
- **Deterministic context**: no embeddings; symbol extraction for TS/JS and C#
  (classes, partial classes, overloads, methods, properties), text fallback for
  unknown languages; stale cursors return `STALE_SOURCE`; budgets return
  `BUDGET_TOO_SMALL` with minimal payload instead of hiding constraints.
- **Security**: path containment (absolute/traversal/symlink/junction), default
  exclusions (`.git`, `node_modules`, `.ai/local`, secret files like `.env`, keys),
  secret redaction in logs/output, bounded outputs/logs, no network telemetry, no
  arbitrary shell via MCP, mutating check guard and repeated-failure loop guard.

## Tested platforms

- **Actually tested**: Windows 11 x64 (build, full Go tests, Node adapter tests,
  real OpenCode 1.19.6, real Codex CLI 0.130.0-alpha.5, packaging, install/uninstall).
- **CI configured but not executed locally**: Ubuntu and macOS (`.github/workflows/ci.yml`).
- **Not verified**: Antigravity real CLI (absent), real paid-model sessions,
  macOS/Linux real-client probes.

See `docs/STATE.md`, `docs/COMPATIBILITY.md`, `docs/ACCEPTANCE.md`,
`docs/BENCHMARK.md`, `docs/ARCHITECTURE.md`, `docs/CLIENTS.md`, `docs/MCP.md`.
