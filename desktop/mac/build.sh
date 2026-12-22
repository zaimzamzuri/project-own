#!/bin/sh
# Builds "Project OWN Desktop.app" for Macs with Apple silicon, and
# OwnDesktop-mac.zip with it inside. Needs Apple's command line tools
# (xcode-select --install), nothing else.
#   sh build.sh [VERSION]
set -eu
cd "$(dirname "$0")"
VERSION=${1:-0.0.0}
APP="build/Project OWN Desktop.app"
rm -rf ./build ./OwnDesktop-mac.zip
mkdir -p "$APP/Contents/MacOS" "$APP/Contents/Resources"
xcrun swiftc -O -swift-version 5 -target arm64-apple-macos13.0 -o "$APP/Contents/MacOS/OwnDesktop" OwnDesktop.swift
# The program draws its own icon, so on an Intel Mac that takes a copy that runs there.
DRAW="$APP/Contents/MacOS/OwnDesktop"
if [ "$(uname -m)" != arm64 ]; then
  DRAW=build/draw
  xcrun swiftc -swift-version 5 -target x86_64-apple-macos13.0 -o "$DRAW" OwnDesktop.swift
fi
"$DRAW" --make-icon build/icon.iconset
iconutil -c icns -o "$APP/Contents/Resources/icon.icns" build/icon.iconset
sed "s/@VERSION@/$VERSION/g" Info.plist > "$APP/Contents/Info.plist"
plutil -lint -s "$APP/Contents/Info.plist"
# Signed for this Mac only (there's no paid Apple certificate yet), with the
# one permission it needs: to run a virtual machine.
codesign --force --sign - --entitlements OwnDesktop.entitlements "$APP"
codesign --verify --strict "$APP"
ditto -c -k --keepParent "$APP" OwnDesktop-mac.zip
echo "Built $(pwd)/OwnDesktop-mac.zip ($(stat -f %z OwnDesktop-mac.zip) bytes)"
