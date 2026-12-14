#!/bin/sh
set -eu

# Isolated release signing entrypoint.
# Run ONLY after scripts/package-release.sh (and all npm/vsce build tooling)
# has exited. Signs all 4 desktop update archives (+ optional binary deltas),
# 2 Linux CLI archives, and optional Android APK, emits update-<target>.json
# and detached update-<target>.json.sig files, and regenerates SHA256SUMS.txt.
#
# Usage:
#   scripts/sign-release.sh [--private-key-file /path/to/key] [--out-dir dist/release-v0.7.0]

cd "$(dirname "$0")/.."

default_make_var() {
    awk -v k="$1" '$1 == k && $2 == "?=" { print $3; exit }' Makefile 2>/dev/null || true
}

VERSION="${VERSION:-$(default_make_var VERSION)}"
VERSION="${VERSION:-0.7.0}"
OUT_DIR="${OUT_DIR:-}"
UPDATE_PUBLIC_KEY="${UPDATE_PUBLIC_KEY:-}"
UPDATE_FEED_BASE_URL="${UPDATE_FEED_BASE_URL:-https://github.com/SunneeYang/grove/releases/latest/download}"
UPDATE_FEED_BASE_URL="${UPDATE_FEED_BASE_URL%/}"
UPDATE_RELEASE_BASE_URL="${UPDATE_RELEASE_BASE_URL:-}"
UPDATE_PREV_FEED_BASE_URL="${UPDATE_PREV_FEED_BASE_URL-__UNSET__}"
UPDATE_DELTAS="${UPDATE_DELTAS:-3}"
ANDROID_APK="${ANDROID_APK:-}"
GROVE_ANDROID_CERT_SHA256="${GROVE_ANDROID_CERT_SHA256:-}"
CHANGELOG_PATH="${CHANGELOG_PATH:-CHANGELOG.md}"
KEY_FILE_ARG=""

while [ "$#" -gt 0 ]; do
    case "$1" in
        --private-key-file)
            if [ "$#" -lt 2 ]; then
                echo "error: --private-key-file requires a path" >&2
                exit 1
            fi
            KEY_FILE_ARG="$2"
            shift 2
            ;;
        --out-dir)
            if [ "$#" -lt 2 ]; then
                echo "error: --out-dir requires a path" >&2
                exit 1
            fi
            OUT_DIR="$2"
            shift 2
            ;;
        --version)
            if [ "$#" -lt 2 ]; then
                echo "error: --version requires a value" >&2
                exit 1
            fi
            VERSION="$2"
            shift 2
            ;;
        --android-apk)
            if [ "$#" -lt 2 ]; then
                echo "error: --android-apk requires a path" >&2
                exit 1
            fi
            ANDROID_APK="$2"
            shift 2
            ;;
        --expected-cert-sha256)
            if [ "$#" -lt 2 ]; then
                echo "error: --expected-cert-sha256 requires a digest" >&2
                exit 1
            fi
            GROVE_ANDROID_CERT_SHA256="$2"
            shift 2
            ;;
        *)
            echo "error: unknown argument: $1" >&2
            echo "usage: scripts/sign-release.sh [--private-key-file <path>] [--out-dir <dir>] [--version <ver>] [--android-apk <apk>] [--expected-cert-sha256 <hex>]" >&2
            exit 1
            ;;
    esac
done

OUT_DIR="${OUT_DIR:-dist/release-v${VERSION}}"
if [ -z "$UPDATE_RELEASE_BASE_URL" ]; then
    UPDATE_RELEASE_BASE_URL="https://github.com/SunneeYang/grove/releases/download/v${VERSION}"
fi
UPDATE_RELEASE_BASE_URL="${UPDATE_RELEASE_BASE_URL%/}"
if [ "$UPDATE_PREV_FEED_BASE_URL" = "__UNSET__" ]; then
    UPDATE_PREV_FEED_BASE_URL="${UPDATE_FEED_BASE_URL}"
fi
UPDATE_PREV_FEED_BASE_URL="${UPDATE_PREV_FEED_BASE_URL%/}"

if [ ! -d "$OUT_DIR" ]; then
    echo "error: release directory not found: $OUT_DIR (run scripts/package-release.sh first)" >&2
    exit 1
fi

SIGN_STAGE=""
KEY_FILE=""
KEY_TEMP_CREATED=0
cleanup() {
    if [ -n "$SIGN_STAGE" ]; then
        rm -rf "$SIGN_STAGE"
        SIGN_STAGE=""
    fi
}
trap cleanup EXIT INT TERM

SIGN_STAGE="$( (umask 077 && mktemp -d "${TMPDIR:-/tmp}/grove-sign.XXXXXX") )"

# Prefer an existing key file directly without creating any temporary plaintext copy.
if [ -n "$KEY_FILE_ARG" ]; then
    KEY_FILE="$KEY_FILE_ARG"
elif [ -n "${GROVE_UPDATE_PRIVATE_KEY_FILE:-}" ]; then
    KEY_FILE="$GROVE_UPDATE_PRIVATE_KEY_FILE"
elif [ -n "${GROVE_UPDATE_PRIVATE_KEY:-}" ]; then
    KEY_FILE="${SIGN_STAGE}/update.key"
    (umask 077 && printf '%s\n' "$GROVE_UPDATE_PRIVATE_KEY" > "$KEY_FILE")
    chmod 600 "$KEY_FILE"
    KEY_TEMP_CREATED=1
else
    echo "error: signing private key required (--private-key-file, GROVE_UPDATE_PRIVATE_KEY_FILE, or GROVE_UPDATE_PRIVATE_KEY)" >&2
    exit 1
fi

if [ ! -f "$KEY_FILE" ]; then
    echo "error: private key file not found: $KEY_FILE" >&2
    exit 1
fi

# Clear key environment variables before invoking go build so no child inherits secrets.
unset GROVE_UPDATE_PRIVATE_KEY GROVE_UPDATE_PRIVATE_KEY_FILE

SIGNER_BIN="${SIGN_STAGE}/grove-release"
echo "==> Building trusted grove-release signer..."
go build -o "$SIGNER_BIN" ./cmd/grove-release

derived_pub="$("$SIGNER_BIN" pubkey --private-key-file "$KEY_FILE")"
if [ -n "$UPDATE_PUBLIC_KEY" ] && [ "$UPDATE_PUBLIC_KEY" != "$derived_pub" ]; then
    echo "error: UPDATE_PUBLIC_KEY does not match signing private key" >&2
    exit 1
fi

sign_desktop_target() {
    target=$1
    archive="${OUT_DIR}/grove-update-v${VERSION}-${target}.tar.gz"
    if [ ! -f "$archive" ]; then
        echo "error: missing desktop update archive: $archive" >&2
        exit 1
    fi
    if [ -n "$UPDATE_PREV_FEED_BASE_URL" ]; then
        "$SIGNER_BIN" package \
            --target "$target" \
            --version "$VERSION" \
            --input "$archive" \
            --out-dir "$OUT_DIR" \
            --base-url "$UPDATE_RELEASE_BASE_URL" \
            --prev-manifest "${UPDATE_PREV_FEED_BASE_URL}/update-${target}.json" \
            --deltas "$UPDATE_DELTAS" \
            --changelog "$CHANGELOG_PATH" \
            --private-key-file "$KEY_FILE"
    else
        "$SIGNER_BIN" package \
            --target "$target" \
            --version "$VERSION" \
            --input "$archive" \
            --out-dir "$OUT_DIR" \
            --base-url "$UPDATE_RELEASE_BASE_URL" \
            --deltas "$UPDATE_DELTAS" \
            --changelog "$CHANGELOG_PATH" \
            --private-key-file "$KEY_FILE"
    fi
}

sign_linux_target() {
    target=$1
    archive="${OUT_DIR}/grove-cli-v${VERSION}-${target}.tar.gz"
    if [ ! -f "$archive" ]; then
        echo "error: missing Linux CLI archive: $archive" >&2
        exit 1
    fi
    "$SIGNER_BIN" package \
        --target "$target" \
        --version "$VERSION" \
        --input "$archive" \
        --out-dir "$OUT_DIR" \
        --base-url "$UPDATE_RELEASE_BASE_URL" \
        --changelog "$CHANGELOG_PATH" \
        --private-key-file "$KEY_FILE"
}

echo "==> Signing desktop update archives, deltas, manifests, and detached .sig files..."
for target in darwin-arm64 darwin-amd64 windows-amd64 windows-arm64; do
    sign_desktop_target "$target"
done

echo "==> Signing Linux CLI update manifests and detached .sig files..."
for target in linux-amd64 linux-arm64; do
    sign_linux_target "$target"
done

if [ -n "$ANDROID_APK" ]; then
    if [ ! -f "$ANDROID_APK" ]; then
        echo "error: ANDROID_APK not found: $ANDROID_APK" >&2
        exit 1
    fi
    echo "==> Verifying and signing Android update (android-arm64)..."
    if [ -n "$GROVE_ANDROID_CERT_SHA256" ]; then
        "$SIGNER_BIN" package \
            --target "android-arm64" \
            --version "$VERSION" \
            --input "$ANDROID_APK" \
            --out-dir "$OUT_DIR" \
            --base-url "$UPDATE_RELEASE_BASE_URL" \
            --expected-cert-sha256 "$GROVE_ANDROID_CERT_SHA256" \
            --changelog "$CHANGELOG_PATH" \
            --private-key-file "$KEY_FILE"
    else
        "$SIGNER_BIN" package \
            --target "android-arm64" \
            --version "$VERSION" \
            --input "$ANDROID_APK" \
            --out-dir "$OUT_DIR" \
            --base-url "$UPDATE_RELEASE_BASE_URL" \
            --changelog "$CHANGELOG_PATH" \
            --private-key-file "$KEY_FILE"
    fi
fi

if [ "$KEY_TEMP_CREATED" = "1" ]; then
    rm -f "$KEY_FILE"
fi

(
    cd "$OUT_DIR"
    rm -f SHA256SUMS.txt
    LC_ALL=C
    export LC_ALL
    set --
    for f in *; do
        if [ -f "$f" ] && [ "$f" != "SHA256SUMS.txt" ]; then
            set -- "$@" "$f"
        fi
    done
    shasum -a 256 "$@" > SHA256SUMS.txt
)

ls -lh "$OUT_DIR"
cat "${OUT_DIR}/SHA256SUMS.txt"
