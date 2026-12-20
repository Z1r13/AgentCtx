# Benchmark and measurement report

## What was measured (local, deterministic)

Command (reproducible):

```powershell
./bin/agentctx.exe bench --root fixtures/shop --json
```

Environment: Windows 11 x64, fixture `fixtures/shop` (5 files, 6151 bytes total:
`package.json`, `src/import/csv.mjs`, `src/import/index.mjs`, `src/repository.mjs`,
`tests/import/import.test.mjs`).

| Measurement | Bytes | Est. tokens (`ceil(bytes/4)`) | Time |
|---|---:|---:|---:|
| Baseline: read all 5 fixture files | 6151 | 1538 | — |
| `resume` (cold, no task) JSON / text | 297 | 75 | ~0 ms |
| `resume` (active task) JSON / text | 838 / 455 | 210 / 114 | 57 ms |
| `inspect --query validateRow` (warm index) JSON | 3201 | — | 167 ms |
| `inspect --symbol validateRow` JSON / text | 1235 / 922 | 309 / 231 | 623 ms |
| `resume` + `inspect` text combined | 1377 | 345 | — |
| Ratio vs full-file baseline (text combined) | **4.47× smaller** | **4.46× fewer est. tokens** | — |

Notes:
- `tokens_estimate = ceil(bytes/4)` is a **deterministic estimate**, not a provider
  tokenizer; `bench` labels it as such. Tool output size is not the model's total
  token usage.
- First `inspect` includes lazy index creation; warm timings are lower.
- The benchmark measures **controlled output size only**. It does not measure model
  behavior, reasoning tokens, cache usage, money, or success rate.

## Real-model evaluation (NOT_RUN)

No paid LLM quota was used and no real model was called. The full §13 comparison
(baseline A / project-instruction B / plugin empty C / plugin with accumulated
memory D across task series: simple edit, bugfix, multi-module change, long log,
interruption recovery, stale knowledge, branch switch, cross-client handoff) is
**NOT_RUN**. Therefore no claim is made that AgentCtx reduces total model cost.

What is available:
- Deterministic local tests for recovery, freshness, idempotency, concurrency,
  budget behavior, and portability (`go test ./...`).
- Real-client transport/behavior probes using isolated **mock model providers**
  (real OpenCode 1.19.6 and real Codex CLI 0.130.0-alpha.5); these prove plugin
  discovery, tool exposure and core execution, not model cost.
- A harness foundation: `agentctx bench` and `tests/real/*.mjs`; real-model runs can
  be added by pointing a client at a real provider with the same fixture and checks.

## Criteria fixed before measurement

For the local output-size benchmark: same fixture, same initial state (fresh
project copy), same operations; compare bytes of reading all fixture files vs the
text returned by `resume` + `inspect --symbol validateRow`. Failure/quality metrics
of the fixture (`node --test tests/import/import.test.mjs`, 5 tests) are tracked
separately by `agentctx verify --profile tests`.
