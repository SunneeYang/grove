#!/bin/sh
set -eu

# Builds and packages all macOS (arm64, amd64), Windows (amd64, arm64), and
# Linux CLI/Agent (amd64, arm64) release archives, optional signed update
# feeds/deltas (plus Linux CLI notify feeds and Android APK when ANDROID_APK
# is set), detached .sig manifest signatures, and SHA256SUMS.txt.

cd "$(dirname "$0")/.."

default_make_var() {
    awk -v k="$1" '$1 == k && $2 == "?=" { print $3; exit }' Makefile 2>/dev/null || true
}

VERSION="${VERSION:-$(default_make_var VERSION)}"
VERSION="${VERSION:-0.7.0}"
BUILD_NUMBER="${BUILD_NUMBER:-$(default_make_var BUILD_NUMBER)}"
BUILD_NUMBER="${BUILD_NUMBER:-8}"
BUNDLE_GIT="${BUNDLE_GIT:-1}"
INCLUDE_VSCODE="${INCLUDE_VSCODE:-1}"
UPDATE_PUBLIC_KEY="${UPDATE_PUBLIC_KEY:-}"
UPDATE_FEED_BASE_URL="${UPDATE_FEED_BASE_URL:-https://github.com/SunneeYang/grove/releases/latest/download}"
UPDATE_FEED_BASE_URL="${UPDATE_FEED_BASE_URL%/}"
UPDATE_RELEASE_BASE_URL="${UPDATE_RELEASE_BASE_URL:-https://github.com/SunneeYang/grove/releases/download/v${VERSION}}"
UPDATE_RELEASE_BASE_URL="${UPDATE_RELEASE_BASE_URL%/}"
UPDATE_PREV_FEED_BASE_URL="${UPDATE_PREV_FEED_BASE_URL:-${UPDATE_FEED_BASE_URL}}"
UPDATE_PREV_FEED_BASE_URL="${UPDATE_PREV_FEED_BASE_URL%/}"
UPDATE_DELTAS="${UPDATE_DELTAS:-3}"
ANDROID_APK="${ANDROID_APK:-}"
GRAMMAR_TAGS="${GRAMMAR_TAGS:-grammar_subset gotreesitter_no_copyleft grammar_subset_bash grammar_subset_c grammar_subset_c_sharp grammar_subset_cpp grammar_subset_css grammar_subset_go grammar_subset_html grammar_subset_javascript grammar_subset_json grammar_subset_lua grammar_subset_proto grammar_subset_python grammar_subset_rust grammar_subset_sql grammar_subset_toml grammar_subset_tsx grammar_subset_typescript grammar_subset_yaml}"

OUT_DIR="dist/release-v${VERSION}"
STAGE_DIR=".cache/release-stage-v${VERSION}"
rm -rf "$OUT_DIR" "$STAGE_DIR"
mkdir -p "$OUT_DIR" "$STAGE_DIR"

# Isolate the Ed25519 private key in a mode-0600 temp file and clear both key
# environment variables immediately so no build tool (go build, fetch-bundled-git,
# package-app, package-dmg, npm, or npx) ever inherits the signing secret.
SIGN_UPDATES=0
KEY_TMP_FILE=""
cleanup_key() {
    if [ -n "$KEY_TMP_FILE" ]; then
        rm -f "$KEY_TMP_FILE"
        KEY_TMP_FILE=""
    fi
}
trap cleanup_key EXIT INT TERM

if [ -n "${GROVE_UPDATE_PRIVATE_KEY:-}" ] || [ -n "${GROVE_UPDATE_PRIVATE_KEY_FILE:-}" ]; then
    SIGN_UPDATES=1
    KEY_TMP_FILE="$( (umask 077 && mktemp "${TMPDIR:-/tmp}/grove-update-key.XXXXXX") )"
    chmod 600 "$KEY_TMP_FILE"
    if [ -n "${GROVE_UPDATE_PRIVATE_KEY_FILE:-}" ]; then
        if [ ! -f "$GROVE_UPDATE_PRIVATE_KEY_FILE" ]; then
            echo "error: GROVE_UPDATE_PRIVATE_KEY_FILE not found: $GROVE_UPDATE_PRIVATE_KEY_FILE" >&2
            exit 1
        fi
        cat "$GROVE_UPDATE_PRIVATE_KEY_FILE" > "$KEY_TMP_FILE"
    else
        printf '%s\n' "$GROVE_UPDATE_PRIVATE_KEY" > "$KEY_TMP_FILE"
    fi
fi
unset GROVE_UPDATE_PRIVATE_KEY GROVE_UPDATE_PRIVATE_KEY_FILE

if [ "$SIGN_UPDATES" = "1" ]; then
    echo "==> Building grove-release packager..."
    go build -o "${STAGE_DIR}/grove-release" ./cmd/grove-release
    derived_pub="$("${STAGE_DIR}/grove-release" pubkey --private-key-file "$KEY_TMP_FILE")"
    if [ -n "$UPDATE_PUBLIC_KEY" ] && [ "$UPDATE_PUBLIC_KEY" != "$derived_pub" ]; then
        echo "error: UPDATE_PUBLIC_KEY does not match configured update private key" >&2
        exit 1
    fi
    UPDATE_PUBLIC_KEY="$derived_pub"
fi

BUILDINFO_LDFLAGS="-X grove/internal/buildinfo.Version=${VERSION} -X grove/internal/buildinfo.BuildNumber=${BUILD_NUMBER}"
if [ -n "$UPDATE_FEED_BASE_URL" ]; then
    BUILDINFO_LDFLAGS="${BUILDINFO_LDFLAGS} -X grove/internal/buildinfo.UpdateFeedBaseURL=${UPDATE_FEED_BASE_URL}"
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

package_signed_desktop_update() {
    target=$1
    input=$2
    if [ -n "$UPDATE_PREV_FEED_BASE_URL" ]; then
        "${STAGE_DIR}/grove-release" package \
            --target "$target" \
            --version "$VERSION" \
            --input "$input" \
            --out-dir "$OUT_DIR" \
            --base-url "$UPDATE_RELEASE_BASE_URL" \
            --prev-manifest "${UPDATE_PREV_FEED_BASE_URL}/update-${target}.json" \
            --deltas "$UPDATE_DELTAS" \
            --private-key-file "$KEY_TMP_FILE"
    else
        "${STAGE_DIR}/grove-release" package \
            --target "$target" \
            --version "$VERSION" \
            --input "$input" \
            --out-dir "$OUT_DIR" \
            --base-url "$UPDATE_RELEASE_BASE_URL" \
            --deltas "$UPDATE_DELTAS" \
            --private-key-file "$KEY_TMP_FILE"
    fi
}

package_signed_file_update() {
    target=$1
    input=$2
    "${STAGE_DIR}/grove-release" package \
        --target "$target" \
        --version "$VERSION" \
        --input "$input" \
        --out-dir "$OUT_DIR" \
        --base-url "$UPDATE_RELEASE_BASE_URL" \
        --private-key-file "$KEY_TMP_FILE"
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
        DMG_OUT="${OUT_DIR}/Grove-v${VERSION}-${target}.dmg" \
        ./scripts/package-dmg.sh

    tar -C "${STAGE_DIR}/${target}" -czf \
        "${OUT_DIR}/grove-cli-v${VERSION}-${target}.tar.gz" grove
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

    (cd "${STAGE_DIR}/${target}" && zip -r -q "../../../${OUT_DIR}/${pkg_name}.zip" "$pkg_name")
    (cd "$pkg_dir" && zip -q "../../../../${OUT_DIR}/grove-cli-v${VERSION}-${target}.zip" grove.exe LICENSE README.md)
}

build_linux() {
    arch=$1
    echo "==> Building linux/${arch}..."
    mkdir -p "${STAGE_DIR}/linux-${arch}"
    GOOS=linux GOARCH="$arch" CGO_ENABLED=0 go build -trimpath \
        -tags "$GRAMMAR_TAGS" -ldflags="-s -w ${BUILDINFO_LDFLAGS}" \
        -o "${STAGE_DIR}/linux-${arch}/grove" ./cmd/grove
    tar -C "${STAGE_DIR}/linux-${arch}" -czf \
        "${OUT_DIR}/grove-cli-v${VERSION}-linux-${arch}.tar.gz" grove
}

build_darwin arm64
build_darwin amd64
build_windows amd64
build_windows arm64
build_linux amd64
build_linux arm64

if [ "$INCLUDE_VSCODE" = "1" ]; then
    echo "==> Packaging VS Code extension (.vsix) for 4 targets..."
    abs_out_dir="$(pwd)/${OUT_DIR}"
    VERSION="$VERSION" BUILD_NUMBER="$BUILD_NUMBER" OUT_DIR="$abs_out_dir" GRAMMAR_TAGS="$GRAMMAR_TAGS" \
        ./scripts/package-vscode.sh darwin-arm64
    for target in darwin-x64 win32-x64 win32-arm64; do
        VERSION="$VERSION" BUILD_NUMBER="$BUILD_NUMBER" OUT_DIR="$abs_out_dir" SKIP_WEB_BUILD=1 GRAMMAR_TAGS="$GRAMMAR_TAGS" \
            ./scripts/package-vscode.sh "$target"
    done
fi

if [ -n "$ANDROID_APK" ] && [ ! -f "$ANDROID_APK" ]; then
    echo "error: ANDROID_APK not found: $ANDROID_APK" >&2
    exit 1
fi

# Isolated final signing phase: runs only after all builds and VS Code packaging complete.
if [ "$SIGN_UPDATES" = "1" ]; then
    echo "==> Signing update archives, deltas, manifests, and detached .sig files..."
    for arch in arm64 amd64; do
        package_signed_desktop_update "darwin-${arch}" "${STAGE_DIR}/darwin-${arch}/Grove.app"
    done
    for arch in amd64 arm64; do
        package_signed_desktop_update "windows-${arch}" "${STAGE_DIR}/windows-${arch}/Grove-v${VERSION}-windows-${arch}"
    done
    for arch in amd64 arm64; do
        package_signed_file_update "linux-${arch}" "${OUT_DIR}/grove-cli-v${VERSION}-linux-${arch}.tar.gz"
    done
    if [ -n "$ANDROID_APK" ]; then
        echo "==> Packaging signed Android update (android-arm64)..."
        package_signed_file_update "android-arm64" "$ANDROID_APK"
    fi
    cleanup_key
elif [ -n "$ANDROID_APK" ]; then
    cp "$ANDROID_APK" "${OUT_DIR}/$(basename "$ANDROID_APK")"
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

rm -rf "$STAGE_DIR"
ls -lh "$OUT_DIR"
cat "${OUT_DIR}/SHA256SUMS.txt"
