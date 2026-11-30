#!/bin/sh
# Write the shell completions the release tarball and Homebrew cask share.
#
# Usage: completions.sh <updater-binary> <output-dir>
#
# completions/ is gitignored. GoReleaser archives completions/* and the cask
# links completions/updater.bash, completions/updater.zsh, and
# completions/updater.fish. This has to run after the universal binary exists
# and before archives are built.
#
# The universal binary links libUpdaterUI.dylib by @rpath and has no rpath
# yet: mkapp.sh adds those after this hook. Put the dylib beside the binary
# and add @executable_path first, or `updater completion` aborts in dyld.
# shellcheck shell=sh
set -eu

bin=${1:?usage: completions.sh <updater-binary> <output-dir>}
out=${2:?usage: completions.sh <updater-binary> <output-dir>}
root=$(cd -- "$(dirname "$0")/.." && pwd)
dylib="$root/cmd/updater/panelib/libUpdaterUI.dylib"

if [ ! -x "$bin" ]; then
	echo "updater binary is not executable: $bin" >&2
	exit 1
fi
if [ ! -f "$dylib" ]; then
	echo "missing panel library; run scripts/build-panel.sh" >&2
	exit 1
fi

bindir=$(cd -- "$(dirname "$bin")" && pwd)
bin="$bindir/$(basename "$bin")"
placed="$bindir/libUpdaterUI.dylib"
copied_dylib=0
cleanup() {
	if [ "$copied_dylib" -eq 1 ]; then
		rm -f "$placed"
	fi
}
trap cleanup EXIT

if [ ! -f "$placed" ]; then
	cp "$dylib" "$placed"
	chmod 755 "$placed"
	copied_dylib=1
fi

if ! otool -l "$bin" | awk '/cmd LC_RPATH/{p=1} p && /path /{print $2; p=0}' | grep -Fx '@executable_path' >/dev/null; then
	codesign --remove-signature "$bin" 2>/dev/null || true
	/usr/bin/install_name_tool -add_rpath '@executable_path' "$bin"
	codesign --force --sign - "$bin"
fi

mkdir -p "$out"
"$bin" completion bash >"$out/updater.bash"
"$bin" completion zsh >"$out/updater.zsh"
"$bin" completion fish >"$out/updater.fish"

for name in updater.bash updater.zsh updater.fish; do
	if [ ! -s "$out/$name" ]; then
		echo "completion file is empty: $out/$name" >&2
		exit 1
	fi
done
