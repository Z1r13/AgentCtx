#!/usr/bin/env sh
# Real-client verification probes (POSIX). Requires built bin/agentctx and node.
set -eu
REPO=$(CDPATH= cd -- "$(dirname -- "$0")/.." && pwd)
cd "$REPO"
[ -x bin/agentctx ] || { echo "Run scripts/build.sh first (bin/agentctx missing)"; exit 1; }
echo "==> OpenCode probe (isolated mock model provider)"
node tests/real/opencode_mock_provider.mjs
echo "==> Codex probe (isolated mock model provider)"
if [ -x "${CODEX_BIN:-/nonexistent}" ] || command -v codex >/dev/null 2>&1; then
  node tests/real/codex_mock_provider.mjs
else
  echo "codex CLI not installed: NOT_RUN"
fi
echo "==> Antigravity probe"
if command -v agy >/dev/null 2>&1; then
  agy plugin validate --strict adapters/antigravity
else
  echo "agy CLI not installed: NOT_RUN (contract validation only)"
fi
