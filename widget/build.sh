#!/bin/sh
# Build wx's desktop widget: the weather on the desktop, under every window
# (now, next 24 hours, 7 days; click to open wx). Reads `wx -json`.
#
#   widget/build.sh              build, install and start it
#   widget/build.sh login        also start it at login (a LaunchAgent)
#   widget/build.sh uninstall    stop and remove it
#
# DEST: where the app goes (default ~/.local/state/wx).
# Settings: defaults write local.wx.widget theme railscasts   # gruvbox (default), classic, graphite
#           defaults write local.wx.widget opacity 0.3
#           defaults write local.wx.widget interval -int 300
set -eu

HERE=$(cd "$(dirname "$0")" && pwd)
DEST=${DEST:-$HOME/.local/state/wx}
APP="$DEST/wx-widget.app"
ID=local.wx.widget
AGENT="$HOME/Library/LaunchAgents/$ID.plist"

stop() { pkill -f "${APP}/Contents/MacOS/wx-widget" 2>/dev/null || true; }

if [ "${1:-}" = uninstall ]; then
	launchctl bootout "gui/$(id -u)/$ID" 2>/dev/null || true
	rm -f "$AGENT"
	stop
	rm -rf "$APP"
	echo "removed $APP"
	exit 0
fi

WORK=$(mktemp -d)
trap 'rm -rf "$WORK"' EXIT

echo "compiling…"
swiftc -O -parse-as-library -target "$(uname -m)-apple-macos14.0" "$HERE/main.swift" -o "$WORK/wx-widget"

echo "drawing the icon…"
SET="$WORK/icon.iconset"
mkdir -p "$SET"
for s in 16 32 128 256 512; do
	rsvg-convert -w $s -h $s "$HERE/icon.svg" -o "$SET/icon_${s}x${s}.png"
	rsvg-convert -w $((s * 2)) -h $((s * 2)) "$HERE/icon.svg" -o "$SET/icon_${s}x${s}@2x.png"
done
iconutil -c icns "$SET" -o "$WORK/icon.icns"

echo "installing ${APP}…"
stop
rm -rf "$APP"
mkdir -p "$APP/Contents/MacOS" "$APP/Contents/Resources"
cp "$WORK/wx-widget" "$APP/Contents/MacOS/"
cp "$WORK/icon.icns" "$APP/Contents/Resources/icon.icns"
cat >"$APP/Contents/Info.plist" <<EOF
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict>
	<key>CFBundleIdentifier</key><string>$ID</string>
	<key>CFBundleName</key><string>wx widget</string>
	<key>CFBundleExecutable</key><string>wx-widget</string>
	<key>CFBundleIconFile</key><string>icon</string>
	<key>CFBundlePackageType</key><string>APPL</string>
	<key>CFBundleShortVersionString</key><string>1.0</string>
	<key>LSMinimumSystemVersion</key><string>14.0</string>
	<key>LSUIElement</key><true/>
</dict></plist>
EOF
codesign --force --sign - "$APP" 2>/dev/null

if [ "${1:-}" = login ]; then
	cat >"$AGENT" <<EOF
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict>
	<key>Label</key><string>$ID</string>
	<key>ProgramArguments</key><array><string>${APP}/Contents/MacOS/wx-widget</string></array>
	<key>RunAtLoad</key><true/>
	<key>KeepAlive</key><dict><key>SuccessfulExit</key><false/></dict>
</dict></plist>
EOF
	launchctl bootout "gui/$(id -u)/$ID" 2>/dev/null || true
	launchctl bootstrap "gui/$(id -u)" "$AGENT"
	echo "started; starts at login too ($AGENT)"
else
	open "$APP"
	echo "started (widget/build.sh login: start it at login too)"
fi
