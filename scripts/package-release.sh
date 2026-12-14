#!/bin/sh
set -eu

# Builds and packages all macOS (arm64, amd64), Windows (amd64, arm64), and
# Linux CLI/Agent (amd64, arm64) release archives, optional signed update
# feeds/deltas (plus Android APK when ANDROID_APK is set), and SHA256SUMS.txt.

cd "$(dirname "$0")/.."

VERSION="${VERSION:-0.7.0}"
BUILD_NUMBER="${BUILD_NUMBER:-8}"
BUNDLE_GIT="${BUNDLE_GIT:-1}"
INCLUDE_VSCODE="${INCLUDE_VSCODE:-1}"
UPDATE_PUBLIC_KEY="${UPDATE_PUBLIC_KEY:-}"
UPDATE_FEED_BASE_URL="${UPDATE_FEED_BASE_URL:-https://github.com/SunneeYang/grove/releases/latest/download}"
UPDATE_RELEASE_BASE_URL="${UPDATE_RELEASE_BASE_URL:-https://github.com/SunneeYang/grove/releases/download/v${VERSION}}"
UPDATE_PREV_FEED_BASE_URL="${UPDATE_PREV_FEED_BASE_URL:-${UPDATE_FEED_BASE_URL}}"
UPDATE_DELTAS="${UPDATE_DELTAS:-3}"
ANDROID_APK="${ANDROID_APK:-}"
GRAMMAR_TAGS="${GRAMMAR_TAGS:-grammar_subset gotreesitter_no_copyleft grammar_subset_bash grammar_subset_c grammar_subset_c_sharp grammar_subset_cpp grammar_subset_css grammar_subset_go grammar_subset_html grammar_subset_javascript grammar_subset_json grammar_subset_lua grammar_subset_proto grammar_subset_python grammar_subset_rust grammar_subset_sql grammar_subset_toml grammar_subset_tsx grammar_subset_typescript grammar_subset_yaml}"

OUT_DIR="dist/release-v${VERSION}"
STAGE_DIR=".cache/release-stage-v${VERSION}"
rm -rf "$OUT_DIR" "$STAGE_DIR"
mkdir -p "$OUT_DIR" "$STAGE_DIR"

SIGN_UPDATES=0
if [ -n "${GROVE_UPDATE_PRIVATE_KEY:-}" ] || [ -n "${GROVE_UPDATE_PRIVATE_KEY_FILE:-}" ]; then
    SIGN_UPDATES=1
    echo "==> Building grove-release packager..."
    go build -o "${STAGE_DIR}/grove-release" ./cmd/grove-release
    derived_pub="$("${STAGE_DIR}/grove-release" pubkey)"
    if [ -n "$UPDATE_PUBLIC_KEY" ] && [ "$UPDATE_PUBLIC_KEY" != "$derived_pub" ]; then
        echo "error: UPDATE_PUBLIC_KEY does not match configured update private key" >&2
        exit 1
    fi
    UPDATE_PUBLIC_KEY="$derived_pub"
fi

BUILDINFO_LDFLAGS="-X grove/internal/buildinfo.Version=${VERSION} -X grove/internal/buildinfo.BuildNumber=${BUILD_NUMBER}"
GUI_TAGS="${GRAMMAR_TAGS} mygo_noinspector"
if [ -n "$UPDATE_PUBLIC_KEY" ]; then
    BUILDINFO_LDFLAGS="${BUILDINFO_LDFLAGS} -X grove/internal/buildinfo.UpdatePublicKey=${UPDATE_PUBLIC_KEY}"
    GUI_TAGS="${GUI_TAGS} mygo_updates"
fi

gui_ldflags() {
    target=$1
    extra=$2
    flags="-s -w ${BUILDINFO_LDFLAGS} -X github.com/egoist/mygo.production=1 -X github.com/egoist/mygo.packageVersion=${VERSION} -X github.com/egoist/mygo.packageIdentifier=com.grove.gitcontrol"
    if [ -n "$extra" ]; then
        flags="${extra} ${flags}"
    fi
    if [ -n "$UPDATE_PUBLIC_KEY" ]; then
        flags="${flags} -X github.com/egoist/mygo.packageUpdateFeed=${UPDATE_FEED_BASE_URL}/update-${target}.json -X github.com/egoist/mygo.packageUpdateKey=${UPDATE_PUBLIC_KEY} -X github.com/egoist/mygo.packageUpdateTarget=${target}"
    fi
    printf '%s' "$flags"
}

package_signed_update() {
    target=$1
    input=$2
    if [ "$SIGN_UPDATES" != "1" ]; then
        return 0
    fi
    prev_manifest=""
    if [ -n "$UPDATE_PREV_FEED_BASE_URL" ]; then
        prev_manifest="${UPDATE_PREV_FEED_BASE_URL}/update-${target}.json"
    fi
    "${STAGE_DIR}/grove-release" package \
        --target "$target" \
        --version "$VERSION" \
        --input "$input" \
        --out-dir "$OUT_DIR" \
        --base-url "$UPDATE_RELEASE_BASE_URL" \
        --prev-manifest "$prev_manifest" \
        --deltas "$UPDATE_DELTAS"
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

    package_signed_update "$target" "${STAGE_DIR}/${target}/Grove.app"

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

    package_signed_update "$target" "$pkg_dir"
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
    VERSION="$VERSION" OUT_DIR="$abs_out_dir" GRAMMAR_TAGS="$GRAMMAR_TAGS" \
        ./scripts/package-vscode.sh darwin-arm64
    for target in darwin-x64 win32-x64 win32-arm64; do
        VERSION="$VERSION" OUT_DIR="$abs_out_dir" SKIP_WEB_BUILD=1 GRAMMAR_TAGS="$GRAMMAR_TAGS" \
            ./scripts/package-vscode.sh "$target"
    done
fi

if [ -n "$ANDROID_APK" ]; then
    if [ ! -f "$ANDROID_APK" ]; then
        echo "error: ANDROID_APK not found: $ANDROID_APK" >&2
        exit 1
    fi
    if [ "$SIGN_UPDATES" = "1" ]; then
        echo "==> Packaging signed Android update (android-arm64)..."
        "${STAGE_DIR}/grove-release" package \
            --target "android-arm64" \
            --version "$VERSION" \
            --input "$ANDROID_APK" \
            --out-dir "$OUT_DIR" \
            --base-url "$UPDATE_RELEASE_BASE_URL"
    else
        cp "$ANDROID_APK" "${OUT_DIR}/$(basename "$ANDROID_APK")"
    fi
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
