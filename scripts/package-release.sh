#!/bin/sh
set -eu

# Builds and packages all macOS (arm64, amd64), Windows (amd64, arm64), and
# Linux CLI/Agent (amd64, arm64) release archives, plus SHA256SUMS.txt (and
# optional Ed25519 SHA256SUMS.txt.sig when GROVE_RELEASE_SIGN_KEY is set).

cd "$(dirname "$0")/.."

VERSION="${VERSION:-0.5.0}"
BUILD_NUMBER="${BUILD_NUMBER:-5}"
BUNDLE_GIT="${BUNDLE_GIT:-1}"
INCLUDE_VSCODE="${INCLUDE_VSCODE:-1}"
GRAMMAR_TAGS="${GRAMMAR_TAGS:-grammar_subset gotreesitter_no_copyleft grammar_subset_bash grammar_subset_c grammar_subset_c_sharp grammar_subset_cpp grammar_subset_css grammar_subset_go grammar_subset_html grammar_subset_javascript grammar_subset_json grammar_subset_lua grammar_subset_proto grammar_subset_python grammar_subset_rust grammar_subset_sql grammar_subset_toml grammar_subset_tsx grammar_subset_typescript grammar_subset_yaml}"

OUT_DIR="dist/release-v${VERSION}"
STAGE_DIR=".cache/release-stage-v${VERSION}"
rm -rf "$OUT_DIR" "$STAGE_DIR"
mkdir -p "$OUT_DIR" "$STAGE_DIR"

build_darwin() {
    arch=$1
    echo "==> Building darwin/${arch}..."
    mkdir -p "${STAGE_DIR}/darwin-${arch}"
    GOOS=darwin GOARCH="$arch" CGO_ENABLED=0 go build -trimpath \
        -tags "$GRAMMAR_TAGS" -ldflags="-s -w" \
        -o "${STAGE_DIR}/darwin-${arch}/grove" ./cmd/grove
    GOOS=darwin GOARCH="$arch" CGO_ENABLED=0 go build -trimpath \
        -tags "$GRAMMAR_TAGS mygo_noinspector" \
        -ldflags="-s -w -X github.com/egoist/mygo.production=1" \
        -o "${STAGE_DIR}/darwin-${arch}/grove-gui" ./cmd/grove-gui

    VERSION="$VERSION" BUILD_NUMBER="$BUILD_NUMBER" APP_ARCH="$arch" \
        APP_BIN="${STAGE_DIR}/darwin-${arch}/grove-gui" \
        APP_OUT="${STAGE_DIR}/darwin-${arch}/Grove.app" \
        BUNDLE_GIT="$BUNDLE_GIT" \
        ./scripts/package-app.sh

    APP_OUT="${STAGE_DIR}/darwin-${arch}/Grove.app" \
        DMG_OUT="${OUT_DIR}/Grove-v${VERSION}-darwin-${arch}.dmg" \
        ./scripts/package-dmg.sh

    tar -C "${STAGE_DIR}/darwin-${arch}" -czf \
        "${OUT_DIR}/grove-cli-v${VERSION}-darwin-${arch}.tar.gz" grove
}

build_windows() {
    arch=$1
    echo "==> Building windows/${arch}..."
    pkg_name="Grove-v${VERSION}-windows-${arch}"
    pkg_dir="${STAGE_DIR}/windows-${arch}/${pkg_name}"
    mkdir -p "$pkg_dir"

    GOOS=windows GOARCH="$arch" CGO_ENABLED=0 go build -trimpath \
        -tags "$GRAMMAR_TAGS" -ldflags="-s -w" \
        -o "${pkg_dir}/grove.exe" ./cmd/grove
    GOOS=windows GOARCH="$arch" CGO_ENABLED=0 go build -trimpath \
        -tags "$GRAMMAR_TAGS mygo_noinspector" \
        -ldflags="-H=windowsgui -s -w -X github.com/egoist/mygo.production=1" \
        -o "${pkg_dir}/grove-gui.exe" ./cmd/grove-gui

    cp LICENSE README.md "$pkg_dir/"
    if [ "$BUNDLE_GIT" = "1" ]; then
        ./scripts/fetch-bundled-git.sh windows "$arch" "${pkg_dir}/git"
        cp "${pkg_dir}/git/THIRD_PARTY_GIT_NOTICE.txt" "${pkg_dir}/THIRD_PARTY_GIT_NOTICE.txt"
    fi

    (cd "${STAGE_DIR}/windows-${arch}" && zip -r -q "../../../${OUT_DIR}/${pkg_name}.zip" "$pkg_name")
    (cd "$pkg_dir" && zip -q "../../../../${OUT_DIR}/grove-cli-v${VERSION}-windows-${arch}.zip" grove.exe LICENSE README.md)
}

build_linux() {
    arch=$1
    echo "==> Building linux/${arch}..."
    mkdir -p "${STAGE_DIR}/linux-${arch}"
    GOOS=linux GOARCH="$arch" CGO_ENABLED=0 go build -trimpath \
        -tags "$GRAMMAR_TAGS" -ldflags="-s -w" \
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

(
    cd "$OUT_DIR"
    if [ "$INCLUDE_VSCODE" = "1" ]; then
        shasum -a 256 \
            "Grove-v${VERSION}-darwin-arm64.dmg" \
            "Grove-v${VERSION}-darwin-amd64.dmg" \
            "grove-cli-v${VERSION}-darwin-arm64.tar.gz" \
            "grove-cli-v${VERSION}-darwin-amd64.tar.gz" \
            "Grove-v${VERSION}-windows-amd64.zip" \
            "Grove-v${VERSION}-windows-arm64.zip" \
            "grove-cli-v${VERSION}-windows-amd64.zip" \
            "grove-cli-v${VERSION}-windows-arm64.zip" \
            "grove-cli-v${VERSION}-linux-amd64.tar.gz" \
            "grove-cli-v${VERSION}-linux-arm64.tar.gz" \
            "grove-vscode-v${VERSION}-darwin-arm64.vsix" \
            "grove-vscode-v${VERSION}-darwin-x64.vsix" \
            "grove-vscode-v${VERSION}-win32-x64.vsix" \
            "grove-vscode-v${VERSION}-win32-arm64.vsix" \
            > SHA256SUMS.txt
    else
        shasum -a 256 \
            "Grove-v${VERSION}-darwin-arm64.dmg" \
            "Grove-v${VERSION}-darwin-amd64.dmg" \
            "grove-cli-v${VERSION}-darwin-arm64.tar.gz" \
            "grove-cli-v${VERSION}-darwin-amd64.tar.gz" \
            "Grove-v${VERSION}-windows-amd64.zip" \
            "Grove-v${VERSION}-windows-arm64.zip" \
            "grove-cli-v${VERSION}-windows-amd64.zip" \
            "grove-cli-v${VERSION}-windows-arm64.zip" \
            "grove-cli-v${VERSION}-linux-amd64.tar.gz" \
            "grove-cli-v${VERSION}-linux-arm64.tar.gz" \
            > SHA256SUMS.txt
    fi
)

if [ -n "${GROVE_RELEASE_SIGN_KEY:-}" ]; then
    echo "==> Signing SHA256SUMS.txt with Ed25519 key..."
    openssl pkeyutl -sign -inkey "$GROVE_RELEASE_SIGN_KEY" -rawin \
        -in "${OUT_DIR}/SHA256SUMS.txt" \
        -out "${OUT_DIR}/SHA256SUMS.txt.sig"
fi

rm -rf "$STAGE_DIR"
ls -lh "$OUT_DIR"
cat "${OUT_DIR}/SHA256SUMS.txt"
