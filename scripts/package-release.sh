#!/bin/sh
set -eu

# Build-only release packager.
# Builds and packages all macOS (arm64, amd64), Windows (amd64, arm64), and
# Linux CLI/Agent (amd64, arm64) release archives, unsigned desktop update
# tarballs (grove-update-v<VER>-<target>.tar.gz), BUILD_PROVENANCE.json,
# VS Code VSIX packages, and SHA256SUMS.txt.
#
# This script NEVER accepts signing private keys so third-party build tooling
# (npm / npx @vscode/vsce / fetch-bundled-git) never runs alongside signing
# secrets. Pass UPDATE_PUBLIC_KEY here, then run the external prebuilt
# grove-release sign-release binary from a separate trusted location after this
# script exits.

if [ -n "${GROVE_UPDATE_PRIVATE_KEY:-}" ] || [ -n "${GROVE_UPDATE_PRIVATE_KEY_FILE:-}" ]; then
    echo "error: scripts/package-release.sh is a build-only script and refuses to run when GROVE_UPDATE_PRIVATE_KEY or GROVE_UPDATE_PRIVATE_KEY_FILE is set." >&2
    echo "Run scripts/package-release.sh with UPDATE_PUBLIC_KEY only, then run an external trusted grove-release sign-release binary in a separate step after builds complete." >&2
    exit 1
fi

PROVENANCE_OUT="${PROVENANCE_OUT:-}"
while [ "$#" -gt 0 ]; do
    case "$1" in
        --provenance-out)
            if [ "$#" -lt 2 ]; then
                echo "error: --provenance-out requires a path" >&2
                exit 1
            fi
            PROVENANCE_OUT="$2"
            shift 2
            ;;
        *)
            echo "error: unknown argument: $1" >&2
            echo "usage: scripts/package-release.sh [--provenance-out <path>]" >&2
            exit 1
            ;;
    esac
done

cd "$(dirname "$0")/.."

default_make_var() {
    awk -v k="$1" '$1 == k && $2 == "?=" { print $3; exit }' Makefile 2>/dev/null || true
}

# Verify standard base64 encoding of a 32-byte Ed25519 public key (44 chars,
# trailing '=', canonical 2-bit padding on the 43rd char).
validate_update_pubkey() {
    key=$1
    case "$key" in
        *[!A-Za-z0-9+/=]*) return 1 ;;
    esac
    if [ "${#key}" -ne 44 ]; then
        return 1
    fi
    case "$key" in
        *=) ;;
        *) return 1 ;;
    esac
    last43="${key%?}"
    case "$last43" in
        *=*) return 1 ;;
    esac
    c43="${last43#${last43%?}}"
    case "$c43" in
        A|E|I|M|Q|U|Y|c|g|k|o|s|w|0|4|8) return 0 ;;
        *) return 1 ;;
    esac
}

VERSION="${VERSION:-$(default_make_var VERSION)}"
VERSION="${VERSION:-0.8.1}"
BUILD_NUMBER="${BUILD_NUMBER:-$(default_make_var BUILD_NUMBER)}"
BUILD_NUMBER="${BUILD_NUMBER:-10}"
BUNDLE_GIT="${BUNDLE_GIT:-1}"
INCLUDE_VSCODE="${INCLUDE_VSCODE:-1}"
ALLOW_UNSIGNED_RELEASE="${ALLOW_UNSIGNED_RELEASE:-0}"
UPDATE_PUBLIC_KEY="${UPDATE_PUBLIC_KEY:-}"
UPDATE_FEED_BASE_URL="${UPDATE_FEED_BASE_URL:-https://github.com/SunneeYang/grove/releases/latest/download}"
UPDATE_FEED_BASE_URL="${UPDATE_FEED_BASE_URL%/}"
UPDATE_RELEASE_PAGE_URL="${UPDATE_RELEASE_PAGE_URL:-}"
UPDATE_RELEASE_PAGE_URL="${UPDATE_RELEASE_PAGE_URL%/}"
ANDROID_APK="${ANDROID_APK:-}"
GRAMMAR_TAGS="${GRAMMAR_TAGS:-grammar_subset gotreesitter_no_copyleft grammar_subset_bash grammar_subset_c grammar_subset_c_sharp grammar_subset_cpp grammar_subset_css grammar_subset_go grammar_subset_html grammar_subset_javascript grammar_subset_json grammar_subset_lua grammar_subset_proto grammar_subset_python grammar_subset_rust grammar_subset_sql grammar_subset_toml grammar_subset_tsx grammar_subset_typescript grammar_subset_yaml}"

if [ -z "$UPDATE_PUBLIC_KEY" ]; then
    if [ "$ALLOW_UNSIGNED_RELEASE" != "1" ]; then
        echo "error: UPDATE_PUBLIC_KEY is required for release builds (set ALLOW_UNSIGNED_RELEASE=1 only for unsigned local dry runs)" >&2
        exit 1
    fi
elif ! validate_update_pubkey "$UPDATE_PUBLIC_KEY"; then
    echo "error: invalid UPDATE_PUBLIC_KEY (expected base64-encoded 32-byte Ed25519 public key)" >&2
    exit 1
fi

CUSTOM_OUT_DIR=0
if [ -n "${OUT_DIR:-}" ]; then
    CUSTOM_OUT_DIR=1
else
    OUT_DIR="dist/release-v${VERSION}"
fi

if [ -e "$OUT_DIR" ] && [ ! -d "$OUT_DIR" ]; then
    echo "error: OUT_DIR exists and is not a directory: $OUT_DIR" >&2
    exit 1
fi
if [ "$CUSTOM_OUT_DIR" = "1" ] && [ -d "$OUT_DIR" ] && [ -n "$(ls -A "$OUT_DIR")" ]; then
    echo "error: refusing to overwrite non-empty OUT_DIR: $OUT_DIR" >&2
    exit 1
fi
if [ -n "$ANDROID_APK" ] && [ ! -f "$ANDROID_APK" ]; then
    echo "error: ANDROID_APK not found: $ANDROID_APK" >&2
    exit 1
fi

WORK_ROOT=""
PUBLISH_TMP=""
cleanup() {
    if [ -n "$WORK_ROOT" ]; then
        rm -rf "$WORK_ROOT"
        WORK_ROOT=""
    fi
    if [ -n "$PUBLISH_TMP" ]; then
        rm -rf "$PUBLISH_TMP"
        PUBLISH_TMP=""
    fi
}
trap cleanup EXIT INT TERM

WORK_ROOT="$( (umask 077 && mktemp -d "${TMPDIR:-/tmp}/grove-release-build.XXXXXX") )"
STAGE_DIR="${WORK_ROOT}/stage"
BUILD_OUT_DIR="${WORK_ROOT}/out"
VSIX_OUT_DIR="${WORK_ROOT}/vsix"
mkdir -p "$STAGE_DIR" "$BUILD_OUT_DIR" "$VSIX_OUT_DIR"
ABS_OUT_DIR="$(cd "$BUILD_OUT_DIR" && pwd)"
ABS_VSIX_DIR="$(cd "$VSIX_OUT_DIR" && pwd)"

echo "==> Building grove-release archiver..."
go build -o "${STAGE_DIR}/grove-release" ./cmd/grove-release

BUILDINFO_LDFLAGS="-X grove/internal/buildinfo.Version=${VERSION} -X grove/internal/buildinfo.BuildNumber=${BUILD_NUMBER} -X grove/internal/buildinfo.BuildMode=release"
if [ -n "$UPDATE_FEED_BASE_URL" ]; then
    BUILDINFO_LDFLAGS="${BUILDINFO_LDFLAGS} -X grove/internal/buildinfo.UpdateFeedBaseURL=${UPDATE_FEED_BASE_URL}"
fi
if [ -n "$UPDATE_RELEASE_PAGE_URL" ]; then
    BUILDINFO_LDFLAGS="${BUILDINFO_LDFLAGS} -X grove/internal/buildinfo.ReleasePageURL=${UPDATE_RELEASE_PAGE_URL}"
fi
GUI_TAGS="${GRAMMAR_TAGS} mygo_noinspector"
if [ -n "$UPDATE_PUBLIC_KEY" ]; then
    BUILDINFO_LDFLAGS="${BUILDINFO_LDFLAGS} -X grove/internal/buildinfo.UpdatePublicKey=${UPDATE_PUBLIC_KEY}"
    GUI_TAGS="${GUI_TAGS} mygo_updates"
fi

gui_ldflags() {
    target=$1
    extra=$2
    flags="-s -w ${BUILDINFO_LDFLAGS} -X github.com/egoist/mygo.production=1 -X github.com/egoist/mygo.packageName=Grove -X github.com/egoist/mygo.packageVersion=${VERSION} -X github.com/egoist/mygo.packageIdentifier=com.grove.gitcontrol"
    if [ -n "$extra" ]; then
        flags="${extra} ${flags}"
    fi
    if [ -n "$UPDATE_PUBLIC_KEY" ]; then
        flags="${flags} -X github.com/egoist/mygo.packageUpdateFeed=${UPDATE_FEED_BASE_URL}/update-${target}.json -X github.com/egoist/mygo.packageUpdateKey=${UPDATE_PUBLIC_KEY} -X github.com/egoist/mygo.packageUpdateTarget=${target}"
    fi
    printf '%s' "$flags"
}

build_darwin() {
    arch=$1
    target="darwin-${arch}"
    echo "==> Building darwin/${arch}..."
    mkdir -p "${STAGE_DIR}/${target}"
    GOOS=darwin GOARCH="$arch" CGO_ENABLED=0 go build -trimpath \
        -tags "$GRAMMAR_TAGS" -ldflags="-s -w ${BUILDINFO_LDFLAGS}" \
        -o "${STAGE_DIR}/${target}/grove" ./cmd/grove
    GOOS=darwin GOARCH="$arch" CGO_ENABLED=0 go build -trimpath \
        -tags "$GUI_TAGS" \
        -ldflags="$(gui_ldflags "$target" "")" \
        -o "${STAGE_DIR}/${target}/grove-gui" ./cmd/grove-gui

    VERSION="$VERSION" BUILD_NUMBER="$BUILD_NUMBER" APP_ARCH="$arch" \
        APP_BIN="${STAGE_DIR}/${target}/grove-gui" \
        APP_OUT="${STAGE_DIR}/${target}/Grove.app" \
        BUNDLE_GIT="$BUNDLE_GIT" \
        ./scripts/package-app.sh

    APP_OUT="${STAGE_DIR}/${target}/Grove.app" \
        DMG_OUT="${ABS_OUT_DIR}/Grove-v${VERSION}-${target}.dmg" \
        ./scripts/package-dmg.sh

    "${STAGE_DIR}/grove-release" archive \
        --target "$target" \
        --version "$VERSION" \
        --input "${STAGE_DIR}/${target}/Grove.app" \
        --out-dir "$ABS_OUT_DIR"

    tar -C "${STAGE_DIR}/${target}" -czf \
        "${ABS_OUT_DIR}/grove-cli-v${VERSION}-${target}.tar.gz" grove
}

build_windows() {
    arch=$1
    target="windows-${arch}"
    echo "==> Building windows/${arch}..."
    pkg_name="Grove-v${VERSION}-${target}"
    pkg_dir="${STAGE_DIR}/${target}/${pkg_name}"
    mkdir -p "$pkg_dir"

    GOOS=windows GOARCH="$arch" CGO_ENABLED=0 go build -trimpath \
        -tags "$GRAMMAR_TAGS" -ldflags="-s -w ${BUILDINFO_LDFLAGS}" \
        -o "${pkg_dir}/grove.exe" ./cmd/grove
    GOOS=windows GOARCH="$arch" CGO_ENABLED=0 go build -trimpath \
        -tags "$GUI_TAGS" \
        -ldflags="$(gui_ldflags "$target" "-H=windowsgui")" \
        -o "${pkg_dir}/grove-gui.exe" ./cmd/grove-gui

    cp LICENSE README.md "$pkg_dir/"
    if [ "$BUNDLE_GIT" = "1" ]; then
        ./scripts/fetch-bundled-git.sh windows "$arch" "${pkg_dir}/git"
        cp "${pkg_dir}/git/THIRD_PARTY_GIT_NOTICE.txt" "${pkg_dir}/THIRD_PARTY_GIT_NOTICE.txt"
    fi

    (cd "${STAGE_DIR}/${target}" && zip -r -q "${ABS_OUT_DIR}/${pkg_name}.zip" "$pkg_name")
    (cd "$pkg_dir" && zip -q "${ABS_OUT_DIR}/grove-cli-v${VERSION}-${target}.zip" grove.exe LICENSE README.md)

    "${STAGE_DIR}/grove-release" archive \
        --target "$target" \
        --version "$VERSION" \
        --input "$pkg_dir" \
        --out-dir "$ABS_OUT_DIR"
}

build_linux() {
    arch=$1
    echo "==> Building linux/${arch}..."
    mkdir -p "${STAGE_DIR}/linux-${arch}"
    GOOS=linux GOARCH="$arch" CGO_ENABLED=0 go build -trimpath \
        -tags "$GRAMMAR_TAGS" -ldflags="-s -w ${BUILDINFO_LDFLAGS}" \
        -o "${STAGE_DIR}/linux-${arch}/grove" ./cmd/grove
    tar -C "${STAGE_DIR}/linux-${arch}" -czf \
        "${ABS_OUT_DIR}/grove-cli-v${VERSION}-linux-${arch}.tar.gz" grove
}

build_darwin arm64
build_darwin amd64
build_windows amd64
build_windows arm64
build_linux amd64
build_linux arm64

sha256_file() {
    if command -v shasum >/dev/null 2>&1; then
        shasum -a 256 "$1" | awk '{print $1}'
    else
        sha256sum "$1" | awk '{print $1}'
    fi
}

# Capture trusted build provenance (embedded public key + SHA-256 of every
# unsigned update archive) BEFORE invoking npm/vsce in package-vscode.sh.
echo "==> Recording BUILD_PROVENANCE.json before VS Code packaging..."
"${STAGE_DIR}/grove-release" provenance \
    --write "${WORK_ROOT}/BUILD_PROVENANCE.json" \
    --version "$VERSION" \
    --public-key "$UPDATE_PUBLIC_KEY" \
    --dir "$ABS_OUT_DIR" \
    "grove-update-v${VERSION}-darwin-arm64.tar.gz" \
    "grove-update-v${VERSION}-darwin-amd64.tar.gz" \
    "grove-update-v${VERSION}-windows-amd64.tar.gz" \
    "grove-update-v${VERSION}-windows-arm64.tar.gz" \
    "grove-cli-v${VERSION}-linux-amd64.tar.gz" \
    "grove-cli-v${VERSION}-linux-arm64.tar.gz"

PROVENANCE_SHA256="$(sha256_file "${WORK_ROOT}/BUILD_PROVENANCE.json")"
echo "PROVENANCE_SHA256=${PROVENANCE_SHA256}"

cp "${WORK_ROOT}/BUILD_PROVENANCE.json" "${ABS_OUT_DIR}/BUILD_PROVENANCE.json"
if [ -n "$PROVENANCE_OUT" ]; then
    mkdir -p "$(dirname "$PROVENANCE_OUT")"
    cp "${WORK_ROOT}/BUILD_PROVENANCE.json" "$PROVENANCE_OUT"
fi

if [ "$INCLUDE_VSCODE" = "1" ]; then
    echo "==> Packaging VS Code extension (.vsix) for 4 targets..."
    VERSION="$VERSION" BUILD_NUMBER="$BUILD_NUMBER" OUT_DIR="$ABS_VSIX_DIR" GRAMMAR_TAGS="$GRAMMAR_TAGS" \
        ./scripts/package-vscode.sh darwin-arm64
    for target in darwin-x64 win32-x64 win32-arm64; do
        VERSION="$VERSION" BUILD_NUMBER="$BUILD_NUMBER" OUT_DIR="$ABS_VSIX_DIR" SKIP_WEB_BUILD=1 GRAMMAR_TAGS="$GRAMMAR_TAGS" \
            ./scripts/package-vscode.sh "$target"
    done
    for vsix in "${ABS_VSIX_DIR}"/*.vsix; do
        if [ -f "$vsix" ]; then
            cp "$vsix" "${ABS_OUT_DIR}/$(basename "$vsix")"
        fi
    done
fi

if [ -n "$ANDROID_APK" ]; then
    cp "$ANDROID_APK" "${ABS_OUT_DIR}/$(basename "$ANDROID_APK")"
fi

(
    cd "$ABS_OUT_DIR"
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

# Publish staged outputs only after every build step succeeded.
if [ "$CUSTOM_OUT_DIR" = "1" ]; then
    if [ -d "$OUT_DIR" ] && [ -n "$(ls -A "$OUT_DIR")" ]; then
        echo "error: refusing to overwrite non-empty OUT_DIR: $OUT_DIR" >&2
        exit 1
    fi
    mkdir -p "$OUT_DIR"
    cp -p "${ABS_OUT_DIR}"/* "$OUT_DIR/"
else
    out_parent="$(dirname "$OUT_DIR")"
    mkdir -p "$out_parent"
    PUBLISH_TMP="$(mktemp -d "${out_parent}/.release-publish.XXXXXX")"
    cp -p "${ABS_OUT_DIR}"/* "$PUBLISH_TMP/"
    rm -rf "$OUT_DIR"
    mv "$PUBLISH_TMP" "$OUT_DIR"
    PUBLISH_TMP=""
fi

ls -lh "$OUT_DIR"
cat "${OUT_DIR}/SHA256SUMS.txt"

if [ -n "$UPDATE_PUBLIC_KEY" ]; then
    echo "==> Build complete. PROVENANCE_SHA256=${PROVENANCE_SHA256}"
    echo "==> Next (from a separate trusted host/location, never from the build checkout): run /path/to/trusted/grove-release sign-release --out-dir ${OUT_DIR} --provenance ${PROVENANCE_OUT:-${OUT_DIR}/BUILD_PROVENANCE.json} --provenance-sha256 ${PROVENANCE_SHA256} --changelog /path/to/trusted/CHANGELOG.md --prev-manifest-base ${UPDATE_FEED_BASE_URL} --private-key-file /path/to/update.key"
fi
