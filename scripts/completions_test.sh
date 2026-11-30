#!/bin/sh
# The release hook runs the universal binary before mkapp.sh adds rpaths.
# v0.26.0 aborted there: dyld found no LC_RPATH for @rpath/libUpdaterUI.dylib.
# shellcheck shell=sh
set -eu

root=$(cd -- "$(dirname "$0")/.." && pwd)
script=$root/scripts/completions.sh

fail() {
	echo "FAIL: $*" >&2
	exit 1
}

if [ ! -f "$script" ]; then
	fail "missing $script"
fi

awk '
	/libUpdaterUI\.dylib/ && !seen_lib { seen_lib = NR }
	/-add_rpath/ && /@executable_path/ && !seen_rpath { seen_rpath = NR }
	/\$bin\" completion/ && !seen_run { seen_run = NR }
	END {
		if (!seen_lib || !seen_rpath || !seen_run) exit 2
		if (seen_lib < seen_run && seen_rpath < seen_run) exit 0
		exit 1
	}
' "$script" || fail "completions.sh must load libUpdaterUI.dylib before running the binary"

echo "ok: completions load the panel dylib before running the binary"
