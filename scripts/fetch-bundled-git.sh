#!/bin/sh
set -eu

# Downloads and extracts a pinned, SHA-256-verified portable Git + Git LFS +
# Git Credential Manager bundle from desktop/dugite-native into <dest-dir>.
#
# Usage: scripts/fetch-bundled-git.sh <goos> <goarch> <dest-dir>

if [ "$#" -ne 3 ]; then
    echo "usage: $0 <darwin|windows> <amd64|arm64> <dest-dir>" >&2
    exit 1
fi

goos=$1
goarch=$2
dest=$3

cd "$(dirname "$0")/.."

DUGITE_TAG="${DUGITE_TAG:-v2.56.1}"
DUGITE_REV="${DUGITE_REV:-238326e}"
CACHE_DIR="${DUGITE_CACHE_DIR:-${XDG_CACHE_HOME:-$HOME/.cache}/grove/dugite}"

case "${goos}-${goarch}" in
    darwin-arm64)  platform="macOS-arm64" ;;
    darwin-amd64)  platform="macOS-x64" ;;
    windows-amd64) platform="windows-x64" ;;
    windows-arm64) platform="windows-arm64" ;;
    *)
        echo "unsupported bundled Git target: ${goos}-${goarch}" >&2
        exit 1
        ;;
esac

archive="dugite-native-${DUGITE_TAG}-${DUGITE_REV}-${platform}.tar.gz"
checksum="${archive}.sha256"
base_url="https://github.com/desktop/dugite-native/releases/download/${DUGITE_TAG}"

mkdir -p "$CACHE_DIR"

fetch_file() {
    name=$1
    out="${CACHE_DIR}/${name}"
    if [ -f "$out" ]; then
        return 0
    fi
    tmp="${out}.tmp.$$"
    rm -f "$tmp"
    if command -v gh >/dev/null 2>&1; then
        gh release download "$DUGITE_TAG" -R desktop/dugite-native -p "$name" -O "$tmp"
    else
        curl -fL --retry 3 -o "$tmp" "${base_url}/${name}"
    fi
    mv "$tmp" "$out"
}

fetch_file "$archive"
fetch_file "$checksum"

want=$(tr -d ' \r\n' < "${CACHE_DIR}/${checksum}")
if command -v shasum >/dev/null 2>&1; then
    got=$(shasum -a 256 "${CACHE_DIR}/${archive}" | awk '{print $1}')
else
    got=$(sha256sum "${CACHE_DIR}/${archive}" | awk '{print $1}')
fi

if [ "$want" != "$got" ]; then
    echo "SHA-256 mismatch for ${archive}: want ${want}, got ${got}" >&2
    rm -f "${CACHE_DIR}/${archive}"
    exit 1
fi

rm -rf "$dest"
mkdir -p "$dest"
tar -xzf "${CACHE_DIR}/${archive}" -C "$dest"

cat > "${dest}/THIRD_PARTY_GIT_NOTICE.txt" <<EOF
Grove Bundled Git Runtime Notice
================================

This distribution bundles a relocatable Git runtime packaged by
desktop/dugite-native (${DUGITE_TAG}, rev ${DUGITE_REV}, target ${platform}):
  https://github.com/desktop/dugite-native/releases/tag/${DUGITE_TAG}

Included components are executed as separate external processes (not linked into
Grove):
- Git (GNU General Public License v2.0): https://git-scm.com / https://github.com/git/git
- Git LFS (MIT License): https://git-lfs.com / https://github.com/git-lfs/git-lfs
- Git Credential Manager (MIT License): https://github.com/git-ecosystem/git-credential-manager
- dugite-native packaging (MIT License): https://github.com/desktop/dugite-native
EOF
