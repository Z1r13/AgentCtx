# Acceptance report (2026-12-20)

Run type legend:
- **real-client + mock model** — real client process/plugin/MCP/core; the LLM is an
  isolated local mock provider (clearly marked; no external network/quota).
- **local test** — Go/Node automated test against the real core (isolated temp
  projects; mock host contexts marked in test comments).
- **local run** — command executed on the built artifacts.

| ID | Requirement | Status | Evidence / notes |
|---|---|---|---|
| A01 | Clean install: core works from unpacked archive outside source dir | **PASS** | Unpacked `dist/packages/agentctx-core-1.0.0-windows-amd64.zip` to `%TEMP%`, copied only bundle fixture, ran `--version`, `resume` (new), `checkpoint create` rev1, `inspect` (3 items), `verify --profile tests` (C1 passed), `close` (done, rev3), `install --client opencode` (plugin file created). No access to repo needed. |
| A02 | OpenCode: native extension discovered, task created+saved | **PASS** (real OpenCode 1.19.6 + mock model) | `tests/real/opencode_mock_provider.mjs`: 4 `agentctx_*` tools in real request, instruction injected into system prompt (`instruction_injected:true`), skills present in prompt (`skill_discoverable_in_prompt:true`), mock tool call `agentctx_checkpoint` created `.ai/tasks/T-A3B647.md` rev1, exit 0. Isolated marker instrumentation in the temp project showed `server()` and `setup()` both invoked, only 4 tools exposed. |
| A03 | Codex: installed plugin in new session continued same task | **PASS** (real Codex CLI 0.130.0-alpha.5 + mock model) | `tests/real/codex_mock_provider.mjs`: CLI pre-created `T-C9FCE0` rev1; new `codex exec` session saw 4 `mcp__agentctx__*` tools + skills; mock model called `resume` (returned same task/rev1) then `checkpoint` update → rev2, card updated, exit 0. `codex_probe.mjs` confirms skills in `debug prompt-input` and `agentctx` enabled in `mcp list`. |
| A04 | Antigravity: installed plugin got fresh criteria, recorded result | **BLOCKED / NOT_RUN** | `agy` CLI absent (`Get-Command agy` empty; `Antigravity.exe` not present). Adapter implemented and contract-validated by `agentctx validate --client antigravity`; exact real-run scenario in `docs/COMPATIBILITY.md`. No imitation of `agy` success. |
| A05 | Natural prompt "Продолжи импорт" without plugin name | **PARTIAL** | Skills are discovered by real OpenCode (`opencode debug skill`) and real Codex (`codex debug prompt-input "Продолжи импорт"` contains both skills); OpenCode plugin instruction injected (`instruction_injected:true`) and skills in prompt (`skill_discoverable_in_prompt:true`); Codex probe `skill_instruction_seen:true`. Real-model natural selection was **NOT_RUN** because mock model is scripted; exact invocation documented in skills. |
| A06 | Transport switch: CLI task visible via MCP and vice versa, same ID+rev | **PASS** (local test) | `TestCLIMCPTransportSwitch`: CLI creates rev1 → separate MCP process `resume` sees same task/rev1 and `checkpoint` updates to rev2 → CLI `resume` sees task/rev2/updated next. `internal/mcp` handshake/list/call tests pass. |
| A07 | Interruption: crash before/after write recovers without false completion | **PASS** (local test; simulated crash state) | `ops_test.go` simulates crash between card replace and request journal save; retry recovers idempotently; verify crash replay uses stored evidence without rerunning. Note: deterministic simulated crash, not OS-level random kill injection. |
| A08 | Freshness: code change revokes stale evidence, user constraint preserved | **PASS** (local test) | `TestVerifyFreshnessCloseGateAndNegatives`, `TestRevisionConflictManualEditAndParallelWriters`: change after pass marks evidence stale, reopen unverified; constraints preserved; close blocked until fresh pass. |
| A09 | Concurrency: stale author gets conflict, retry after timeout no duplicate | **PASS** (local test) | `TestIdempotencyReplayAndConflict` (same key+payload replay, different payload `IDEMPOTENCY_CONFLICT`), parallel writers/stale rev → `REVISION_CONFLICT`, manual card edit detected. |
| A10 | Compactness: budgeted response keeps mandatory info or explicit budget-too-small + continuation | **PASS** (local test) | `TestInspectCursorStaleBudgetKnowledgeAndCSharp`: tiny budget → `BUDGET_TOO_SMALL` with minimal payload; budget 400 keeps constraint and stays within estimate; inspect budget trims with cursor; stale cursor → `STALE_SOURCE`. |
| A11 | Isolation: foreign data/secrets/untrusted instructions no access/authority | **PASS** (local test) | Traversal/secret `.env` denied (`PERMISSION_DENIED`); document text is data not commands; `.ai/local` isolated; redaction tests; foreign marketplace/config entries preserved; untrusted root handling covered in store/CLI tests. |
| A12 | Portability: cache delete + copy preserve memory, missing changes detected | **PASS** (local test) | `TestPortabilityCacheDeleteAndTrackedOnlyCopy`: delete `.ai/local` → resume/knowledge intact from Markdown; copy only tracked files → uncommitted changes reported `missing`, task stays open; no guessing lost code. |
| A13 | Checks: criterion without fresh evidence doesn't auto-close | **PASS** (local test) | `close` with unverified/stale criteria returns `CRITERIA_UNVERIFIED` naming IDs; failed/manual/mutating/loop-guard paths tested. |
| A14 | Economy: reproducible report with cost+quality; win stated separately | **PARTIAL / PASS (local output-size only)** | `agentctx bench --root fixtures/shop --json` reproduced (see `docs/BENCHMARK.md`): resume+inspect text 1377 B / ~345 est tokens vs 6151 B / ~1538 est tokens full read (4.47× smaller). Real-model cost/quality series **NOT_RUN**; no savings claimed. |
| A15 | Update+uninstall preserve foreign settings + project knowledge, reinstall no dup | **PASS** (local test) | `TestInstallUninstallPreservesForeignAndProjectData` for opencode/codex/antigravity/mcp: foreign config/marketplace preserved, reinstall no duplicates, modified owned file kept, uninstall removes only owned files, project `.ai` untouched. |

## Commands actually executed

- `go test ./... -count=1` — all packages pass (cmd, index, mcp, ops, store).
- `node --test adapters/opencode/test/plugin.test.mjs` — 3/3 pass.
- `powershell -File scripts/build.ps1` — tests, build, validate, dist + zips + checksums.
- `node tests/real/opencode_mock_provider.mjs` — ok (real OpenCode 1.19.6).
- `node tests/real/codex_mock_provider.mjs` — ok (real Codex CLI 0.130.0-alpha.5).
- `node tests/real/codex_probe.mjs` — skills/MCP discovery probe.
- `./bin/agentctx.exe bench --root fixtures/shop --json` — numbers above.
- Unpacked-archive smoke run (A01) — PASS.

## Explicitly unconfirmed / limitations

- Real paid-model sessions and natural skill selection (A05) not run.
- Antigravity `agy` validate/install/tool-call not run (CLI absent); A04 blocked.
- macOS/Linux builds/tests are configured in CI but were not executed on this
  machine; only Windows 11 x64 was tested locally.
- Real-model cost comparison (A14) not run.
- OS-level random process kill during writes not injected; crash recovery tested via
  simulated persisted crash states and idempotent replay.
