#!/usr/bin/env bash
set -euo pipefail

# Verifies and publishes all 4 platform VSIXs for sunneeyang.grove-git to
# VS Code Marketplace and/or Open VSX via GitHub Actions OIDC Trusted Publishing.
#
# Usage:
#   scripts/publish-vscode.sh [--publish marketplace|openvsx|all] [--dir dist/release-v0.5.0]

ROOT_DIR="$(cd "$(dirname "$0")/.." && pwd)"
EXT_DIR="$ROOT_DIR/extensions/vscode"
VERSION="${VERSION:-0.5.0}"
RELEASE_DIR="${RELEASE_DIR:-$ROOT_DIR/dist/release-v${VERSION}}"
PUBLISH_TARGET=""

while [ $# -gt 0 ]; do
  case "$1" in
    --publish)
      PUBLISH_TARGET="${2:-}"
      shift 2
      ;;
    --dir)
      RELEASE_DIR="${2:-}"
      shift 2
      ;;
    -h|--help)
      sed -n '4,8p' "$0" | sed 's/^# \{0,1\}//'
      exit 0
      ;;
    *)
      echo "Unknown argument: $1" >&2
      exit 1
      ;;
  esac
done

if [ -n "$PUBLISH_TARGET" ] && [ "$PUBLISH_TARGET" != "marketplace" ] && [ "$PUBLISH_TARGET" != "openvsx" ] && [ "$PUBLISH_TARGET" != "all" ]; then
  echo "Invalid --publish target: $PUBLISH_TARGET (expected marketplace, openvsx, or all)" >&2
  exit 1
fi

node -e '
const fs = require("node:fs");
const pkg = JSON.parse(fs.readFileSync(process.argv[1], "utf8"));
const lock = JSON.parse(fs.readFileSync(process.argv[2], "utf8"));
const want = process.argv[3];
if (pkg.publisher !== "sunneeyang" || pkg.name !== "grove-git") {
  throw new Error(`Expected extension ID sunneeyang.grove-git, got ${pkg.publisher}.${pkg.name}`);
}
if (pkg.version !== want) {
  throw new Error(`package.json version (${pkg.version}) != VERSION (${want})`);
}
if (lock.version !== want || lock.packages?.[""]?.version !== want) {
  throw new Error(`package-lock.json version mismatch with ${want}`);
}
' "$EXT_DIR/package.json" "$EXT_DIR/package-lock.json" "$VERSION"

TARGETS=(darwin-arm64 darwin-x64 win32-x64 win32-arm64)
VSIX_FILES=()
for target in "${TARGETS[@]}"; do
  f="$RELEASE_DIR/grove-vscode-v${VERSION}-${target}.vsix"
  if [ ! -f "$f" ]; then
    echo "Missing VSIX: $f (run make release first)" >&2
    exit 1
  fi
  VSIX_FILES+=("$f")
done

if [ -f "$RELEASE_DIR/SHA256SUMS.txt" ]; then
  echo "==> Verifying VSIX SHA-256 checksums..."
  (
    cd "$RELEASE_DIR"
    grep 'grove-vscode-v' SHA256SUMS.txt | shasum -a 256 -c -
  )
fi

if [ -z "$PUBLISH_TARGET" ]; then
  echo "Verification passed (dry check — nothing uploaded). Pass --publish marketplace|openvsx|all in GitHub Actions to upload."
  exit 0
fi

if [ -z "${ACTIONS_ID_TOKEN_REQUEST_URL:-}" ] || [ -z "${ACTIONS_ID_TOKEN_REQUEST_TOKEN:-}" ]; then
  echo "Trusted publishing requires GitHub Actions OIDC env vars (ACTIONS_ID_TOKEN_REQUEST_URL/TOKEN; grant permissions: id-token: write)." >&2
  exit 1
fi

if [ "$PUBLISH_TARGET" = "marketplace" ] || [ "$PUBLISH_TARGET" = "all" ]; then
  echo "==> Publishing 4 platform VSIXs to VS Code Marketplace via OIDC (sunneeyang.grove-git v${VERSION})..."
  for f in "${VSIX_FILES[@]}"; do
    echo " -> $(basename "$f")"
    env -u VSCE_PAT -u OVSX_PAT npx --yes @vscode/vsce publish --oidc --skip-duplicate --packagePath "$f"
  done
fi

if [ "$PUBLISH_TARGET" = "openvsx" ] || [ "$PUBLISH_TARGET" = "all" ]; then
  OVSX_TIMEOUT_MS="${OVSX_TIMEOUT:-180000}"
  echo "==> Publishing 4 platform VSIXs to Open VSX via OIDC (sunneeyang.grove-git v${VERSION}, timeout=${OVSX_TIMEOUT_MS}ms)..."
  for f in "${VSIX_FILES[@]}"; do
    echo " -> $(basename "$f")"
    attempt=1
    while true; do
      if env -u VSCE_PAT -u OVSX_PAT OVSX_TIMEOUT="$OVSX_TIMEOUT_MS" NODE_USE_ENV_PROXY=1 \
        npx --yes ovsx --registryUrl https://open-vsx.org publish --trusted-publishing --skip-duplicate "$f"; then
        break
      fi
      if [ "$attempt" -ge 3 ]; then
        echo "Failed publishing $(basename "$f") after $attempt attempts." >&2
        exit 1
      fi
      delay=$((attempt * 10))
      echo "    transient error, retrying in ${delay}s (attempt $((attempt + 1))/3)..." >&2
      sleep "$delay"
      attempt=$((attempt + 1))
    done
    sleep 3
  done
fi

echo "==> Publish commands completed for sunneeyang.grove-git v${VERSION}."
