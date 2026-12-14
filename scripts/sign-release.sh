#!/bin/sh
set -eu

# Trusted-host release signing wrapper.
# Run ONLY from a separate trusted host/checkout — NEVER from the build
# checkout. Prefer invoking the external prebuilt binary directly:
#   /trusted/grove-release sign-release --out-dir <dir> --provenance <path> \
#       --provenance-sha256 <64-hex> --changelog /path/to/trusted/CHANGELOG.md \
#       --prev-manifest-base https://github.com/SunneeYang/grove/releases/latest/download \
#       --private-key-file <key>

# Capture and immediately clear ambient key/Make environment variables so no
# child process (git, go build, shasum, grove-release) ever inherits them.
SAVED_PRIVATE_KEY="${GROVE_UPDATE_PRIVATE_KEY:-}"
SAVED_PRIVATE_KEY_FILE="${GROVE_UPDATE_PRIVATE_KEY_FILE:-}"
unset PRIVATE_KEY_FILE MAKEFLAGS MAKEOVERRIDES GROVE_UPDATE_PRIVATE_KEY GROVE_UPDATE_PRIVATE_KEY_FILE

SCRIPT_REPO="$(cd "$(dirname "$0")/.." && pwd -P)"

sha256_file() {
    if command -v shasum >/dev/null 2>&1; then
        shasum -a 256 "$1" | awk '{print $1}'
    else
        sha256sum "$1" | awk '{print $1}'
    fi
}

normalize_hex_exact() {
    raw=$1
    want_len=$2
    val=$(printf '%s' "$raw" | tr 'A-F' 'a-f')
    case "$val" in
        *[!0-9a-f]*) return 1 ;;
    esac
    if [ "${#val}" -ne "$want_len" ]; then
        return 1
    fi
    printf '%s\n' "$val"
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

VERSION="${VERSION:-}"
OUT_DIR="${OUT_DIR:-}"
PROVENANCE_FILE="${PROVENANCE:-}"
PROVENANCE_SHA256_ARG="${GROVE_PROVENANCE_SHA256:-}"
SIGNER_BIN_ARG="${GROVE_SIGNER_BIN:-}"
TRUSTED_SOURCE_ARG="${GROVE_TRUSTED_SOURCE:-}"
TRUSTED_REV_ARG="${GROVE_TRUSTED_REV:-}"
UPDATE_PUBLIC_KEY="${UPDATE_PUBLIC_KEY:-}"
UPDATE_FEED_BASE_URL="${UPDATE_FEED_BASE_URL:-https://github.com/SunneeYang/grove/releases/latest/download}"
UPDATE_FEED_BASE_URL="${UPDATE_FEED_BASE_URL%/}"
UPDATE_RELEASE_BASE_URL="${UPDATE_RELEASE_BASE_URL:-}"
UPDATE_PREV_FEED_BASE_URL="${UPDATE_PREV_FEED_BASE_URL-__UNSET__}"
UPDATE_DELTAS="${UPDATE_DELTAS:-3}"
ANDROID_APK="${ANDROID_APK:-}"
GROVE_ANDROID_CERT_SHA256="${GROVE_ANDROID_CERT_SHA256:-}"
GROVE_ANDROID_VERSION_CODE="${GROVE_ANDROID_VERSION_CODE:-}"
CHANGELOG_PATH="${CHANGELOG_PATH:-}"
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
        --trusted-rev)
            if [ "$#" -lt 2 ]; then
                echo "error: --trusted-rev requires a 40-character commit SHA" >&2
                exit 1
            fi
            TRUSTED_REV_ARG="$2"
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
        --provenance-sha256)
            if [ "$#" -lt 2 ]; then
                echo "error: --provenance-sha256 requires a 64-character SHA-256 hex digest" >&2
                exit 1
            fi
            PROVENANCE_SHA256_ARG="$2"
            shift 2
            ;;
        --changelog)
            if [ "$#" -lt 2 ]; then
                echo "error: --changelog requires a path" >&2
                exit 1
            fi
            CHANGELOG_PATH="$2"
            shift 2
            ;;
        --prev-manifest-base)
            if [ "$#" -lt 2 ]; then
                echo "error: --prev-manifest-base requires a URL" >&2
                exit 1
            fi
            UPDATE_PREV_FEED_BASE_URL="$2"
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
            echo "usage: scripts/sign-release.sh (--signer-bin <path> | --trusted-source <dir> --trusted-rev <40-hex>) --out-dir <external-dir> --provenance-sha256 <64-hex> [--provenance <path>] [--private-key-file <path>] [--version <ver>] [--changelog /path/to/trusted/CHANGELOG.md] [--prev-manifest-base <url>] [--android-apk <apk> --expected-cert-sha256 <hex>]" >&2
            exit 1
            ;;
    esac
done

if [ -z "$OUT_DIR" ]; then
    echo "error: --out-dir is required (run /path/to/trusted/grove-release sign-release --out-dir ... from a separate trusted location)" >&2
    exit 1
fi
if [ ! -d "$OUT_DIR" ]; then
    echo "error: release directory not found: $OUT_DIR (run scripts/package-release.sh first)" >&2
    exit 1
fi
ABS_OUT_DIR="$(resolve_physical_path "$OUT_DIR")"
OUT_LOGICAL_PARENT="$(cd "$(dirname "$OUT_DIR")" && pwd -P)"
OUT_LOGICAL="${OUT_LOGICAL_PARENT}/$(basename "$OUT_DIR")"

# Refuse to run if this wrapper's repository overlaps --out-dir or its parent dist/.
if path_is_inside "$ABS_OUT_DIR" "$SCRIPT_REPO" || path_is_inside "$SCRIPT_REPO" "$ABS_OUT_DIR" || \
   path_is_inside "$OUT_LOGICAL" "$SCRIPT_REPO" || path_is_inside "$SCRIPT_REPO" "$OUT_LOGICAL"; then
    echo "error: refusing to run scripts/sign-release.sh from a checkout overlapping --out-dir ($OUT_DIR); run /path/to/trusted/grove-release sign-release from a separate trusted location" >&2
    exit 1
fi
OUT_PARENT="$(dirname "$ABS_OUT_DIR")"
if [ "$(basename "$OUT_PARENT")" = "dist" ]; then
    if path_is_inside "$OUT_PARENT" "$SCRIPT_REPO" || path_is_inside "$SCRIPT_REPO" "$OUT_PARENT"; then
        echo "error: refusing to run scripts/sign-release.sh from a checkout overlapping dist/ ($OUT_PARENT); run /path/to/trusted/grove-release sign-release from a separate trusted location" >&2
        exit 1
    fi
fi

if [ -z "$PROVENANCE_FILE" ]; then
    PROVENANCE_FILE="${OUT_DIR}/BUILD_PROVENANCE.json"
fi
if [ ! -f "$PROVENANCE_FILE" ]; then
    echo "error: BUILD_PROVENANCE.json not found: $PROVENANCE_FILE (run scripts/package-release.sh first)" >&2
    exit 1
fi

if [ "$UPDATE_PREV_FEED_BASE_URL" = "__UNSET__" ]; then
    UPDATE_PREV_FEED_BASE_URL="${UPDATE_FEED_BASE_URL}"
fi
UPDATE_PREV_FEED_BASE_URL="${UPDATE_PREV_FEED_BASE_URL%/}"
UPDATE_RELEASE_BASE_URL="${UPDATE_RELEASE_BASE_URL%/}"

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

# Validate trusted signing boundary and authenticated provenance digest BEFORE
# building anything, reading provenance, or touching the private key.
if [ -n "$SIGNER_BIN_ARG" ] && [ -n "$TRUSTED_SOURCE_ARG" ]; then
    echo "error: --signer-bin and --trusted-source are mutually exclusive" >&2
    exit 1
fi
if [ -z "$SIGNER_BIN_ARG" ] && [ -z "$TRUSTED_SOURCE_ARG" ]; then
    echo "error: trusted signer required: pass --signer-bin <path> (GROVE_SIGNER_BIN) or --trusted-source <clean-checkout> --trusted-rev <40-hex> (GROVE_TRUSTED_SOURCE / GROVE_TRUSTED_REV) outside the build checkout" >&2
    exit 1
fi
if [ -z "$PROVENANCE_SHA256_ARG" ]; then
    echo "error: --provenance-sha256 <64-hex> (or GROVE_PROVENANCE_SHA256) is required to authenticate BUILD_PROVENANCE.json" >&2
    exit 1
fi
EXPECTED_PROV_SHA256="$(normalize_hex_exact "$PROVENANCE_SHA256_ARG" 64 || true)"
if [ -z "$EXPECTED_PROV_SHA256" ]; then
    echo "error: invalid --provenance-sha256 (expected 64 hex characters): $PROVENANCE_SHA256_ARG" >&2
    exit 1
fi

SIGN_STAGE=""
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
    if path_is_inside "$SIGNER_REAL" "$SCRIPT_REPO"; then
        echo "error: refusing --signer-bin inside build checkout: $SIGNER_BIN_ARG" >&2
        exit 1
    fi
    if path_is_inside "$SIGNER_REAL" "$ABS_OUT_DIR"; then
        echo "error: refusing --signer-bin inside release output directory: $SIGNER_BIN_ARG" >&2
        exit 1
    fi
    SIGNER_BIN="$SIGNER_REAL"
else
    if [ -z "$TRUSTED_REV_ARG" ]; then
        echo "error: --trusted-rev <40-hex-commit> (or GROVE_TRUSTED_REV) is required with --trusted-source" >&2
        exit 1
    fi
    EXPECTED_TRUSTED_REV="$(normalize_hex_exact "$TRUSTED_REV_ARG" 40 || true)"
    if [ -z "$EXPECTED_TRUSTED_REV" ]; then
        echo "error: invalid --trusted-rev (expected 40-character commit SHA): $TRUSTED_REV_ARG" >&2
        exit 1
    fi
    if [ ! -d "$TRUSTED_SOURCE_ARG" ] || [ ! -d "${TRUSTED_SOURCE_ARG}/cmd/grove-release" ]; then
        echo "error: --trusted-source must be a clean Grove checkout containing cmd/grove-release: $TRUSTED_SOURCE_ARG" >&2
        exit 1
    fi
    TRUSTED_REAL="$(resolve_physical_path "$TRUSTED_SOURCE_ARG")"
    if path_is_inside "$TRUSTED_REAL" "$SCRIPT_REPO" || path_is_inside "$SCRIPT_REPO" "$TRUSTED_REAL"; then
        echo "error: refusing --trusted-source overlapping build checkout: $TRUSTED_SOURCE_ARG" >&2
        exit 1
    fi
    if path_is_inside "$TRUSTED_REAL" "$ABS_OUT_DIR"; then
        echo "error: refusing --trusted-source inside release output directory: $TRUSTED_SOURCE_ARG" >&2
        exit 1
    fi
    TRUSTED_HEAD="$(git -C "$TRUSTED_REAL" rev-parse --verify HEAD 2>/dev/null || true)"
    if [ "$TRUSTED_HEAD" != "$EXPECTED_TRUSTED_REV" ]; then
        echo "error: --trusted-source HEAD mismatch: got ${TRUSTED_HEAD:-<none>}, want ${EXPECTED_TRUSTED_REV}" >&2
        exit 1
    fi
    if ! TRUSTED_STATUS="$(git -C "$TRUSTED_REAL" status --porcelain 2>/dev/null)"; then
        echo "error: failed to inspect git status of --trusted-source: $TRUSTED_SOURCE_ARG" >&2
        exit 1
    fi
    if [ -n "$TRUSTED_STATUS" ]; then
        echo "error: refusing dirty --trusted-source checkout: $TRUSTED_SOURCE_ARG" >&2
        exit 1
    fi
    SIGN_STAGE="$( (umask 077 && mktemp -d "${TMPDIR:-/tmp}/grove-sign.XXXXXX") )"
    SIGNER_BIN="${SIGN_STAGE}/grove-release"
    echo "==> Building trusted grove-release signer from clean pinned checkout (${EXPECTED_TRUSTED_REV})..."
    (
        cd "$TRUSTED_REAL"
        CGO_ENABLED=0 go build -trimpath -o "$SIGNER_BIN" ./cmd/grove-release
    )
fi

if [ -z "$SIGN_STAGE" ]; then
    SIGN_STAGE="$( (umask 077 && mktemp -d "${TMPDIR:-/tmp}/grove-sign.XXXXXX") )"
fi

# Authenticate a private 0600 snapshot of BUILD_PROVENANCE.json before touching
# any saved private key material.
PROVENANCE_SNAPSHOT="${SIGN_STAGE}/BUILD_PROVENANCE.json"
(umask 077 && cat "$PROVENANCE_FILE" > "$PROVENANCE_SNAPSHOT")
chmod 600 "$PROVENANCE_SNAPSHOT"
ACTUAL_PROV_SHA256="$(sha256_file "$PROVENANCE_SNAPSHOT")"
if [ "$ACTUAL_PROV_SHA256" != "$EXPECTED_PROV_SHA256" ]; then
    echo "error: BUILD_PROVENANCE.json SHA-256 mismatch: got ${ACTUAL_PROV_SHA256}, want ${EXPECTED_PROV_SHA256}" >&2
    exit 1
fi

KEY_FILE=""
if [ -n "$KEY_FILE_ARG" ]; then
    KEY_FILE="$KEY_FILE_ARG"
elif [ -n "$SAVED_PRIVATE_KEY_FILE" ]; then
    KEY_FILE="$SAVED_PRIVATE_KEY_FILE"
elif [ -n "$SAVED_PRIVATE_KEY" ]; then
    KEY_FILE="${SIGN_STAGE}/update.key"
    (umask 077 && printf '%s\n' "$SAVED_PRIVATE_KEY" > "$KEY_FILE")
    chmod 600 "$KEY_FILE"
else
    echo "error: signing private key required (--private-key-file, GROVE_UPDATE_PRIVATE_KEY_FILE, or GROVE_UPDATE_PRIVATE_KEY)" >&2
    exit 1
fi
SAVED_PRIVATE_KEY=""
SAVED_PRIVATE_KEY_FILE=""

set -- sign-release \
    --out-dir "$OUT_DIR" \
    --provenance "$PROVENANCE_SNAPSHOT" \
    --provenance-sha256 "$EXPECTED_PROV_SHA256" \
    --private-key-file "$KEY_FILE" \
    --deltas "$UPDATE_DELTAS"

if [ -n "$VERSION" ]; then
    set -- "$@" --version "$VERSION"
fi
if [ -n "$UPDATE_PUBLIC_KEY" ]; then
    set -- "$@" --expected-public-key "$UPDATE_PUBLIC_KEY"
fi
if [ -n "$UPDATE_RELEASE_BASE_URL" ]; then
    set -- "$@" --base-url "$UPDATE_RELEASE_BASE_URL"
fi
if [ -n "$UPDATE_PREV_FEED_BASE_URL" ]; then
    set -- "$@" --prev-manifest-base "$UPDATE_PREV_FEED_BASE_URL"
fi
if [ -n "$CHANGELOG_PATH" ]; then
    set -- "$@" --changelog "$CHANGELOG_PATH"
fi
if [ -n "$ANDROID_APK" ]; then
    set -- "$@" --android-apk "$ANDROID_APK" --expected-cert-sha256 "$GROVE_ANDROID_CERT_SHA256"
    if [ -n "$GROVE_ANDROID_VERSION_CODE" ]; then
        set -- "$@" --expected-version-code "$GROVE_ANDROID_VERSION_CODE"
    fi
fi

"$SIGNER_BIN" "$@"

ls -lh "$OUT_DIR"
cat "${OUT_DIR}/SHA256SUMS.txt"
