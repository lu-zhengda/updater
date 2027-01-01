#!/bin/sh
# Sourced only in the --self-test subshell. Use real quarantine attributes on
# a fixture and stand-ins for the three external assessment commands.
work=$tmp
mounted_app=$tmp/source
evidence=$tmp/test.log
reject=
probe() {
	[ "$(xattr -p com.apple.quarantine "$assessed")" = "$qvalue" ] || return 1
	printf '%s\n' "$*" >>"$tmp/calls"
	if [ "$reject" = "$1" ]; then return 2; fi
	if [ "$reject" = changed ]; then
		xattr -w com.apple.quarantine '00c3;12345678;Safari;changed' "$assessed" || return 1
	fi
}
stapler() { probe stapler "$@"; }
syspolicy_check() { probe syspolicy_check "$@"; }
spctl() { probe spctl "$@"; }

check_quarantined_app 2>"$tmp/assessment.log" || exit 1
[ "$(quarantine_flags "$assessed")" = 0083 ] || exit 1
cat >"$tmp/expected" <<COMMANDS
stapler validate $assessed
syspolicy_check distribution --verbose $assessed
spctl -a -vvv -t exec $assessed
COMMANDS
diff -u "$tmp/expected" "$tmp/calls" || exit 1
for reject in stapler syspolicy_check spctl changed; do
	status=0
	check_quarantined_app 2>>"$tmp/assessment.log" || status=$?
	[ "$status" = 1 ] || exit 1
done
( apply_quarantine() { return 0; }
  assessed=$tmp/assessment/Updater.app
  mv "$assessed" "$tmp/previous" || exit 1
  mounted_app=$tmp/copy
  if check_quarantined_app 2>>"$tmp/assessment.log"; then exit 1; fi
) || exit 1

brew() {
	[ "$*" = "list --versions --json" ] || return 1
	[ "$HOMEBREW_NO_AUTOREMOVE" = 1 ] && [ "$HOMEBREW_NO_INSTALL_CLEANUP" = 1 ] || return 1
	printf '%s\n' "$inventory"
}
inventory='{"formulae":[{"name":"updater","versions":["1"]}],"casks":[{"token":"updater","versions":["1"]},{"token":"other","versions":["2"]}]}'
snapshot_inventory "$work/before" || exit 1
inventory='{"formulae":[{"name":"updater","versions":["1"]}],"casks":[{"token":"other","versions":["2"]},{"token":"updater","versions":["3"]}]}'
check_inventory 2>/dev/null || exit 1
for inventory in \
	'{"formulae":[],"casks":[{"token":"other","versions":["2"]}]}' \
	'{"formulae":[{"name":"updater","versions":["1"]}],"casks":[{"token":"other","versions":["3"]}]}' \
	'{"formulae":[{"name":"updater","versions":["1"]},{"name":"extra","versions":["2"]}],"casks":[{"token":"other","versions":["2"]}]}' \
	'{}'; do
	fail=0
	if check_inventory 2>/dev/null; then exit 1; fi
	[ "$fail" = 1 ] || exit 1
done
