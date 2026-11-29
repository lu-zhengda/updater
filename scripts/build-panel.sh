#!/bin/sh
# Build the universal UpdaterUI dylib the menu bar panel links.
# The install name is @rpath/libUpdaterUI.dylib. Absolute and toolchain
# rpaths are removed so the binary does not carry a machine path.
set -eu

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
OUT="$ROOT/cmd/updater/panelib"
mkdir -p "$OUT"

build_arch() {
	arch="$1"
	swift build -c release --package-path "$ROOT/ui" --arch "$arch" --static-swift-stdlib
}

want_arm=1
want_intel=1
if [ "${PANEL_HOST_ONLY:-}" = 1 ]; then
	case "$(uname -m)" in
	arm64) want_intel=0 ;;
	x86_64) want_arm=0 ;;
	*)
		echo "panel build does not know this host" >&2
		exit 1
		;;
	esac
fi
if [ "$want_arm" = 1 ]; then
	build_arch arm64
fi
if [ "$want_intel" = 1 ]; then
	build_arch x86_64
fi

arm=""
intel=""
for dylib in $(find "$ROOT/ui/.build" -name libUpdaterUI.dylib -type f); do
	case "$dylib" in
	*/release/*) ;;
	*) continue ;;
	esac
	info=$(lipo -info "$dylib" 2>/dev/null || true)
	case "$info" in
	*arm64*x86_64*|*x86_64*arm64*) continue ;;
	esac
	case "$info" in
	*arm64*) arm="$dylib" ;;
	*x86_64*) intel="$dylib" ;;
	esac
done

if [ "$want_arm" = 1 ] && [ -z "$arm" ]; then
	echo "panel build did not produce arm64" >&2
	exit 1
fi
if [ "$want_intel" = 1 ] && [ -z "$intel" ]; then
	echo "panel build did not produce x86_64" >&2
	exit 1
fi

if [ -n "$arm" ] && [ -n "$intel" ] && [ "$arm" != "$intel" ]; then
	lipo -create "$arm" "$intel" -output "$OUT/libUpdaterUI.dylib"
elif [ -n "$arm" ]; then
	cp "$arm" "$OUT/libUpdaterUI.dylib"
else
	cp "$intel" "$OUT/libUpdaterUI.dylib"
fi

TARGET="$OUT/libUpdaterUI.dylib"
install_name_tool -id @rpath/libUpdaterUI.dylib "$TARGET"
otool -l "$TARGET" | awk '/cmd LC_RPATH/{p=1} p && /path /{print $2; p=0}' | while read -r rpath; do
	case "$rpath" in
	@*) ;;
	*)
		install_name_tool -delete_rpath "$rpath" "$TARGET"
		;;
	esac
done

if otool -l "$TARGET" | grep -Eq '/Users|/home|Toolchains|/Applications/Xcode'; then
	echo "panel library still has a local or toolchain path" >&2
	exit 1
fi

nm -gU "$TARGET" | grep -q ' _updater_ui_start$'
nm -gU "$TARGET" | grep -q ' _updater_ui_set_state$'
nm -gU "$TARGET" | grep -q ' _updater_ui_set_icon$'
nm -gU "$TARGET" | grep -q ' _updater_ui_show$'
nm -gU "$TARGET" | grep -q ' _updater_ui_stop$'
chmod 755 "$TARGET"
echo "built $TARGET"
