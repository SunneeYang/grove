#!/usr/bin/env bash
set -euo pipefail

if [ -n "${GROVE_UPDATE_PRIVATE_KEY:-}" ] || [ -n "${GROVE_UPDATE_PRIVATE_KEY_FILE:-}" ]; then
  echo "error: scripts/package-vscode.sh refuses to run when GROVE_UPDATE_PRIVATE_KEY or GROVE_UPDATE_PRIVATE_KEY_FILE is set." >&2
  echo "Unset update signing secrets before running npm/vsce build tooling." >&2
  exit 1
fi

# Packages the Grove VS Code extension (.vsix) for a target platform with the
# matching pure-Go `grove` sidecar binary bundled under bin/<platform>-<arch>/.
#
# Usage:
#   scripts/package-vscode.sh [target]
# Targets:
#   darwin-arm64 (default on Apple Silicon)
#   darwin-x64   (default on Intel macOS)
#   win32-x64
#   win32-arm64

ROOT_DIR="$(cd "$(dirname "$0")/.." && pwd)"
EXT_DIR="$ROOT_DIR/extensions/vscode"
DIST_DIR="${OUT_DIR:-$ROOT_DIR/dist}"
default_make_var() {
  awk -v k="$1" '$1 == k && $2 == "?=" { print $3; exit }' "$ROOT_DIR/Makefile" 2>/dev/null || true
}
VERSION="${VERSION:-$(default_make_var VERSION)}"
VERSION="${VERSION:-0.8.2}"
BUILD_NUMBER="${BUILD_NUMBER:-$(default_make_var BUILD_NUMBER)}"
BUILD_NUMBER="${BUILD_NUMBER:-11}"
SKIP_WEB_BUILD="${SKIP_WEB_BUILD:-0}"
GRAMMAR_TAGS="${GRAMMAR_TAGS:-grammar_subset gotreesitter_no_copyleft grammar_subset_bash grammar_subset_c grammar_subset_c_sharp grammar_subset_cpp grammar_subset_css grammar_subset_go grammar_subset_html grammar_subset_javascript grammar_subset_json grammar_subset_lua grammar_subset_proto grammar_subset_python grammar_subset_rust grammar_subset_sql grammar_subset_toml grammar_subset_tsx grammar_subset_typescript grammar_subset_yaml}"

default_target() {
  local os arch
  os="$(uname -s)"
  arch="$(uname -m)"
  case "$os:$arch" in
    Darwin:arm64) echo "darwin-arm64" ;;
    Darwin:x86_64) echo "darwin-x64" ;;
    Linux:aarch64|Linux:arm64) echo "linux-arm64" ;;
    Linux:x86_64) echo "linux-x64" ;;
    *) echo "darwin-arm64" ;;
  esac
}

TARGET="${1:-$(default_target)}"

case "$TARGET" in
  darwin-arm64)
    GOOS=darwin; GOARCH=arm64; NODE_DIR="darwin-arm64"; BIN_NAME="grove"
    ;;
  darwin-x64)
    GOOS=darwin; GOARCH=amd64; NODE_DIR="darwin-x64"; BIN_NAME="grove"
    ;;
  win32-x64)
    GOOS=windows; GOARCH=amd64; NODE_DIR="win32-x64"; BIN_NAME="grove.exe"
    ;;
  win32-arm64)
    GOOS=windows; GOARCH=arm64; NODE_DIR="win32-arm64"; BIN_NAME="grove.exe"
    ;;
  linux-x64)
    GOOS=linux; GOARCH=amd64; NODE_DIR="linux-x64"; BIN_NAME="grove"
    ;;
  linux-arm64)
    GOOS=linux; GOARCH=arm64; NODE_DIR="linux-arm64"; BIN_NAME="grove"
    ;;
  *)
    echo "Unsupported VS Code target: $TARGET" >&2
    exit 1
    ;;
esac

echo "==> Building Grove sidecar binary for $GOOS/$GOARCH..."
rm -rf "$EXT_DIR/bin"
mkdir -p "$EXT_DIR/bin/$NODE_DIR" "$DIST_DIR"
(
  cd "$ROOT_DIR"
  GOOS="$GOOS" GOARCH="$GOARCH" CGO_ENABLED=0 \
    go build -trimpath -tags "$GRAMMAR_TAGS" \
    -ldflags="-s -w -X grove/internal/buildinfo.Version=${VERSION} -X grove/internal/buildinfo.BuildNumber=${BUILD_NUMBER}" \
    -o "$EXT_DIR/bin/$NODE_DIR/$BIN_NAME" ./cmd/grove
)
if [ "$GOOS" != "windows" ]; then
  chmod +x "$EXT_DIR/bin/$NODE_DIR/$BIN_NAME"
fi

if [ "$SKIP_WEB_BUILD" != "1" ]; then
  echo "==> Building Extension Host and React 19 Webview..."
  if [ ! -d "$EXT_DIR/node_modules" ]; then
    npm --prefix "$EXT_DIR" ci
  fi
  if [ ! -d "$EXT_DIR/webview/node_modules" ]; then
    npm --prefix "$EXT_DIR/webview" ci
  fi
  npm --prefix "$EXT_DIR" run build
fi

OUT_VSIX="$DIST_DIR/grove-vscode-v${VERSION}-${TARGET}.vsix"
rm -f "$OUT_VSIX"

echo "==> Packaging VSIX -> $OUT_VSIX"
(
  cd "$EXT_DIR"
  npx --yes @vscode/vsce package \
    --target "$TARGET" \
    --no-dependencies \
    --out "$OUT_VSIX"
)

rm -rf "$EXT_DIR/bin"
ls -lh "$OUT_VSIX"
