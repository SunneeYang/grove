#!/bin/sh
set -eu

# Packages a macOS .app bundle into a compressed .dmg with an Applications
# symlink using macOS native hdiutil (ULFO / LZFSE compression, macOS 10.11+).
#
# Usage:
#   APP_OUT=dist/Grove.app DMG_OUT=dist/Grove.dmg ./scripts/package-dmg.sh

cd "$(dirname "$0")/.."

APP_OUT="${APP_OUT:-dist/Grove.app}"
DMG_OUT="${DMG_OUT:-dist/Grove.dmg}"
VOL_NAME="${VOL_NAME:-Grove}"

if [ ! -d "$APP_OUT" ]; then
    echo "package-dmg: app bundle not found: $APP_OUT" >&2
    exit 1
fi

stage_dir="$(mktemp -d "${TMPDIR:-/tmp}/grove-dmg.XXXXXX")"
trap 'rm -rf "$stage_dir"' EXIT INT TERM

mkdir -p "$(dirname "$DMG_OUT")"
ditto "$APP_OUT" "$stage_dir/$(basename "$APP_OUT")"
ln -s /Applications "$stage_dir/Applications"

rm -f "$DMG_OUT"
hdiutil create \
    -volname "$VOL_NAME" \
    -srcfolder "$stage_dir" \
    -ov \
    -format ULFO \
    -quiet \
    "$DMG_OUT"
