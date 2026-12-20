#!/usr/bin/env sh
# Reproducible build + test + package for the current platform (POSIX).
set -eu
REPO=$(CDPATH= cd -- "$(dirname -- "$0")/.." && pwd)
cd "$REPO"
VERSION=1.0.0
GOOS=$(go env GOOS)
GOARCH=$(go env GOARCH)
TARGET="$GOOS-$GOARCH"
EXE=agentctx
[ "$GOOS" = "windows" ] && EXE=agentctx.exe

echo "==> go test ./..."
go test ./... -count=1

echo "==> go build"
mkdir -p bin
go build -trimpath -o "bin/$EXE" ./cmd/agentctx

echo "==> adapter contract tests"
AGENTCTX_BIN="$REPO/bin/$EXE" node --test adapters/opencode/test/plugin.test.mjs

echo "==> validate packages"
for client in opencode codex antigravity; do
  "bin/$EXE" validate --client "$client" --path "adapters/$client" --json >/dev/null
done

echo "==> assemble dist"
BUNDLE="dist/agentctx-$VERSION-$TARGET"
rm -rf "$BUNDLE"
mkdir -p "$BUNDLE/bin" "$BUNDLE/adapters" "$BUNDLE/skills" dist/packages
cp "bin/$EXE" "$BUNDLE/bin/$EXE"
cp LICENSE README.md THIRD_PARTY_NOTICES.md "$BUNDLE/"
cp -R adapters/opencode adapters/codex adapters/antigravity "$BUNDLE/adapters/"
cp -R skills/agentctx skills/research "$BUNDLE/skills/"
cp -R fixtures "$BUNDLE/fixtures"
cp -R docs "$BUNDLE/docs"
find "$BUNDLE" -type d -path '*/.ai/local' -prune -exec rm -rf {} +

if command -v zip >/dev/null 2>&1; then
  for client in opencode codex antigravity; do
    rm -f "dist/packages/agentctx-$client-$VERSION.zip"
    (cd "adapters/$client" && zip -qr "$REPO/dist/packages/agentctx-$client-$VERSION.zip" .)
  done
  rm -f "dist/packages/agentctx-core-$VERSION-$TARGET.zip"
  (cd "$BUNDLE" && zip -qr "$REPO/dist/packages/agentctx-core-$VERSION-$TARGET.zip" .)
else
  echo "zip not found; skipping archives"
fi

# Checksums (portable: sha256sum on Linux, shasum on macOS).
if command -v sha256sum >/dev/null 2>&1; then
  (cd dist && find "agentctx-$VERSION-$TARGET" packages -type f ! -name SHA256SUMS.txt -print0 | sort -z | xargs -0 sha256sum > SHA256SUMS.txt)
  cp dist/SHA256SUMS.txt "$BUNDLE/SHA256SUMS.txt"
elif command -v shasum >/dev/null 2>&1; then
  (cd dist && find "agentctx-$VERSION-$TARGET" packages -type f ! -name SHA256SUMS.txt -print0 | sort -z | xargs -0 shasum -a 256 > SHA256SUMS.txt)
  cp dist/SHA256SUMS.txt "$BUNDLE/SHA256SUMS.txt"
fi

echo "Built: $BUNDLE"
ls -la dist/packages 2>/dev/null || true
