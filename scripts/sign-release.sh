#!/bin/sh
set -eu

# Isolated release signing entrypoint.
# Run ONLY after scripts/package-release.sh (and all npm/vsce build tooling)
# has exited. Requires a trusted prebuilt grove-release executable outside the
# build checkout (--signer-bin / GROVE_SIGNER_BIN) or a separate clean trusted
# checkout (--trusted-source / GROVE_TRUSTED_SOURCE), and verifies
# BUILD_PROVENANCE.json (embedded public key + SHA-256 of every unsigned update
# archive) BEFORE provisioning the signing private key.
#
# Usage:
#   scripts/sign-release.sh --signer-bin /trusted/grove-release \
#       [--private-key-file /path/to/key] [--out-dir dist/release-v0.7.0] \
#       [--provenance /path/to/BUILD_PROVENANCE.json]

cd "$(dirname "$0")/.."
BUILD_CHECKOUT="$(pwd -P)"

default_make_var() {
    awk -v k="$1" '$1 == k && $2 == "?=" { print $3; exit }' Makefile 2>/dev/null || true
}

resolve_physical_path() {
    target=$1
    if [ -d "$target" ]; then
        (cd "$target" && pwd -P)
        return
    fi
    dir=$(dirname "$target")
    base=$(basename "$target")
    dir=$(cd "$dir" && pwd -P)
    target="${dir}/${base}"
    hops=0
    while [ -L "$target" ]; do
        hops=$((hops + 1))
        if [ "$hops" -gt 40 ]; then
            echo "error: symlink loop resolving path: $1" >&2
            return 1
        fi
        link=$(readlink "$target")
        case "$link" in
            /*) target="$link" ;;
            *) target="${dir}/${link}" ;;
        esac
        dir=$(dirname "$target")
        base=$(basename "$target")
        dir=$(cd "$dir" && pwd -P)
        target="${dir}/${base}"
    done
    printf '%s\n' "$target"
}

path_is_inside() {
    cand=$1
    root=$2
    case "$cand" in
        "$root"|"$root"/*) return 0 ;;
        *) return 1 ;;
    esac
}

VERSION="${VERSION:-$(default_make_var VERSION)}"
VERSION="${VERSION:-0.7.0}"
OUT_DIR="${OUT_DIR:-}"
PROVENANCE_FILE="${PROVENANCE:-}"
SIGNER_BIN_ARG="${GROVE_SIGNER_BIN:-}"
TRUSTED_SOURCE_ARG="${GROVE_TRUSTED_SOURCE:-}"
UPDATE_PUBLIC_KEY="${UPDATE_PUBLIC_KEY:-}"
UPDATE_FEED_BASE_URL="${UPDATE_FEED_BASE_URL:-https://github.com/SunneeYang/grove/releases/latest/download}"
UPDATE_FEED_BASE_URL="${UPDATE_FEED_BASE_URL%/}"
UPDATE_RELEASE_BASE_URL="${UPDATE_RELEASE_BASE_URL:-}"
UPDATE_PREV_FEED_BASE_URL="${UPDATE_PREV_FEED_BASE_URL-__UNSET__}"
UPDATE_DELTAS="${UPDATE_DELTAS:-3}"
ANDROID_APK="${ANDROID_APK:-}"
GROVE_ANDROID_CERT_SHA256="${GROVE_ANDROID_CERT_SHA256:-}"
GROVE_ANDROID_VERSION_CODE="${GROVE_ANDROID_VERSION_CODE:-}"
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
        --signer-bin)
            if [ "$#" -lt 2 ]; then
                echo "error: --signer-bin requires a path" >&2
                exit 1
            fi
            SIGNER_BIN_ARG="$2"
            shift 2
            ;;
        --trusted-source)
            if [ "$#" -lt 2 ]; then
                echo "error: --trusted-source requires a directory" >&2
                exit 1
            fi
            TRUSTED_SOURCE_ARG="$2"
            shift 2
            ;;
        --provenance)
            if [ "$#" -lt 2 ]; then
                echo "error: --provenance requires a path" >&2
                exit 1
            fi
            PROVENANCE_FILE="$2"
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
        --expected-version-code)
            if [ "$#" -lt 2 ]; then
                echo "error: --expected-version-code requires an integer" >&2
                exit 1
            fi
            GROVE_ANDROID_VERSION_CODE="$2"
            shift 2
            ;;
        *)
            echo "error: unknown argument: $1" >&2
            echo "usage: scripts/sign-release.sh (--signer-bin <path> | --trusted-source <dir>) [--provenance <path>] [--private-key-file <path>] [--out-dir <dir>] [--version <ver>] [--android-apk <apk> --expected-cert-sha256 <hex>]" >&2
            exit 1
            ;;
    esac
done

OUT_DIR="${OUT_DIR:-dist/release-v${VERSION}}"
if [ -z "$PROVENANCE_FILE" ]; then
    PROVENANCE_FILE="${OUT_DIR}/BUILD_PROVENANCE.json"
fi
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
ABS_OUT_DIR="$(resolve_physical_path "$OUT_DIR")"

if [ ! -f "$PROVENANCE_FILE" ]; then
    echo "error: BUILD_PROVENANCE.json not found: $PROVENANCE_FILE (run scripts/package-release.sh first)" >&2
    exit 1
fi

if [ -n "$ANDROID_APK" ]; then
    if [ ! -f "$ANDROID_APK" ]; then
        echo "error: ANDROID_APK not found: $ANDROID_APK" >&2
        exit 1
    fi
    if [ -z "$GROVE_ANDROID_CERT_SHA256" ]; then
        echo "error: --expected-cert-sha256 (or GROVE_ANDROID_CERT_SHA256) is required when signing an Android APK" >&2
        exit 1
    fi
fi

# Validate trusted signing boundary BEFORE touching or provisioning the private key.
if [ -n "$SIGNER_BIN_ARG" ] && [ -n "$TRUSTED_SOURCE_ARG" ]; then
    echo "error: --signer-bin and --trusted-source are mutually exclusive" >&2
    exit 1
fi
if [ -z "$SIGNER_BIN_ARG" ] && [ -z "$TRUSTED_SOURCE_ARG" ]; then
    echo "error: trusted signer required: pass --signer-bin <path> (GROVE_SIGNER_BIN) or --trusted-source <clean-checkout> (GROVE_TRUSTED_SOURCE) outside the build checkout" >&2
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

SIGNER_BIN=""
if [ -n "$SIGNER_BIN_ARG" ]; then
    if [ ! -f "$SIGNER_BIN_ARG" ] || [ ! -x "$SIGNER_BIN_ARG" ]; then
        echo "error: --signer-bin must be an executable file: $SIGNER_BIN_ARG" >&2
        exit 1
    fi
    SIGNER_REAL="$(resolve_physical_path "$SIGNER_BIN_ARG")"
    if path_is_inside "$SIGNER_REAL" "$BUILD_CHECKOUT"; then
        echo "error: refusing --signer-bin inside build checkout: $SIGNER_BIN_ARG" >&2
        exit 1
    fi
    if path_is_inside "$SIGNER_REAL" "$ABS_OUT_DIR"; then
        echo "error: refusing --signer-bin inside release output directory: $SIGNER_BIN_ARG" >&2
        exit 1
    fi
    SIGNER_BIN="$SIGNER_REAL"
else
    if [ ! -d "$TRUSTED_SOURCE_ARG" ] || [ ! -d "${TRUSTED_SOURCE_ARG}/cmd/grove-release" ]; then
        echo "error: --trusted-source must be a clean Grove checkout containing cmd/grove-release: $TRUSTED_SOURCE_ARG" >&2
        exit 1
    fi
    TRUSTED_REAL="$(resolve_physical_path "$TRUSTED_SOURCE_ARG")"
    if path_is_inside "$TRUSTED_REAL" "$BUILD_CHECKOUT" || path_is_inside "$BUILD_CHECKOUT" "$TRUSTED_REAL"; then
        echo "error: refusing --trusted-source overlapping build checkout: $TRUSTED_SOURCE_ARG" >&2
        exit 1
    fi
    if path_is_inside "$TRUSTED_REAL" "$ABS_OUT_DIR"; then
        echo "error: refusing --trusted-source inside release output directory: $TRUSTED_SOURCE_ARG" >&2
        exit 1
    fi
    SIGN_STAGE="$( (umask 077 && mktemp -d "${TMPDIR:-/tmp}/grove-sign.XXXXXX") )"
    SIGNER_BIN="${SIGN_STAGE}/grove-release"
    echo "==> Building trusted grove-release signer from clean source checkout..."
    (
        unset GROVE_UPDATE_PRIVATE_KEY GROVE_UPDATE_PRIVATE_KEY_FILE
        cd "$TRUSTED_REAL"
        CGO_ENABLED=0 go build -trimpath -o "$SIGNER_BIN" ./cmd/grove-release
    )
fi

# Verify BUILD_PROVENANCE.json (embedded public key + SHA-256 of every unsigned
# update archive) BEFORE reading or provisioning the private signing key.
PROVENANCE_PUB="$("$SIGNER_BIN" provenance \
    --verify "$PROVENANCE_FILE" \
    --version "$VERSION" \
    --expected-public-key "$UPDATE_PUBLIC_KEY" \
    --dir "$OUT_DIR" \
    "grove-update-v${VERSION}-darwin-arm64.tar.gz" \
    "grove-update-v${VERSION}-darwin-amd64.tar.gz" \
    "grove-update-v${VERSION}-windows-amd64.tar.gz" \
    "grove-update-v${VERSION}-windows-arm64.tar.gz" \
    "grove-cli-v${VERSION}-linux-amd64.tar.gz" \
    "grove-cli-v${VERSION}-linux-arm64.tar.gz")"

# Provision the private key only after the signer boundary and provenance pass.
if [ -z "$SIGN_STAGE" ]; then
    SIGN_STAGE="$( (umask 077 && mktemp -d "${TMPDIR:-/tmp}/grove-sign.XXXXXX") )"
fi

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

# Clear key environment variables so no child inherits ambient secrets.
unset GROVE_UPDATE_PRIVATE_KEY GROVE_UPDATE_PRIVATE_KEY_FILE

derived_pub="$("$SIGNER_BIN" pubkey --private-key-file "$KEY_FILE")"
if [ "$PROVENANCE_PUB" != "$derived_pub" ]; then
    echo "error: signing private key does not match BUILD_PROVENANCE.json update_public_key" >&2
    exit 1
fi
if [ -n "$UPDATE_PUBLIC_KEY" ] && [ "$UPDATE_PUBLIC_KEY" != "$derived_pub" ]; then
    echo "error: UPDATE_PUBLIC_KEY does not match signing private key" >&2
    exit 1
fi

sign_desktop_target() {
    target=$1
    asset="grove-update-v${VERSION}-${target}.tar.gz"
    archive="${OUT_DIR}/${asset}"
    if [ ! -f "$archive" ]; then
        echo "error: missing desktop update archive: $archive" >&2
        exit 1
    fi
    expected_sha="$("$SIGNER_BIN" provenance --hash "$PROVENANCE_FILE" --artifact "$asset")"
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
            --expected-sha256 "$expected_sha" \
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
            --expected-sha256 "$expected_sha" \
            --private-key-file "$KEY_FILE"
    fi
}

sign_linux_target() {
    target=$1
    asset="grove-cli-v${VERSION}-${target}.tar.gz"
    archive="${OUT_DIR}/${asset}"
    if [ ! -f "$archive" ]; then
        echo "error: missing Linux CLI archive: $archive" >&2
        exit 1
    fi
    expected_sha="$("$SIGNER_BIN" provenance --hash "$PROVENANCE_FILE" --artifact "$asset")"
    "$SIGNER_BIN" package \
        --target "$target" \
        --version "$VERSION" \
        --input "$archive" \
        --out-dir "$OUT_DIR" \
        --base-url "$UPDATE_RELEASE_BASE_URL" \
        --changelog "$CHANGELOG_PATH" \
        --expected-sha256 "$expected_sha" \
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
    echo "==> Verifying and signing Android update (android-arm64)..."
    if [ -n "$GROVE_ANDROID_VERSION_CODE" ]; then
        "$SIGNER_BIN" package \
            --target "android-arm64" \
            --version "$VERSION" \
            --input "$ANDROID_APK" \
            --out-dir "$OUT_DIR" \
            --base-url "$UPDATE_RELEASE_BASE_URL" \
            --expected-cert-sha256 "$GROVE_ANDROID_CERT_SHA256" \
            --expected-version-code "$GROVE_ANDROID_VERSION_CODE" \
            --changelog "$CHANGELOG_PATH" \
            --private-key-file "$KEY_FILE"
    else
        "$SIGNER_BIN" package \
            --target "android-arm64" \
            --version "$VERSION" \
            --input "$ANDROID_APK" \
            --out-dir "$OUT_DIR" \
            --base-url "$UPDATE_RELEASE_BASE_URL" \
            --expected-cert-sha256 "$GROVE_ANDROID_CERT_SHA256" \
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
