#!/bin/sh
set -eu

cd "$(dirname "$0")/.."
APP_VERSION="${VERSION:-0.6.0}"
APP_BUILD="${BUILD_NUMBER:-6}"
APP_ARCH="${APP_ARCH:-$(go env GOARCH)}"
APP_BIN="${APP_BIN:-bin/grove-gui}"
APP_OUT="${APP_OUT:-dist/Grove.app}"
BUNDLE_GIT="${BUNDLE_GIT:-1}"

contents="${APP_OUT}/Contents"
icon=assets/icon/Grove.icns

if [ ! -f "$icon" ] || [ assets/icon/Grove.svg -nt "$icon" ]; then
    ./scripts/build-icon.sh
fi
rm -rf "$APP_OUT"
mkdir -p "$contents/MacOS" "$contents/Resources"
install -m 755 "$APP_BIN" "$contents/MacOS/Grove"
install -m 644 "$icon" "$contents/Resources/Grove.icns"

if [ "$BUNDLE_GIT" = "1" ]; then
    ./scripts/fetch-bundled-git.sh darwin "$APP_ARCH" "$contents/Resources/git"
    cp "$contents/Resources/git/THIRD_PARTY_GIT_NOTICE.txt" "$contents/Resources/THIRD_PARTY_GIT_NOTICE.txt"
fi

cat > "$contents/Info.plist" <<PLIST
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
    <key>CFBundleName</key>
    <string>Grove</string>
    <key>CFBundleIdentifier</key>
    <string>com.grove.gitcontrol</string>
    <key>CFBundleExecutable</key>
    <string>Grove</string>
    <key>CFBundleIconFile</key>
    <string>Grove</string>
    <key>CFBundleShortVersionString</key>
    <string>${APP_VERSION}</string>
    <key>CFBundleVersion</key>
    <string>${APP_BUILD}</string>
    <key>CFBundlePackageType</key>
    <string>APPL</string>
    <key>NSHighResolutionCapable</key>
    <true/>
    <key>LSMinimumSystemVersion</key>
    <string>13.0</string>
    <key>NSSupportsAutomaticGraphicsSwitching</key>
    <true/>
</dict>
</plist>
PLIST

touch "$APP_OUT"
# Sign embedded Mach-O binaries first when bundled Git is present, then sign the app bundle.
if [ "$BUNDLE_GIT" = "1" ]; then
    find "$contents/Resources/git" -type f \( -perm -111 -o -name '*.dylib' -o -name '*.so' \) -print0 | \
        while IFS= read -r -d '' bin; do
            if file -b "$bin" | grep -q "Mach-O"; then
                codesign --force --sign - "$bin" >/dev/null 2>&1 || true
            fi
        done
fi
codesign --force --sign - "$APP_OUT"
