#!/usr/bin/env bash
set -euo pipefail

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
#   universal    (bundles darwin-arm64, darwin-x64, win32-x64, win32-arm64 into one VSIX)

ROOT_DIR="$(cd "$(dirname "$0")/.." && pwd)"
EXT_DIR="$ROOT_DIR/extensions/vscode"
DIST_DIR="${OUT_DIR:-$ROOT_DIR/dist}"
VERSION="${VERSION:-0.5.0}"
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

build_sidecar() {
  local goos="$1" goarch="$2" node_dir="$3" bin_name="$4"
  echo "==> Building Grove sidecar binary for ${goos}/${goarch}..."
  mkdir -p "$EXT_DIR/bin/$node_dir"
  (
    cd "$ROOT_DIR"
    GOOS="$goos" GOARCH="$goarch" CGO_ENABLED=0 \
      go build -trimpath -tags "$GRAMMAR_TAGS" -ldflags="-s -w" \
      -o "$EXT_DIR/bin/$node_dir/$bin_name" ./cmd/grove
  )
  if [ "$goos" != "windows" ]; then
    chmod +x "$EXT_DIR/bin/$node_dir/$bin_name"
  fi
}

rm -rf "$EXT_DIR/bin"
mkdir -p "$DIST_DIR"

VSCE_TARGET_ARGS=()
case "$TARGET" in
  universal)
    build_sidecar darwin  arm64 darwin-arm64 grove
    build_sidecar darwin  amd64 darwin-x64   grove
    build_sidecar windows amd64 win32-x64    grove.exe
    build_sidecar windows arm64 win32-arm64  grove.exe
    ;;
  darwin-arm64)
    build_sidecar darwin arm64 darwin-arm64 grove
    VSCE_TARGET_ARGS=(--target "$TARGET")
    ;;
  darwin-x64)
    build_sidecar darwin amd64 darwin-x64 grove
    VSCE_TARGET_ARGS=(--target "$TARGET")
    ;;
  win32-x64)
    build_sidecar windows amd64 win32-x64 grove.exe
    VSCE_TARGET_ARGS=(--target "$TARGET")
    ;;
  win32-arm64)
    build_sidecar windows arm64 win32-arm64 grove.exe
    VSCE_TARGET_ARGS=(--target "$TARGET")
    ;;
  linux-x64)
    build_sidecar linux amd64 linux-x64 grove
    VSCE_TARGET_ARGS=(--target "$TARGET")
    ;;
  linux-arm64)
    build_sidecar linux arm64 linux-arm64 grove
    VSCE_TARGET_ARGS=(--target "$TARGET")
    ;;
  *)
    echo "Unsupported VS Code target: $TARGET" >&2
    exit 1
    ;;
esac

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
    ${VSCE_TARGET_ARGS[@]+"${VSCE_TARGET_ARGS[@]}"} \
    --no-dependencies \
    --out "$OUT_VSIX"
)

rm -rf "$EXT_DIR/bin"
ls -lh "$OUT_VSIX"
