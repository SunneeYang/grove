#!/bin/sh
set -eu

cd "$(dirname "$0")/.."
app=dist/Grove.app
contents=$app/Contents

mkdir -p "$contents/MacOS"
install -m 755 bin/grove-gui "$contents/MacOS/Grove"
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

codesign --force --deep --sign - "$app"
