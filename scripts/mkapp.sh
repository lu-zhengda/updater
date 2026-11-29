#!/bin/sh
# Assemble Updater.app from a built updater binary.
#
# Usage: scripts/mkapp.sh <updater-binary> <version> <output-dir>
# Produces <output-dir>/Updater.app with the binary, Info.plist, and icon.
#
# Set MACOS_SIGNING_IDENTITY to an Apple-issued signing identity for a stable
# designated requirement across builds. That path signs the Mach-O and then
# the bundle with the hardened runtime, a secure timestamp, and
# packaging/entitlements.plist. Set MACOS_KEYCHAIN_PATH to the temporary
# keychain created by the release workflow. Local builds fall back to ad-hoc
# bundle signing so the executable, Info.plist, and resources still form one
# coherent code object.
set -eu

BIN="$1"
VERSION="$2"
OUT="$3"
ROOT="$(cd "$(dirname "$0")/.." && pwd)"

APP="$OUT/Updater.app"
DYLIB="$ROOT/cmd/updater/panelib/libUpdaterUI.dylib"
if [ ! -f "$DYLIB" ]; then
	echo "missing panel library; run scripts/build-panel.sh" >&2
	exit 1
fi
rm -rf "$APP"
mkdir -p "$APP/Contents/MacOS" "$APP/Contents/Resources" "$APP/Contents/Frameworks"

add_panel_rpath() {
	bin="$1"
	rpath="$2"
	if otool -l "$bin" | awk '/cmd LC_RPATH/{p=1} p && /path /{print $2; p=0}' | grep -Fx "$rpath" >/dev/null; then
		return 0
	fi
	/usr/bin/install_name_tool -add_rpath "$rpath" "$bin"
}
codesign --remove-signature "$BIN" 2>/dev/null || true
add_panel_rpath "$BIN" "@executable_path/../Frameworks"
add_panel_rpath "$BIN" "@executable_path"
add_panel_rpath "$BIN" "@executable_path/Updater.app/Contents/Frameworks"
codesign --force --sign - "$BIN"
cp "$BIN" "$APP/Contents/MacOS/updater"
chmod 755 "$APP/Contents/MacOS/updater"
cp "$DYLIB" "$APP/Contents/Frameworks/libUpdaterUI.dylib"
chmod 755 "$APP/Contents/Frameworks/libUpdaterUI.dylib"
cp "$ROOT/packaging/Updater.icns" "$APP/Contents/Resources/Updater.icns"
sed "s/__VERSION__/${VERSION#v}/g" "$ROOT/packaging/Info.plist" > "$APP/Contents/Info.plist"

plutil -lint "$APP/Contents/Info.plist" >/dev/null

BUNDLE_ID="$(/usr/libexec/PlistBuddy -c 'Print :CFBundleIdentifier' "$APP/Contents/Info.plist")"
SIGNING_IDENTITY="${MACOS_SIGNING_IDENTITY:--}"
ENTITLEMENTS="$ROOT/packaging/entitlements.plist"

# Sign the nested Mach-O first, then the bundle, so the bundle seal covers the
# signed executable. Entitlements are passed on both: the final bundle
# signature is what Gatekeeper records, and it must carry them too.
codesign_target() {
	if [ -n "${MACOS_KEYCHAIN_PATH:-}" ]; then
		/usr/bin/codesign \
			--force \
			--sign "$SIGNING_IDENTITY" \
			--keychain "$MACOS_KEYCHAIN_PATH" \
			--identifier "$BUNDLE_ID" \
			--options runtime \
			--timestamp \
			--entitlements "$ENTITLEMENTS" \
			"$1"
	else
		/usr/bin/codesign \
			--force \
			--sign "$SIGNING_IDENTITY" \
			--identifier "$BUNDLE_ID" \
			--options runtime \
			--timestamp \
			--entitlements "$ENTITLEMENTS" \
			"$1"
	fi
}

sign_library() {
	if [ -n "${MACOS_KEYCHAIN_PATH:-}" ]; then
		/usr/bin/codesign \
			--force \
			--sign "$SIGNING_IDENTITY" \
			--keychain "$MACOS_KEYCHAIN_PATH" \
			--identifier "com.updater.app.ui" \
			--options runtime \
			--timestamp \
			"$APP/Contents/Frameworks/libUpdaterUI.dylib"
	elif [ "$SIGNING_IDENTITY" = "-" ]; then
		/usr/bin/codesign \
			--force \
			--sign - \
			--identifier "com.updater.app.ui" \
			"$APP/Contents/Frameworks/libUpdaterUI.dylib"
	else
		/usr/bin/codesign \
			--force \
			--sign "$SIGNING_IDENTITY" \
			--identifier "com.updater.app.ui" \
			--options runtime \
			--timestamp \
			"$APP/Contents/Frameworks/libUpdaterUI.dylib"
	fi
}

sign_library

if [ "$SIGNING_IDENTITY" = "-" ]; then
	/usr/bin/codesign \
		--force \
		--sign - \
		--identifier "$BUNDLE_ID" \
		"$APP"
	SIGNING_DESCRIPTION="ad-hoc"
else
	if [ ! -f "$ENTITLEMENTS" ]; then
		echo "missing entitlements: $ENTITLEMENTS" >&2
		exit 1
	fi
	plutil -lint "$ENTITLEMENTS" >/dev/null
	codesign_target "$APP/Contents/MacOS/updater"
	codesign_target "$APP"
	SIGNING_DESCRIPTION="$SIGNING_IDENTITY"
fi

/usr/bin/codesign --verify --deep --strict --verbose=2 "$APP"
echo "built $APP (version ${VERSION#v}, signed: $SIGNING_DESCRIPTION)"
