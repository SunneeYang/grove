#!/usr/bin/env bash
set -euo pipefail

# Verifies and publishes all 4 platform VSIXs for sunneeyang.grove-git to
# VS Code Marketplace and/or Open VSX without ever persisting tokens.
#
# Usage:
#   scripts/publish-vscode.sh [--publish marketplace|openvsx|all] [--dir dist/release-v0.5.0] [--azure-credential]
#
# Environment variables (only required for matching --publish target):
#   VSCE_PAT  Personal Access Token for VS Code Marketplace (omit when using --azure-credential)
#   OVSX_PAT  Personal Access Token for Open VSX (open-vsx.org)

ROOT_DIR="$(cd "$(dirname "$0")/.." && pwd)"
EXT_DIR="$ROOT_DIR/extensions/vscode"
VERSION="${VERSION:-0.5.0}"
RELEASE_DIR="${RELEASE_DIR:-$ROOT_DIR/dist/release-v${VERSION}}"
PUBLISH_TARGET=""
AZURE_CREDENTIAL=0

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
    --azure-credential)
      AZURE_CREDENTIAL=1
      shift
      ;;
    -h|--help)
      sed -n '4,13p' "$0" | sed 's/^# \{0,1\}//'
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

if [ "$AZURE_CREDENTIAL" = "1" ] && [ "$PUBLISH_TARGET" != "marketplace" ] && [ "$PUBLISH_TARGET" != "all" ]; then
  echo "--azure-credential can only be used with --publish marketplace or all" >&2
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
  echo "Verification passed (dry check — nothing uploaded). Pass --publish marketplace|openvsx|all to upload."
  exit 0
fi

if [ "$PUBLISH_TARGET" = "marketplace" ] || [ "$PUBLISH_TARGET" = "all" ]; then
  if [ "$AZURE_CREDENTIAL" != "1" ] && [ -z "${VSCE_PAT:-}" ]; then
    echo "VSCE_PAT is not set (or pass --azure-credential). Refusing interactive prompt." >&2
    exit 1
  fi
fi

if [ "$PUBLISH_TARGET" = "openvsx" ] || [ "$PUBLISH_TARGET" = "all" ]; then
  if [ -z "${OVSX_PAT:-}" ]; then
    echo "OVSX_PAT is not set. Refusing interactive prompt." >&2
    exit 1
  fi
fi

if [ "$PUBLISH_TARGET" = "marketplace" ] || [ "$PUBLISH_TARGET" = "all" ]; then
  echo "==> Publishing 4 platform VSIXs to VS Code Marketplace (sunneeyang.grove-git v${VERSION})..."
  for f in "${VSIX_FILES[@]}"; do
    echo " -> $(basename "$f")"
    if [ "$AZURE_CREDENTIAL" = "1" ]; then
      env -u VSCE_PAT -u OVSX_PAT npx --yes @vscode/vsce publish --azure-credential --packagePath "$f"
    else
      env -u OVSX_PAT VSCE_PAT="$VSCE_PAT" npx --yes @vscode/vsce publish --packagePath "$f"
    fi
  done
fi

if [ "$PUBLISH_TARGET" = "openvsx" ] || [ "$PUBLISH_TARGET" = "all" ]; then
  OVSX_TIMEOUT_MS="${OVSX_TIMEOUT:-180000}"
  echo "==> Publishing 4 platform VSIXs to Open VSX (sunneeyang.grove-git v${VERSION}, timeout=${OVSX_TIMEOUT_MS}ms)..."
  for f in "${VSIX_FILES[@]}"; do
    echo " -> $(basename "$f")"
    attempt=1
    while true; do
      if env -u VSCE_PAT OVSX_PAT="$OVSX_PAT" OVSX_TIMEOUT="$OVSX_TIMEOUT_MS" NODE_USE_ENV_PROXY=1 \
        npx --yes ovsx --registryUrl https://open-vsx.org publish --skip-duplicate "$f"; then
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
