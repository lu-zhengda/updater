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
	case "$dylib" in
	*.dSYM/*) continue ;;
	esac
	info=$(lipo -info "$dylib" 2>/dev/null || true)
	case "$info" in
	*arm64*x86_64*|*x86_64*arm64*) continue ;;
	esac
	nm -gU "$dylib" 2>/dev/null | grep -q ' _updater_ui_start$' || continue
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
if ! python3 - "$TARGET" <<'PY'
import struct, sys

MH_MAGIC_64 = 0xFEEDFACF
FAT_MAGIC = 0xCAFEBABE
FAT_MAGIC_64 = 0xCAFEBABF
LC_SEGMENT_64 = 0x19
LC_ID_DYLIB = 0xD
LC_RPATH = 0x8000001C
MH_DYLIB = 6
LC_LOAD_DYLIB = 0xC
LC_LOAD_WEAK_DYLIB = 0x80000018
LC_REEXPORT_DYLIB = 0x8000001F
LC_LOAD_UPWARD_DYLIB = 0x80000023
DYLIB_LOADS = {LC_LOAD_DYLIB, LC_LOAD_WEAK_DYLIB, LC_REEXPORT_DYLIB, LC_LOAD_UPWARD_DYLIB}
BANNED = (b"/Users", b"/home", b"Toolchains", b"/Applications/Xcode")
WANT_ID = b"@rpath/libUpdaterUI.dylib"
WANT_RPATH = b"@executable_path"

def scrub(data, off, cmd, cmdsize, deps):
    i = off + 8
    stop = off + cmdsize
    while i < stop:
        if data[i] == 0:
            i += 1
            continue
        j = i
        while j < stop and data[j] != 0:
            j += 1
        raw = bytes(data[i:j])
        if any(piece in raw for piece in BANNED):
            if cmd in DYLIB_LOADS:
                deps.append("%#x:%s" % (cmd, raw.rsplit(b"/", 1)[-1].decode("ascii", "replace")))
            else:
                repl = WANT_ID if cmd == LC_ID_DYLIB else WANT_RPATH
                if len(repl) > j - i:
                    raise SystemExit("toolchain path slot is too short")
                data[i:j] = repl + b"\0" * (j - i - len(repl))
        i = j + 1

def path_byte(value):
    return value in (ord("/"), ord("@"), ord("."), ord("-"), ord("_"), ord("+")) or 48 <= value <= 57 or 65 <= value <= 90 or 97 <= value <= 122

def scrub_slice(data, base, size):
    end = base + size
    for piece in BANNED:
        pos = base
        while pos < end:
            idx = data.find(piece, pos, end)
            if idx < 0:
                break
            s = idx
            while s > base and path_byte(data[s - 1]):
                s -= 1
            e = idx + len(piece)
            while e < end and path_byte(data[e]):
                e += 1
            if data[s] in (ord("/"), ord("@")):
                repl = WANT_RPATH if e - s >= len(WANT_RPATH) else b""
                data[s:e] = repl + b"\0" * (e - s - len(repl))
            pos = idx + len(piece)

def add_install_name(data, base, size):
    filetype = struct.unpack_from("<I", data, base + 12)[0]
    if filetype != MH_DYLIB:
        return False
    ncmds, sizeofcmds = struct.unpack_from("<II", data, base + 16)
    header_end = base + 32 + sizeofcmds
    off = base + 32
    first = None
    for _ in range(ncmds):
        cmd, cmdsize = struct.unpack_from("<II", data, off)
        if cmd == LC_SEGMENT_64 and cmdsize >= 72:
            nsects = struct.unpack_from("<I", data, off + 64)[0]
            sect = off + 72
            for _s in range(nsects):
                if sect + 80 > off + cmdsize:
                    break
                sect_off = struct.unpack_from("<I", data, sect + 48)[0]
                if sect_off and (first is None or sect_off < first):
                    first = sect_off
                sect += 80
        off += cmdsize
    if first is None:
        return False
    name_space = (len(WANT_ID) + 1 + 7) & ~7
    cmdsize = 24 + name_space
    if base + first - header_end < cmdsize or header_end + cmdsize > base + size:
        return False
    blob = struct.pack("<IIIIII", LC_ID_DYLIB, cmdsize, 24, 0, 0x10000, 0x10000)
    blob += WANT_ID + b"\0" * (name_space - len(WANT_ID))
    data[header_end:header_end + cmdsize] = blob
    struct.pack_into("<II", data, base + 16, ncmds + 1, sizeofcmds + cmdsize)
    return True

def patch(data, base, size, deps):
    if struct.unpack_from("<I", data, base)[0] != MH_MAGIC_64:
        raise SystemExit("panel library slice is not a 64-bit Mach-O")
    ncmds, sizeofcmds = struct.unpack_from("<II", data, base + 16)
    off = base + 32
    end = off + sizeofcmds
    if end > base + size:
        raise SystemExit("load commands exceed the slice")
    saw_id = False
    for _ in range(ncmds):
        cmd, cmdsize = struct.unpack_from("<II", data, off)
        if cmdsize < 8 or off + cmdsize > end:
            raise SystemExit("bad load command")
        if cmd == LC_ID_DYLIB:
            saw_id = True
        if cmd == LC_ID_DYLIB and cmdsize >= 12:
            stroff = struct.unpack_from("<I", data, off + 8)[0]
            start = off + stroff
            stop = off + cmdsize
            if not (off < start < stop):
                raise SystemExit("install name is outside its load command")
            raw = bytes(data[start:stop]).split(b"\0", 1)[0]
            if raw != WANT_ID:
                if len(WANT_ID) + 1 > stop - start:
                    kind = "absolute" if raw.startswith(b"/") else "relative"
                    raise SystemExit("install name slot is too short (%s)" % kind)
                data[start:stop] = WANT_ID + b"\0" * (stop - start - len(WANT_ID))
        scrub(data, off, cmd, cmdsize, deps)
        off += cmdsize
    scrub_slice(data, base, size)
    if not saw_id and not add_install_name(data, base, size):
        filetype = struct.unpack_from("<I", data, base + 12)[0]
        raise SystemExit("panel library has no install name slot filetype=%s" % filetype)

path = sys.argv[1]
data = bytearray(open(path, "rb").read())
deps = []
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
        patch(data, offset, size, deps)
else:
    patch(data, 0, len(data), deps)
if deps:
    raise SystemExit("panel library still links a toolchain dylib " + " ".join(deps))
leaf = b"libUpdaterUI.dylib"
pos = 0
while True:
    idx = data.find(leaf, pos)
    if idx < 0:
        break
    start = idx
    while start > 0 and data[start - 1] != 0:
        start -= 1
        if idx - start > 1024:
            start = idx
            break
    raw = bytes(data[start:idx + len(leaf)])
    if raw != WANT_ID and len(raw) >= len(WANT_ID) and (raw.startswith(b"/") or raw.startswith(b"@") or raw == leaf):
        data[start:start + len(raw)] = WANT_ID + b"\0" * (len(raw) - len(WANT_ID))
    pos = idx + len(leaf)
if WANT_ID not in data:
    magic = struct.unpack_from("<I", data, 0)[0]
    ncmds = struct.unpack_from("<I", data, 16)[0] if magic == MH_MAGIC_64 else -1
    raise SystemExit("panel library install name was not set magic=%#x ncmds=%s" % (magic, ncmds))
open(path, "wb").write(data)
PY
then
	echo "panel load commands:" >&2
	otool -l "$TARGET" | awk '/^ *cmd / { print $2 }' >&2
	exit 1
fi
codesign --force --sign - "$TARGET"

if otool -l "$TARGET" | grep -Eq '/Users|/home|Toolchains|/Applications/Xcode'; then
	echo "panel library still has a local or toolchain path" >&2
	otool -l "$TARGET" | awk '
		/^ *cmd / { command = $2 }
		/\/Users|\/home|Toolchains|\/Applications\/Xcode/ {
			line = $0
			gsub(/\/Users[^ ]*/, "PATH", line)
			gsub(/\/home[^ ]*/, "PATH", line)
			gsub(/\/Applications\/Xcode[^ ]*/, "PATH", line)
			gsub(/Toolchains/, "PATH", line)
			print command, line
		}
	' >&2
	exit 1
fi

nm -gU "$TARGET" | grep -q ' _updater_ui_start$'
nm -gU "$TARGET" | grep -q ' _updater_ui_set_state$'
nm -gU "$TARGET" | grep -q ' _updater_ui_set_icon$'
nm -gU "$TARGET" | grep -q ' _updater_ui_show$'
nm -gU "$TARGET" | grep -q ' _updater_ui_stop$'
chmod 755 "$TARGET"
echo "built $TARGET"
