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
	swift build -c release --package-path "$ROOT/ui" --arch "$arch" --static-swift-stdlib \
		-Xlinker -install_name -Xlinker @rpath/libUpdaterUI.dylib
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
# A static Swift stdlib leaves the string table where install_name_tool cannot
# edit it. Rewrite the install name and absolute rpaths in place instead.
codesign --remove-signature "$TARGET" 2>/dev/null || true
python3 - "$TARGET" <<'PY'
import struct, sys

MH_MAGIC_64 = 0xFEEDFACF
FAT_MAGIC = 0xCAFEBABE
FAT_MAGIC_64 = 0xCAFEBABF
LC_ID_DYLIB = 0xD
LC_RPATH = 0x8000001C
WANT_ID = b"@rpath/libUpdaterUI.dylib"
WANT_RPATH = b"@executable_path"

def rewrite(data, off, cmdsize, stroff):
    start = off + stroff
    stop = off + cmdsize
    if not (off < start < stop):
        raise SystemExit("load command string is outside the command")
    raw = bytes(data[start:stop]).split(b"\0", 1)[0]
    return raw, start, stop

def patch(data, base, size):
    if struct.unpack_from("<I", data, base)[0] != MH_MAGIC_64:
        raise SystemExit("panel library slice is not a 64-bit Mach-O")
    ncmds, sizeofcmds = struct.unpack_from("<II", data, base + 16)
    off = base + 32
    end = off + sizeofcmds
    if end > base + size:
        raise SystemExit("load commands exceed the slice")
    for _ in range(ncmds):
        cmd, cmdsize = struct.unpack_from("<II", data, off)
        if cmdsize < 8 or off + cmdsize > end:
            raise SystemExit("bad load command")
        if cmd in (LC_RPATH, LC_ID_DYLIB):
            if cmdsize < 12:
                raise SystemExit("bad load command")
            stroff = struct.unpack_from("<I", data, off + 8)[0]
        else:
            stroff = 0
        if cmd == LC_RPATH:
            raw, start, stop = rewrite(data, off, cmdsize, stroff)
            if not raw.startswith(b"@"):
                if len(WANT_RPATH) + 1 > stop - start:
                    raise SystemExit("rpath slot is too short")
                data[start:stop] = WANT_RPATH + b"\0" * (stop - start - len(WANT_RPATH))
        elif cmd == LC_ID_DYLIB:
            raw, start, stop = rewrite(data, off, cmdsize, stroff)
            if raw != WANT_ID:
                if len(WANT_ID) + 1 > stop - start:
                    raise SystemExit("install name does not fit")
                data[start:stop] = WANT_ID + b"\0" * (stop - start - len(WANT_ID))
        off += cmdsize

path = sys.argv[1]
data = bytearray(open(path, "rb").read())
magic = struct.unpack_from(">I", data, 0)[0]
if magic in (FAT_MAGIC, FAT_MAGIC_64):
    count = struct.unpack_from(">I", data, 4)[0]
    wide = magic == FAT_MAGIC_64
    step = 32 if wide else 20
    for i in range(count):
        at = 8 + i * step
        if wide:
            offset, size = struct.unpack_from(">QQ", data, at + 8)
        else:
            offset, size = struct.unpack_from(">II", data, at + 8)
        patch(data, offset, size)
else:
    patch(data, 0, len(data))
open(path, "wb").write(data)
PY
codesign --force --sign - "$TARGET"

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
