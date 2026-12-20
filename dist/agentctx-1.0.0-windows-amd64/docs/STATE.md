# AgentCtx implementation state

Updated: 2026-12-20

## Decision log
- Core/CLI: Go 1.26 instead of Rust. Reason: local Rust toolchain has no MSVC linker (`link.exe` missing); Go is available locally and produces a single native binary for all three OSes. Contracts preserved (§11, §12.1).
- Local derived index: SQLite via pure-Go `modernc.org/sqlite` in `.ai/local/index.db`.
- OpenCode adapter: native dual V1/V2 plugin (`adapters/opencode/src/index.js`); 1.19.6 V1 loader discovers direct `.js` file only, so installer writes `<profile>/plugins/agentctx.js`. Real 1.19.6 probe observed both `server()` and `setup()` invoked with only 4 tools exposed; V1 system hook injects instruction. No MCP duplication (§12.5).
- Codex: portable Agent Plugins manifests + `.codex-plugin` compat + marketplace + cache copy (`~/.codex/plugins/cache/agentctx-local/agentctx/local/`); real Codex 0.130 loads from cache.
- Antigravity: native standalone plugin dir (`plugin.json`, `mcp_config.json`, `assets/logo.svg`, `skills/`); no `agy` CLI locally.

## Requirement map
- §5 operations: `internal/ops` (`resume.go`, `inspect.go`, `checkpoint.go`, `verify.go`, `common.go`)
- §6 memory/files: `internal/store` (`workspace.go`, `task.go`, `state.go`, `knowledge.go`, `git.go`)
- §7 context/navigation: `internal/index`, `internal/ops/inspect.go`
- §8 verification/loop guard: `internal/ops/verify.go`
- §9 resilience/security: locks/atomic writes/idempotency/snapshots in `internal/store`, `internal/ops`; redaction/containment
- §12.3 CLI: `cmd/agentctx/{main,admin,install,bench,validate}.go`
- §12.5 adapters: `adapters/{opencode,codex,antigravity}`, skills `skills/{agentctx,research}`
- §13 benchmarks: `cmd/agentctx/bench.go`, `docs/BENCHMARK.md`
- §15 acceptance: `docs/ACCEPTANCE.md`, `docs/COMPATIBILITY.md`

## Current status
- [x] Recon: repo, tools, client versions, official docs fetched
- [x] Stage 1: core + CLI + recovery tests (`internal/ops/ops_test.go`)
- [x] Stage 2: MCP + adapters + installers + real OpenCode/Codex mock-provider probes
- [x] Stage 3: context/inspect/budget
- [x] Stage 4: memory model, manual edits, crash recovery tests
- [x] Stage 5: modes guidance, task graph, research skill, loop guard
- [x] Stage 6: packaging (`scripts/build.ps1`, `dist/`), benchmarks, acceptance report, CI config
- [x] Full `go test ./...` + node adapter test + build script green (2026-12-20)
- [x] A01 unpacked-archive smoke test PASS

## Tests / evidence
- Go tests: `go test ./... -count=1` (all pass; cmd includes CLI↔MCP transport switch).
- Adapter: `AGENTCTX_BIN=<bin> node --test adapters/opencode/test/plugin.test.mjs` (3 pass).
- Real OpenCode 1.19.6 + mock provider: `node tests/real/opencode_mock_provider.mjs` (ok).
- Real Codex 0.130 + mock provider: `node tests/real/codex_mock_provider.mjs` (ok, resume + checkpoint update of pre-existing task).
- Codex discovery probe: `node tests/real/codex_probe.mjs`.
- Benchmark: `./bin/agentctx.exe bench --root fixtures/shop --json`.
- Package validation: `agentctx validate --client {opencode,codex,antigravity} --path adapters/<c>`.

## Open items / not run
- Antigravity real `agy plugin validate/install` + skill/tool call: BLOCKED (`agy` CLI not installed). Contract validation passes; scenario in `docs/COMPATIBILITY.md`.
- Real paid-model natural prompt / cost comparison: NOT_RUN (no quota used; mock model providers only).
- macOS/Linux local runs: not executed here (CI workflow configured).
- OS-level random kill injection: crash recovery tested via simulated persisted crash state and idempotent replay.
