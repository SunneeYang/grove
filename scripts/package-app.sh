#!/bin/sh
set -eu

cd "$(dirname "$0")/.."
app=dist/Grove.app
contents=$app/Contents
icon=assets/icon/Grove.icns

if [ ! -f "$icon" ] || [ assets/icon/Grove.svg -nt "$icon" ]; then
    ./scripts/build-icon.sh
fi
mkdir -p "$contents/MacOS" "$contents/Resources"
install -m 755 bin/grove-gui "$contents/MacOS/Grove"
install -m 644 "$icon" "$contents/Resources/Grove.icns"
cat > "$contents/Info.plist" <<'PLIST'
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
    <string>0.1.0</string>
    <key>CFBundleVersion</key>
    <string>1</string>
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

touch "$app"
codesign --force --deep --sign - "$app"
