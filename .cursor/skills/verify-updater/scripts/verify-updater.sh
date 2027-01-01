#!/bin/sh
# Prove a published Updater release on this Mac.
#
# Usage:
#   verify-updater.sh [--doctor] [version]
#
# version defaults to the latest non-draft, non-prerelease GitHub Release.
# Accepts 0.24.2 or v0.24.2. Each check prints PASS or FAIL and evidence.
# The process exits non-zero if any check fails.
#
# This script downloads published artifacts and may install the Homebrew cask.
# It does not sign, notarize, tag, or publish, and it does not read signing secrets.

set -eu

REPO=lu-zhengda/updater
TAP_REPO=lu-zhengda/homebrew-tap
TEAM_ID=XY7H3QGJ2T
CASK=lu-zhengda/tap/updater
INSTALLED_APP=/Applications/Updater.app

export PATH="/opt/homebrew/bin:/usr/bin:/bin:/usr/sbin:/sbin:${PATH:-}"
export HOMEBREW_NO_AUTO_UPDATE=1
export HOMEBREW_NO_AUTOREMOVE=1
export HOMEBREW_NO_INSTALL_CLEANUP=1
export HOMEBREW_NO_ENV_HINTS=1
export HOMEBREW_NO_INSTALL_UPGRADE=1

# Do not inherit or print signing and publish credentials.
unset GITHUB_TOKEN GH_TOKEN HOMEBREW_TAP_TOKEN || true
unset MACOS_CERT_P12_BASE64 MACOS_CERT_PASSWORD MACOS_SIGNING_IDENTITY MACOS_KEYCHAIN_PATH || true
unset APPSTORE_API_KEY_P8_BASE64 APPSTORE_API_KEY_ID APPSTORE_API_ISSUER_ID NOTARIZE || true

mode=run
if [ "${1:-}" = "--doctor" ]; then
	mode=doctor
	shift
elif [ "${1:-}" = "--self-test" ]; then
	mode=self-test
	shift
fi
version_arg=${1:-}

work=
mountpoint=
evidence=
mounted_app=
app_snapshot_version=
tap_cask=
cask_backup=
tracked_file=
pass=0
fail=0
inconclusive=0
gatekeeper_reason=
inventory_pending=0

# Remember a path this run created so the exit trap can remove it.
track() {
	[ -n "${1:-}" ] || return 0
	if [ -z "$tracked_file" ]; then
		tracked_file=$(mktemp "${TMPDIR:-/tmp}/verify-updater-tracked.XXXXXX")
	fi
	printf '%s\n' "$1" >> "$tracked_file"
}

say() {
	printf '%s\n' "$*" | tee -a "$evidence" >&2
}

say_file() {
	if [ -f "$1" ]; then
		sed 's/^/  /' "$1" | tee -a "$evidence" >&2
	fi
}

# Paths this script creates, one per line, sorted and unique.
list_helper_dirs() {
	tmp_root=${TMPDIR:-/tmp}
	find "$tmp_root" /tmp -maxdepth 1 -name 'updater-self-helper-*' -print 2>/dev/null | sort -u
}

list_self_stages() {
	find /Applications "$HOME/Applications" -maxdepth 1 -name '.updater-self-*' -print 2>/dev/null | sort -u
}

list_script_temps() {
	tmp_root=${TMPDIR:-/tmp}
	find "$tmp_root" /tmp -maxdepth 1 -name 'verify-updater*' -print 2>/dev/null | sort -u
}

# Drop temps this run created. Safe to call twice. Does not delete the evidence log.
remove_run_artifacts() {
	set +e
	if [ -n "$cask_backup" ] && [ -f "$cask_backup" ] && [ -n "$tap_cask" ]; then
		cp "$cask_backup" "$tap_cask"
	fi
	if [ -n "$work" ] && [ -f "$work/pids-at-start" ]; then
		quit_new_matching "Updater.app/Contents/MacOS/updater"
		quit_new_matching "updater-self-helper-"
	fi
	if [ -n "$work" ] && [ -d "$work/menu-aside" ]; then
		restore_menu_paths
	fi
	if [ -n "$work" ] && [ -f "$work/helpers-at-start" ]; then
		now=$(mktemp "${TMPDIR:-/tmp}/verify-updater-helpers.XXXXXX")
		track "$now"
		list_helper_dirs > "$now" || true
		comm -13 "$work/helpers-at-start" "$now" | while IFS= read -r dir; do
			[ -n "$dir" ] || continue
			rm -rf "$dir"
		done
		rm -f "$now"
	fi
	if [ -n "$work" ] && [ -f "$work/stages-at-start" ]; then
		now=$(mktemp "${TMPDIR:-/tmp}/verify-updater-stages.XXXXXX")
		track "$now"
		list_self_stages > "$now" || true
		comm -13 "$work/stages-at-start" "$now" | while IFS= read -r dir; do
			[ -n "$dir" ] || continue
			rm -rf "$dir"
		done
		rm -f "$now"
	fi
	if [ -n "$mountpoint" ] && [ -d "$mountpoint" ]; then
		hdiutil detach "$mountpoint" -force >/dev/null 2>&1 || true
	fi
	if [ -n "$tracked_file" ] && [ -f "$tracked_file" ]; then
		while IFS= read -r path; do
			[ -n "$path" ] || continue
			[ "$path" = "$tracked_file" ] && continue
			case $path in
			*verify-updater-mount.*)
				hdiutil detach "$path" -force >/dev/null 2>&1 || true
				;;
			esac
		done < "$tracked_file"
		while IFS= read -r path; do
			[ -n "$path" ] || continue
			[ "$path" = "$tracked_file" ] && continue
			rm -rf "$path"
		done < "$tracked_file"
		rm -f "$tracked_file"
	fi
	tracked_file=
	work=
	mountpoint=
	return 0
}

cleanup() {
	rc=$?
	set +e
	if [ "$inventory_pending" = 1 ]; then
		check_inventory || rc=1
	fi
	remove_run_artifacts
	exit "$rc"
}

snapshot_pids() {
	ps -axo pid= | tr -d ' ' > "$work/pids-at-start"
}

pid_is_new() {
	if [ ! -f "$work/pids-at-start" ]; then
		return 0
	fi
	if grep -qx "$1" "$work/pids-at-start"; then
		return 1
	fi
	return 0
}

quit_new_matching() {
	needle=$1
	ps -axo pid=,command= | while IFS= read -r line; do
		case $line in
		*"$needle"*)
			set -- $line
			pid=$1
			if pid_is_new "$pid"; then
				kill -TERM "$pid" 2>/dev/null || true
			fi
			;;
		esac
	done
	sleep 1
	ps -axo pid=,command= | while IFS= read -r line; do
		case $line in
		*"$needle"*)
			set -- $line
			pid=$1
			if pid_is_new "$pid"; then
				if kill -0 "$pid" 2>/dev/null; then
					kill -KILL "$pid" 2>/dev/null || true
				fi
			fi
			;;
		esac
	done
}

require_tools() {
	missing=0
	for tool in gh curl shasum codesign stapler spctl syspolicy_check lipo hdiutil xattr ditto tar python3 open uuidgen awk; do
		if ! command -v "$tool" >/dev/null 2>&1; then
			say "missing tool: $tool"
			missing=1
		fi
	done
	if ! command -v brew >/dev/null 2>&1; then
		say "missing tool: brew"
		missing=1
	fi
	if [ ! -x /usr/libexec/PlistBuddy ]; then
		say "missing tool: /usr/libexec/PlistBuddy"
		missing=1
	fi
	if [ ! -x /usr/bin/log ]; then
		say "missing tool: /usr/bin/log"
		missing=1
	fi
	uname_s=$(uname -s)
	say "uname=$uname_s"
	sw_vers | tee -a "$evidence" >&2
	if [ "$uname_s" != "Darwin" ]; then
		say "verification must run on macOS"
		missing=1
	fi
	return "$missing"
}

bundle_version() {
	plist=$1/Contents/Info.plist
	if [ ! -f "$plist" ]; then
		return 1
	fi
	/usr/libexec/PlistBuddy -c 'Print :CFBundleShortVersionString' "$plist"
}

version_less() {
	awk -v a="$1" -v b="$2" 'BEGIN {
		n = split(a, aa, ".")
		m = split(b, bb, ".")
		c = n
		if (m < n) c = m
		for (i = 1; i <= c; i++) {
			av = aa[i] + 0
			bv = bb[i] + 0
			if (av < bv) { print "yes"; exit }
			if (av > bv) { print "no"; exit }
		}
		if (n < m) print "yes"; else print "no"
	}'
}

normalize_version() {
	printf '%s\n' "${1#v}"
}

apply_quarantine() {
	target=$1
	stamp=$(printf '%x' "$(date +%s)")
	uuid=$(uuidgen | tr '[:upper:]' '[:lower:]')
	qvalue="0083;${stamp};Safari;${uuid}"
	xattr -w com.apple.quarantine "$qvalue" "$target" || return 1
	actual=$(xattr -p com.apple.quarantine "$target") || return 1
	say "quarantine $actual on $target"
	[ "$actual" = "$qvalue" ]
}

# 0 when flags are present and lack the user-approved bit 0x40.
flags_unapproved() {
	flags=$1
	[ -n "$flags" ] || return 1
	python3 -c 'import sys
raise SystemExit(0 if (int(sys.argv[1], 16) & 0x40) == 0 else 1)' "$flags"
}

quarantine_flags() {
	xattr -p com.apple.quarantine "$1" 2>/dev/null | awk -F';' '{print $1; exit}'
}

proc_cpu() {
	ps -p "$1" -o time= 2>/dev/null | tr -d ' '
}

cpu_is_idle() {
	case $1 in
	""|0:00.00|0:00.01) return 0 ;;
	*) return 1 ;;
	esac
}

sample_text_is_dyld_stall() {
	file=$1
	grep -F '_dyld_start' "$file" >/dev/null 2>&1 || return 1
	if grep -E 'NSApplication|nativeLoop| main \(' "$file" >/dev/null 2>&1; then
		return 1
	fi
	return 0
}

log_text_prompt_waiting() {
	file=$1
	last=$(grep -E 'Prompt shown|Marked application as user approved' "$file" 2>/dev/null | tail -n 1)
	case $last in
	*"Prompt shown"*"waiting for response"*) return 0 ;;
	*) return 1 ;;
	esac
}

launch_stuck_in_dyld() {
	pid=$1
	sf=$(mktemp "${TMPDIR:-/tmp}/verify-updater-sample.XXXXXX")
	track "$sf"
	/usr/bin/sample "$pid" 1 -file "$sf" >/dev/null 2>&1 || true
	if sample_text_is_dyld_stall "$sf"; then
		rm -f "$sf"
		return 0
	fi
	rm -f "$sf"
	return 1
}

prompt_waiting() {
	lf=$(mktemp "${TMPDIR:-/tmp}/verify-updater-gk.XXXXXX")
	track "$lf"
	command log show --last 3m --style compact \
		--predicate 'process == "syspolicyd" AND eventMessage CONTAINS "com.updater.app" AND (eventMessage CONTAINS "Prompt shown" OR eventMessage CONTAINS "Marked application as user approved")' \
		>"$lf" 2>/dev/null || true
	if log_text_prompt_waiting "$lf"; then
		rm -f "$lf"
		return 0
	fi
	rm -f "$lf"
	return 1
}

# 0 when the process has left dyld. 2 when this looks like a first-launch
# Gatekeeper wait. 1 when the process is already gone.
wait_past_dyld() {
	pid=$1
	bundle=$2
	tries=$3
	i=0
	cpu=
	while [ "$i" -lt "$tries" ]; do
		if ! kill -0 "$pid" 2>/dev/null; then
			return 1
		fi
		cpu=$(proc_cpu "$pid")
		if ! cpu_is_idle "$cpu"; then
			return 0
		fi
		sleep 1
		i=$((i + 1))
	done
	reason=
	if launch_stuck_in_dyld "$pid"; then
		reason="process $pid stayed in _dyld_start with CPU ${cpu:-0:00.00} for ${tries}s"
	fi
	if prompt_waiting; then
		reason="${reason:+$reason; }syspolicyd logged Prompt shown, waiting for response for com.updater.app"
	fi
	flags=$(quarantine_flags "$bundle" 2>/dev/null || true)
	if flags_unapproved "$flags"; then
		reason="${reason:+$reason; }quarantine flags $flags lack the user-approved bit 0x40"
	fi
	if [ -z "$reason" ]; then
		reason="process $pid used CPU ${cpu:-0:00.00} for ${tries}s and did not reach main"
	fi
	gatekeeper_reason=$reason
	return 2
}

sha256_file() {
	shasum -a 256 "$1" | awk '{print $1}'
}

checksum_for() {
	file=$1
	name=$2
	awk -v name="$name" '$2 == name { print $1; exit }' "$file"
}

download() {
	url=$1
	dest=$2
	curl -fsSL --retry 3 --retry-delay 2 -o "$dest" "$url"
}

record() {
	if [ "$1" -eq 0 ]; then
		say "PASS $2"
		pass=$((pass + 1))
	else
		say "FAIL $2"
		fail=$((fail + 1))
	fi
}

record_outcome() {
	code=$1
	name=$2
	case $code in
	0)
		say "PASS $name"
		pass=$((pass + 1))
		;;
	2)
		say "INCONCLUSIVE $name: ${3:-$gatekeeper_reason}"
		inconclusive=$((inconclusive + 1))
		;;
	*)
		say "FAIL $name"
		fail=$((fail + 1))
		;;
	esac
}

restore_errexit() {
	if [ "${saved_errexit:-0}" -eq 1 ]; then
		set -e
	else
		set +e
	fi
}

save_errexit() {
	saved_errexit=0
	case $- in
	*e*) saved_errexit=1 ;;
	esac
}

run_to() {
	out=$1
	shift
	save_errexit
	set +e
	"$@" >"$out.out" 2>"$out.err"
	run_to_status=$?
	restore_errexit
}

run_timed() {
	seconds=$1
	out=$2
	shift 2
	save_errexit
	"$@" >"$out.out" 2>"$out.err" &
	timed_pid=$!
	i=0
	while [ "$i" -lt "$seconds" ]; do
		if ! kill -0 "$timed_pid" 2>/dev/null; then
			set +e
			wait "$timed_pid"
			run_to_status=$?
			restore_errexit
			return 0
		fi
		sleep 1
		i=$((i + 1))
	done
	kill -TERM "$timed_pid" 2>/dev/null || true
	sleep 1
	kill -KILL "$timed_pid" 2>/dev/null || true
	set +e
	wait "$timed_pid"
	run_to_status=124
	restore_errexit
}

receipt_version() {
	receipt=$1
	if [ ! -f "$receipt" ]; then
		return 1
	fi
	python3 -c 'import json,sys; print(json.load(open(sys.argv[1]))["source"]["version"])' "$receipt"
}

receipt_path() {
	prefix=$(brew --prefix)
	printf '%s\n' "$prefix/Caskroom/updater/.metadata/INSTALL_RECEIPT.json"
}

snapshot_helpers() {
	dest=$1
	: > "$dest"
	tmp_root=${TMPDIR:-/tmp}
	find "$tmp_root" /tmp -maxdepth 1 -name 'updater-self-helper-*' -print 2>/dev/null | sort -u > "$dest" || true
}

find_new_pid() {
	path=$1
	ps -axo pid=,command= | while IFS= read -r line; do
		case $line in
		*"$path"*|*"AppTranslocation/"*"Updater.app/Contents/MacOS/updater"*)
			set -- $line
			if pid_is_new "$1"; then
				printf '%s\n' "$1"
				break
			fi
			;;
		esac
	done
}

wait_for_new_pid() {
	path=$1
	tries=$2
	i=0
	while [ "$i" -lt "$tries" ]; do
		pid=$(find_new_pid "$path")
		if [ -n "$pid" ] && kill -0 "$pid" 2>/dev/null; then
			sleep 1
			pid2=$(find_new_pid "$path")
			if [ "$pid2" = "$pid" ]; then
				printf '%s\n' "$pid"
				return 0
			fi
		fi
		sleep 1
		i=$((i + 1))
	done
	return 1
}

backup_installed_app() {
	app_snapshot_version=
	rm -rf "$work/backup"
	mkdir -p "$work/backup"
	if [ -d "$INSTALLED_APP" ]; then
		app_snapshot_version=$(bundle_version "$INSTALLED_APP" 2>/dev/null || printf '%s' unreadable)
		ditto "$INSTALLED_APP" "$work/backup/Updater.app"
		say "backed up $INSTALLED_APP version=$app_snapshot_version"
	else
		app_snapshot_version=missing
		say "no $INSTALLED_APP to back up"
	fi
}

installed_now() {
	if [ ! -d "$INSTALLED_APP" ]; then
		printf '%s\n' missing
		return 0
	fi
	bundle_version "$INSTALLED_APP" 2>/dev/null || printf '%s\n' unreadable
}

restore_installed_app_if_changed() {
	now=$(installed_now)
	before=${app_snapshot_version:-missing}
	if [ "$now" = "$before" ]; then
		return 0
	fi
	say "installed app changed from $before to $now; restoring backup"
	if [ -d "$work/backup/Updater.app" ]; then
		rm -rf "$INSTALLED_APP"
		ditto "$work/backup/Updater.app" "$INSTALLED_APP"
		say "restored $INSTALLED_APP"
	else
		say "no backup to restore"
		return 1
	fi
}

resolve_version() {
	if [ -n "$version_arg" ]; then
		version=$(normalize_version "$version_arg")
		case $version in
		"" | *[!0-9.]*)
			say "version must look like 0.24.2"
			return 1
			;;
		esac
		tag=v$version
		if ! gh api "repos/$REPO/releases/tags/$tag" >"$work/release.json" 2>"$work/release.err"; then
			say "GitHub Release $tag does not exist"
			say_file "$work/release.err"
			return 1
		fi
	else
		if ! gh api "repos/$REPO/releases/latest" >"$work/release.json" 2>"$work/release.err"; then
			say "could not read the latest GitHub Release"
			say_file "$work/release.err"
			return 1
		fi
		tag=$(python3 -c 'import json,sys; print(json.load(open(sys.argv[1]))["tag_name"])' "$work/release.json")
		version=$(normalize_version "$tag")
	fi
	say "version=$version tag=$tag"
	return 0
}

check_release_published() {
	python3 - "$work/release.json" <<'PY'
import json, sys
rel = json.load(open(sys.argv[1]))
draft = bool(rel.get("draft"))
pre = bool(rel.get("prerelease"))
print("tag=%s draft=%s prerelease=%s html_url=%s" % (
    rel.get("tag_name"), draft, pre, rel.get("html_url")))
names = [a.get("name") for a in rel.get("assets") or []]
print("assets=%s" % ", ".join(names))
sys.exit(0 if (not draft and not pre and rel.get("tag_name")) else 1)
PY
}

asset_present() {
	name=$1
	python3 - "$work/release.json" "$name" <<'PY'
import json, sys
rel = json.load(open(sys.argv[1]))
want = sys.argv[2]
ok = any(a.get("name") == want for a in rel.get("assets") or [])
sys.exit(0 if ok else 1)
PY
}

check_release_assets() {
	dmg_name=Updater-$version.dmg
	tar_name=updater_${version}_darwin.tar.gz
	ok=0
	for name in "$dmg_name" "$tar_name" checksums.txt; do
		if asset_present "$name"; then
			say "asset present: $name"
		else
			say "asset missing: $name"
			ok=1
		fi
	done
	return "$ok"
}

check_checksums() {
	base=https://github.com/$REPO/releases/download/v$version
	mkdir -p "$work/assets"
	if ! download "$base/checksums.txt" "$work/assets/checksums.txt"; then
		say "download failed: checksums.txt"
		return 1
	fi
	say "checksums.txt:"
	say_file "$work/assets/checksums.txt"
	ok=0
	for name in "Updater-$version.dmg" "updater_${version}_darwin.tar.gz"; do
		if ! download "$base/$name" "$work/assets/$name"; then
			say "download failed: $name"
			ok=1
			continue
		fi
		expected=$(checksum_for "$work/assets/checksums.txt" "$name")
		actual=$(sha256_file "$work/assets/$name")
		say "$name expected=$expected actual=$actual"
		if [ -z "$expected" ] || [ "$expected" != "$actual" ]; then
			ok=1
		fi
	done
	return "$ok"
}

check_dmg_trust() {
	dmg=$work/assets/Updater-$version.dmg
	if [ ! -f "$dmg" ]; then
		say "DMG was not downloaded"
		return 1
	fi
	apply_quarantine "$dmg" || return 1
	ok=0
	run_to "$work/dmg-codesign" codesign --verify --verbose=2 "$dmg"
	say "codesign --verify exit=$run_to_status"
	say_file "$work/dmg-codesign.out"
	say_file "$work/dmg-codesign.err"
	if [ "$run_to_status" -ne 0 ]; then
		ok=1
	fi
	run_to "$work/dmg-stapler" stapler validate "$dmg"
	say "stapler validate exit=$run_to_status"
	say_file "$work/dmg-stapler.out"
	say_file "$work/dmg-stapler.err"
	if [ "$run_to_status" -ne 0 ]; then
		ok=1
	fi
	run_to "$work/dmg-spctl" spctl --assess --type open --context context:primary-signature --verbose "$dmg"
	say "spctl --assess --type open --context context:primary-signature exit=$run_to_status"
	say_file "$work/dmg-spctl.out"
	say_file "$work/dmg-spctl.err"
	if [ "$run_to_status" -ne 0 ]; then
		ok=1
	fi
	mountpoint=$(mktemp -d "${TMPDIR:-/tmp}/verify-updater-mount.XXXXXX")
	track "$mountpoint"
	run_to "$work/hdiutil" hdiutil attach -nobrowse -readonly -mountpoint "$mountpoint" "$dmg"
	say "hdiutil attach exit=$run_to_status"
	say_file "$work/hdiutil.out"
	say_file "$work/hdiutil.err"
	if [ "$run_to_status" -ne 0 ]; then
		ok=1
		rmdir "$mountpoint" 2>/dev/null || true
		mountpoint=
		return "$ok"
	fi
	if [ -d "$mountpoint/Updater.app" ]; then
		mounted_app=$mountpoint/Updater.app
		say "mounted app=$mounted_app"
	else
		say "Updater.app missing at DMG root"
		find "$mountpoint" -maxdepth 3 -name 'Updater.app' -print | tee -a "$evidence"
		ok=1
	fi
	return "$ok"
}

check_app_trust() {
	if [ -z "$mounted_app" ] || [ ! -d "$mounted_app" ]; then
		say "no mounted Updater.app"
		return 1
	fi
	ok=0
	bin=$mounted_app/Contents/MacOS/updater
	run_to "$work/app-codesign" codesign --verify --deep --strict --verbose=2 "$mounted_app"
	say "codesign --verify --deep --strict exit=$run_to_status"
	say_file "$work/app-codesign.out"
	say_file "$work/app-codesign.err"
	if [ "$run_to_status" -ne 0 ]; then
		ok=1
	fi
	run_to "$work/app-stapler" stapler validate "$mounted_app"
	say "stapler validate exit=$run_to_status"
	say_file "$work/app-stapler.out"
	say_file "$work/app-stapler.err"
	if [ "$run_to_status" -ne 0 ]; then
		ok=1
	fi
	run_to "$work/app-spctl" spctl --assess --type execute --verbose "$mounted_app"
	say "spctl --assess --type execute exit=$run_to_status"
	say_file "$work/app-spctl.out"
	say_file "$work/app-spctl.err"
	if [ "$run_to_status" -ne 0 ]; then
		ok=1
	fi
	run_to "$work/app-display" codesign -dvv "$mounted_app"
	say_file "$work/app-display.out"
	say_file "$work/app-display.err"
	team=$(awk -F= '/^TeamIdentifier=/{print $2; exit}' "$work/app-display.err" "$work/app-display.out")
	say "TeamIdentifier=$team expected=$TEAM_ID"
	if [ "$team" != "$TEAM_ID" ]; then
		ok=1
	fi
	if [ ! -x "$bin" ]; then
		say "missing executable $bin"
		ok=1
	else
		run_to "$work/lipo" lipo -archs "$bin"
		say "lipo -archs exit=$run_to_status"
		say_file "$work/lipo.out"
		say_file "$work/lipo.err"
		archs=$(awk 'NR==1 { print }' "$work/lipo.out")
		case " $archs " in
		*" x86_64 "* )
			;;
		*)
			say "missing x86_64"
			ok=1
			;;
		esac
		case " $archs " in
		*" arm64 "* )
			;;
		*)
			say "missing arm64"
			ok=1
			;;
		esac
	fi
	got=$(bundle_version "$mounted_app" 2>/dev/null || printf '%s' missing)
	say "CFBundleShortVersionString=$got expected=$version"
	if [ "$got" != "$version" ]; then
		ok=1
	fi
	return "$ok"
}

restore_menu_paths() {
	home_app=$HOME/Applications/Updater.app
	if [ -f "$work/menu-aside/placed-home" ]; then
		rm -rf "$home_app"
	fi
	if [ -d "$work/menu-aside/home-Updater.app" ]; then
		mkdir -p "$HOME/Applications"
		rm -rf "$home_app"
		mv "$work/menu-aside/home-Updater.app" "$home_app"
	fi
	if [ -d "$work/menu-aside/applications-Updater.app" ]; then
		rm -rf "$INSTALLED_APP"
		mv "$work/menu-aside/applications-Updater.app" "$INSTALLED_APP"
	fi
}

gatekeeper_log_rejects() {
	run_timed 25 "$work/gk-log" /usr/bin/log show --style compact --last 2m \
		--predicate 'subsystem == "com.apple.syspolicy.exec" OR subsystem == "com.apple.syspolicy"'
	say "log show exit=$run_to_status"
	say_file "$work/gk-log.out"
	say_file "$work/gk-log.err"
	if [ "$run_to_status" -ne 0 ]; then
		say "Gatekeeper log was not readable; syspolicy_check and spctl are the assessment"
		return 0
	fi
	if grep -F 'com.updater.app' "$work/gk-log.out" | grep -E -i 'reject|denied|violat|assessment denied' >/dev/null; then
		say "Gatekeeper log recorded a rejection for com.updater.app"
		return 1
	fi
	if grep -F 'com.updater.app' "$work/gk-log.out" | grep -F 'Prompt shown' >/dev/null; then
		say "Gatekeeper logged a prompt for com.updater.app; the process still has to be running"
	fi
	say "Gatekeeper log has no rejection for com.updater.app"
	return 0
}

check_quarantined_app() {
	if [ -z "$mounted_app" ] || [ ! -d "$mounted_app" ]; then
		say "no mounted app to assess"
		return 1
	fi
	assessed=$work/assessment/Updater.app
	mkdir -p "$work/assessment" || return 1
	ditto "$mounted_app" "$assessed" || return 1
	apply_quarantine "$assessed" || return 1
	qvalue=$(xattr -p com.apple.quarantine "$assessed" 2>/dev/null || true)
	say "copied app quarantine=$qvalue"
	case $qvalue in
	0083\;*\;Safari\;*) ;;
	*)
		say "quarantine xattr is not the browser-download flag"
		return 1
		;;
	esac

	assess_quarantined stapler validate || return 1
	assess_quarantined syspolicy_check distribution --verbose || return 1
	assess_quarantined spctl -a -vvv -t exec || return 1
}

assess_quarantined() {
	[ "$(xattr -p com.apple.quarantine "$assessed")" = "$qvalue" ] || return 1
	run_to "$work/assess-$1" "$@" "$assessed"
	say "$* exit=$run_to_status"
	say_file "$work/assess-$1.out"
	say_file "$work/assess-$1.err"
	[ "$run_to_status" -eq 0 ] || return 1
	[ "$(xattr -p com.apple.quarantine "$assessed")" = "$qvalue" ] || return 1
}

# Copy bundle contents without inheriting quarantine from the assessment.
copy_for_launch() {
	[ ! -e "$2" ] || return 1
	cp -RX "$1" "$2" || return 1
	cmp "$1/Contents/MacOS/updater" "$2/Contents/MacOS/updater" || return 1
	attributes=$(xattr "$2") || return 1
	case "$attributes" in *com.apple.quarantine*) return 1 ;; esac
}

check_launch() {
	launch=$work/launch/Updater.app
	mkdir -p "$work/launch" || return 1
	copy_for_launch "$assessed" "$launch" || return 1
	bin=$launch/Contents/MacOS/updater
	codesign --verify --deep --strict "$launch" || return 1
	[ "$(xattr -p com.apple.quarantine "$assessed")" = "$qvalue" ] || return 1
	say "verified launch copy matches the quarantined executable"
	method=
	pid=
	run_timed 20 "$work/open" open -n "$launch"
	say "open -n exit=$run_to_status"
	say_file "$work/open.out"
	say_file "$work/open.err"
	if pid=$(wait_for_new_pid "$bin" 12); then
		method="open -n"
	fi
	if [ -z "$method" ] || [ -z "$pid" ]; then
		if prompt_waiting || flags_unapproved "$(quarantine_flags "$launch" 2>/dev/null || true)"; then
			gatekeeper_reason="Gatekeeper first-launch prompt is unanswered; LaunchServices did not keep a process past dyld"
			say "$gatekeeper_reason"
			return 2
		fi
		say "LaunchServices did not keep the launch copy running"
		return 1
	fi
	dyld_status=0
	wait_past_dyld "$pid" "$launch" 15 || dyld_status=$?
	if [ "$dyld_status" -eq 2 ]; then
		say "$gatekeeper_reason"
		kill -TERM "$pid" 2>/dev/null || true
		sleep 1
		kill -KILL "$pid" 2>/dev/null || true
		return 2
	fi
	if [ "$dyld_status" -ne 0 ]; then
		say "launched pid=$pid exited before it reached main"
		return 1
	fi
	if ! gatekeeper_log_rejects; then
		kill -TERM "$pid" 2>/dev/null || true
		return 1
	fi
	say "running pid=$pid method=$method"
	ps -p "$pid" -o pid=,command= | tee -a "$evidence"
	kill -TERM "$pid" 2>/dev/null || true
	i=0
	while [ "$i" -lt 5 ]; do
		if ! kill -0 "$pid" 2>/dev/null; then
			say "quit pid=$pid with SIGTERM"
			say "launch method: $method"
			return 0
		fi
		sleep 1
		i=$((i + 1))
	done
	kill -KILL "$pid" 2>/dev/null || true
	say "quit pid=$pid with SIGKILL after SIGTERM"
	say "launch method: $method"
	return 0
}

check_menu_update() {
	prev=$(previous_version) || {
		say "no older published release for the menu-bar update path"
		return 1
	}
	say "menu-bar update uses older bundle $prev"
	base=https://github.com/$REPO/releases/download/v$prev
	mkdir -p "$work/menu-old"
	if ! download "$base/checksums.txt" "$work/menu-old/checksums.txt"; then
		say "download failed: v$prev checksums.txt"
		return 1
	fi
	tar_name=updater_${prev}_darwin.tar.gz
	if ! download "$base/$tar_name" "$work/menu-old/$tar_name"; then
		say "download failed: $tar_name"
		return 1
	fi
	expected=$(checksum_for "$work/menu-old/checksums.txt" "$tar_name")
	actual=$(sha256_file "$work/menu-old/$tar_name")
	say "menu older tarball expected=$expected actual=$actual"
	if [ -z "$expected" ] || [ "$expected" != "$actual" ]; then
		return 1
	fi
	mkdir -p "$work/menu-old/root"
	tar -xzf "$work/menu-old/$tar_name" -C "$work/menu-old/root"
	old_app=$work/menu-old/root/Updater.app
	if [ ! -d "$old_app" ]; then
		say "older tarball has no Updater.app"
		return 1
	fi
	old_ver=$(bundle_version "$old_app" 2>/dev/null || printf '%s' missing)
	say "menu older CFBundleShortVersionString=$old_ver"
	if [ "$old_ver" = "$version" ]; then
		say "older bundle is already $version"
		return 1
	fi
	expect=$version
	latest_tag=$(gh api "repos/$REPO/releases/latest" --jq '.tag_name' 2>/dev/null || true)
	if [ -n "$latest_tag" ]; then
		latest=$(normalize_version "$latest_tag")
		if [ "$latest" != "$version" ]; then
			expect=$latest
			say "the menu-bar path installs the latest release $expect; this run's version is $version"
		fi
	fi

	mkdir -p "$work/menu-aside" "$HOME/Applications"
	home_app=$HOME/Applications/Updater.app
	if [ -d "$home_app" ]; then
		mv "$home_app" "$work/menu-aside/home-Updater.app" || return 1
	fi
	if [ -d "$INSTALLED_APP" ]; then
		mv "$INSTALLED_APP" "$work/menu-aside/applications-Updater.app" || return 1
	fi
	: >"$work/menu-aside/placed-home"
	copy_for_launch "$old_app" "$home_app" || return 1
	placed=$(bundle_version "$home_app" 2>/dev/null || printf '%s' missing)
	say "placed $placed at $home_app and moved $INSTALLED_APP aside so discovery finds this bundle"
	bin=$home_app/Contents/MacOS/updater
	say "command: $bin update --bundle-id com.updater.app"
	say "that is the command the menu-bar Update item runs"
	"$bin" update --bundle-id com.updater.app >"$work/menu-update.out" 2>"$work/menu-update.err" &
	menu_pid=$!
	i=0
	while [ "$i" -lt 20 ]; do
		if [ -z "$menu_pid" ] || ! kill -0 "$menu_pid" 2>/dev/null; then
			if [ -n "$menu_pid" ]; then
				wait "$menu_pid" || true
			fi
			menu_pid=
			break
		fi
		if ! cpu_is_idle "$(proc_cpu "$menu_pid")"; then
			break
		fi
		sleep 1
		i=$((i + 1))
	done
	if [ -n "${menu_pid:-}" ] && kill -0 "$menu_pid" 2>/dev/null && cpu_is_idle "$(proc_cpu "$menu_pid")"; then
		dyld_status=0
		wait_past_dyld "$menu_pid" "$home_app" 1 || dyld_status=$?
		if [ "$dyld_status" -eq 2 ]; then
			say "$gatekeeper_reason"
			kill -TERM "$menu_pid" 2>/dev/null || true
			sleep 1
			kill -KILL "$menu_pid" 2>/dev/null || true
			quit_new_matching "$home_app"
			restore_menu_paths
			rm -f "$work/menu-aside/placed-home"
			return 2
		fi
	fi
	deadline=$(( $(date +%s) + 180 ))
	got=$placed
	while [ "$(date +%s)" -lt "$deadline" ]; do
		got=$(bundle_version "$home_app" 2>/dev/null || printf '%s' missing)
		if [ "$got" = "$expect" ]; then
			break
		fi
		if [ -n "${menu_pid:-}" ] && ! kill -0 "$menu_pid" 2>/dev/null; then
			wait "$menu_pid" || true
			menu_pid=
		fi
		sleep 2
	done
	if [ -n "${menu_pid:-}" ] && kill -0 "$menu_pid" 2>/dev/null; then
		kill -TERM "$menu_pid" 2>/dev/null || true
		sleep 1
		kill -KILL "$menu_pid" 2>/dev/null || true
	fi
	say "menu update stdout:"
	say_file "$work/menu-update.out"
	say "menu update stderr:"
	say_file "$work/menu-update.err"
	say "bundle version after menu update=$got expected=$expect"
	quit_new_matching "$home_app"
	quit_new_matching "updater-self-helper-"
	restore_menu_paths
	rm -f "$work/menu-aside/placed-home"
	if [ "$got" != "$expect" ]; then
		return 1
	fi
	return 0
}

# The tap is public, so a fetch that wants a password or a key is a failure.
# The limit ends git together with the helpers it started.
fetch_tap() {
	env GIT_TERMINAL_PROMPT=0 GIT_ASKPASS=false SSH_ASKPASS=false \
		GIT_SSH_COMMAND="ssh -o BatchMode=yes" \
		python3 -c 'import os, signal, subprocess, sys
child = subprocess.Popen(sys.argv[2:], start_new_session=True, stdin=subprocess.DEVNULL)
try:
    code = child.wait(timeout=float(sys.argv[1]))
except BaseException as err:
    os.killpg(child.pid, signal.SIGKILL)
    child.wait()
    sys.exit("git fetch stopped: %s" % err)
sys.exit(code if code >= 0 else 128 - code)' \
		"${TAP_FETCH_LIMIT:-60}" git -C "$1" -c credential.helper= -c maintenance.auto=false -c gc.auto=0 \
		fetch --quiet origin
}

# HOMEBREW_NO_AUTO_UPDATE leaves the tap as it was, and an old tap makes brew
# report that there is nothing to upgrade. Only a clean checkout of the default
# branch is fast-forwarded. Anything else may be someone's work and stays.
refresh_tap() {
	tap=$(brew --repository lu-zhengda/tap 2>/dev/null || true)
	if [ -z "$tap" ] || [ ! -f "$tap/Casks/updater.rb" ]; then
		say "lu-zhengda/tap is not checked out for Homebrew; run: brew tap lu-zhengda/tap"
		return 1
	fi
	# The fetch changes no files and can take a minute, so look for local work
	# after it, right before the merge.
	run_to "$work/tap-fetch" fetch_tap "$tap"
	say "git fetch exit=$run_to_status in $tap"
	say_file "$work/tap-fetch.err"
	branch=$(git -C "$tap" symbolic-ref --quiet --short HEAD || true)
	default=$(git -C "$tap" symbolic-ref --quiet --short refs/remotes/origin/HEAD || true)
	changes=$(git -C "$tap" status --porcelain 2>&1) || changes="git status failed: $changes"
	if [ -z "$branch" ] || [ "origin/$branch" != "$default" ]; then
		say "not updating $tap: it is on '$branch', not on the default branch '$default'"
	elif [ -n "$changes" ]; then
		say "not updating $tap: it has local changes"
	elif [ "$run_to_status" -eq 0 ]; then
		run_to "$work/tap-merge" git -C "$tap" merge --ff-only --no-overwrite-ignore --quiet "$default"
		say "git merge --ff-only exit=$run_to_status"
		say_file "$work/tap-merge.err"
	fi
	tap_version=$(awk -F'"' '$1 ~ /version / { print $2; exit }' "$tap/Casks/updater.rb" 2>/dev/null || true)
	say "brew tap cask version=$tap_version release=$version"
	if [ -z "$tap_version" ] || [ "$(version_less "$tap_version" "$version")" = yes ]; then
		say "the Homebrew tap is behind the release, so the brew checks would test the wrong version"
		say "bring $tap up to date with its origin, or wait until the release has updated the cask, then run this again"
		return 1
	fi
}

check_cask_metadata() {
	if ! gh api -H "Accept: application/vnd.github.raw" "repos/$TAP_REPO/contents/Casks/updater.rb" >"$work/cask.rb" 2>"$work/cask.err"; then
		say "could not read $TAP_REPO Casks/updater.rb"
		say_file "$work/cask.err"
		return 1
	fi
	cask_version=$(awk -F'"' '$1 ~ /version / { print $2; exit }' "$work/cask.rb")
	cask_sha=$(awk -F'"' '$1 ~ /sha256 / { print $2; exit }' "$work/cask.rb")
	tar_name=updater_${version}_darwin.tar.gz
	actual=
	if [ -f "$work/assets/$tar_name" ]; then
		actual=$(sha256_file "$work/assets/$tar_name")
	fi
	listed=$(checksum_for "$work/assets/checksums.txt" "$tar_name")
	say "cask version=$cask_version expected=$version"
	say "cask sha256=$cask_sha"
	say "tarball sha256=$actual checksums.txt=$listed"
	ok=0
	if [ "$cask_version" != "$version" ] || [ -z "$cask_sha" ] || [ "$cask_sha" != "$actual" ] || [ "$cask_sha" != "$listed" ]; then
		ok=1
	fi
	tap=$(brew --repository lu-zhengda/tap 2>/dev/null || true)
	tap_cask=
	if [ -n "$tap" ] && [ -f "$tap/Casks/updater.rb" ]; then
		if cmp -s "$tap/Casks/updater.rb" "$work/cask.rb"; then
			say "brew tap cask matches GitHub main"
		else
			say "brew tap cask differs from GitHub main ($tap/Casks/updater.rb)"
			ok=1
		fi
	else
		say "lu-zhengda/tap is not checked out for Homebrew"
		ok=1
	fi
	return "$ok"
}

# JSON distinguishes the cask from a formula with the same name. Keep
# linked and pinned versions as well as the full installed version lists.
snapshot_inventory() {
	brew list --versions --json >"$work/inventory.json" || return 1
	python3 - "$work/inventory.json" "${CASK##*/}" >"$1" <<'PYTHON'
import json, sys

with open(sys.argv[1]) as source:
    inventory = json.load(source)
for kind, key in (("formulae", "name"), ("casks", "token")):
    packages = inventory[kind]
    if not isinstance(packages, list):
        raise ValueError("invalid Homebrew inventory")
    for package in sorted(packages, key=lambda item: item[key]):
        package["versions"] = sorted(package["versions"])
        if kind == "casks" and package[key] == sys.argv[2]:
            continue
        print(kind, json.dumps(package, sort_keys=True))
PYTHON
}

check_inventory() {
	inventory_pending=0
	say "CHECK brew-inventory"
	if snapshot_inventory "$work/after" &&
		diff -u "$work/before" "$work/after" >"$work/inventory.diff"; then
		record 0 brew-inventory
	else
		say_file "$work/inventory.diff"
		record 1 brew-inventory
		return 1
	fi
}

check_brew_install() {
	say "command: brew install --cask $CASK"
	run_to "$work/brew-install" brew install --cask "$CASK"
	say "exit=$run_to_status"
	say_file "$work/brew-install.out"
	say_file "$work/brew-install.err"
	now=$(installed_now)
	receipt=$(receipt_path)
	got_receipt=$(receipt_version "$receipt" 2>/dev/null || printf '%s' missing)
	say "app version after install=$now receipt=$got_receipt"
	if [ "$run_to_status" -ne 0 ] || [ "$now" != "$version" ] || [ "$got_receipt" != "$version" ]; then
		return 1
	fi
	return 0
}

install_older_cask() {
	tap=$(brew --repository lu-zhengda/tap 2>/dev/null || true)
	if [ -z "$tap" ] || [ ! -d "$tap/.git" ] || [ ! -f "$tap/Casks/updater.rb" ]; then
		say "lu-zhengda/tap is not a git checkout; cannot install an older cask"
		return 1
	fi
	if ! git -C "$tap" diff --quiet -- Casks/updater.rb || ! git -C "$tap" diff --cached --quiet -- Casks/updater.rb; then
		say "Casks/updater.rb has uncommitted changes; not swapping it"
		return 1
	fi
	tap_cask=$tap/Casks/updater.rb
	cask_backup=$work/published-cask.rb
	cp "$tap_cask" "$cask_backup"
	git -C "$tap" log --format=%H -- Casks/updater.rb >"$work/cask-revs.txt"
	chosen=
	while IFS= read -r rev; do
		[ -n "$rev" ] || continue
		git -C "$tap" show "$rev:Casks/updater.rb" >"$work/candidate-cask.rb"
		cand=$(awk -F'"' '$1 ~ /version / { print $2; exit }' "$work/candidate-cask.rb")
		if [ -z "$cand" ] || [ "$(version_less "$cand" "$version")" != yes ]; then
			continue
		fi
		cp "$work/candidate-cask.rb" "$tap_cask"
		run_to "$work/candidate-info" brew info --cask "$CASK"
		if [ "$run_to_status" -eq 0 ]; then
			chosen=$cand
			say "older loadable cask version=$cand rev=$rev"
			break
		fi
		say "cask revision $rev version=$cand does not load"
		say_file "$work/candidate-info.err"
	done <"$work/cask-revs.txt"
	if [ -z "$chosen" ]; then
		cp "$cask_backup" "$tap_cask"
		say "no older cask revision loads in this Homebrew"
		return 1
	fi
	say "command: brew uninstall --cask $CASK"
	run_to "$work/brew-uninstall-old" brew uninstall --cask "$CASK"
	say "uninstall exit=$run_to_status"
	say_file "$work/brew-uninstall-old.out"
	say_file "$work/brew-uninstall-old.err"
	say "command: brew install --cask $CASK (tap cask temporarily $chosen)"
	run_to "$work/brew-install-old" brew install --cask "$CASK"
	say "old install exit=$run_to_status"
	say_file "$work/brew-install-old.out"
	say_file "$work/brew-install-old.err"
	cp "$cask_backup" "$tap_cask"
	got=$(receipt_version "$(receipt_path)" 2>/dev/null || printf '%s' missing)
	say "after older install app=$(installed_now) receipt=$got"
	if [ "$run_to_status" -ne 0 ] || [ "$got" != "$chosen" ]; then
		return 1
	fi
	return 0
}

check_brew_upgrade() {
	receipt=$(receipt_path)
	before_receipt=$(receipt_version "$receipt" 2>/dev/null || printf '%s' missing)
	before_app=$(installed_now)
	say "before upgrade app=$before_app receipt=$before_receipt target=$version"
	older=no
	if [ "$before_receipt" != missing ] && [ "$(version_less "$before_receipt" "$version")" = yes ]; then
		older=yes
	fi
	if [ "$before_app" != missing ] && [ "$before_app" != unreadable ] && [ "$(version_less "$before_app" "$version")" = yes ]; then
		older=yes
	fi
	if [ "$older" = no ]; then
		say "Homebrew is already at the target version; installing an older published cask first"
		run_to "$work/brew-info-before-upgrade" brew info --cask "$CASK"
		say "brew info --cask exit=$run_to_status"
		say_file "$work/brew-info-before-upgrade.err"
		if [ "$run_to_status" -eq 0 ] && install_older_cask; then
			older=yes
			before_receipt=$(receipt_version "$receipt" 2>/dev/null || printf '%s' missing)
			before_app=$(installed_now)
			say "downgraded to app=$before_app receipt=$before_receipt"
		else
			say "could not install an older cask before upgrade"
		fi
	fi
	say "command: brew upgrade --cask $CASK"
	run_to "$work/brew-upgrade" brew upgrade --cask "$CASK"
	say "exit=$run_to_status"
	say_file "$work/brew-upgrade.out"
	say_file "$work/brew-upgrade.err"
	now=$(installed_now)
	got_receipt=$(receipt_version "$receipt" 2>/dev/null || printf '%s' missing)
	say "app version after upgrade=$now receipt=$got_receipt"
	if [ "$older" != yes ] || [ "$run_to_status" -ne 0 ] || [ "$now" != "$version" ] || [ "$got_receipt" != "$version" ]; then
		return 1
	fi
	return 0
}

previous_version() {
	gh api "repos/$REPO/releases?per_page=30" --jq '.[] | select(.draft==false and .prerelease==false) | .tag_name' >"$work/tags.txt"
	best=
	while IFS= read -r tag; do
		[ -n "$tag" ] || continue
		ver=$(normalize_version "$tag")
		if [ "$(version_less "$ver" "$version")" != yes ]; then
			continue
		fi
		if ! gh api "repos/$REPO/releases/tags/v$ver" --jq '.assets[].name' | grep -qx "updater_${ver}_darwin.tar.gz"; then
			say "skip v$ver: no updater_${ver}_darwin.tar.gz"
			continue
		fi
		if [ -z "$best" ] || [ "$(version_less "$best" "$ver")" = yes ]; then
			best=$ver
		fi
	done <"$work/tags.txt"
	if [ -z "$best" ]; then
		return 1
	fi
	printf '%s\n' "$best"
}

check_self_update() {
	prev=$(previous_version) || {
		say "no older published release with a darwin tarball"
		return 1
	}
	say "older published release=$prev"
	base=https://github.com/$REPO/releases/download/v$prev
	mkdir -p "$work/old"
	if ! download "$base/checksums.txt" "$work/old/checksums.txt"; then
		say "download failed: v$prev checksums.txt"
		return 1
	fi
	tar_name=updater_${prev}_darwin.tar.gz
	if ! download "$base/$tar_name" "$work/old/$tar_name"; then
		say "download failed: $tar_name"
		return 1
	fi
	expected=$(checksum_for "$work/old/checksums.txt" "$tar_name")
	actual=$(sha256_file "$work/old/$tar_name")
	say "older tarball expected=$expected actual=$actual"
	if [ -z "$expected" ] || [ "$expected" != "$actual" ]; then
		return 1
	fi
	mkdir -p "$work/old/root"
	tar -xzf "$work/old/$tar_name" -C "$work/old/root"
	old_app=$work/old/root/Updater.app
	if [ ! -d "$old_app" ]; then
		say "older tarball has no Updater.app"
		find "$work/old/root" -maxdepth 2 -print | tee -a "$evidence"
		return 1
	fi
	old_ver=$(bundle_version "$old_app" 2>/dev/null || printf '%s' missing)
	say "older CFBundleShortVersionString=$old_ver"
	run_to "$work/old-codesign" codesign -dvv "$old_app"
	say_file "$work/old-codesign.err"
	old_team=$(awk -F= '/^TeamIdentifier=/{print $2; exit}' "$work/old-codesign.err" "$work/old-codesign.out")
	say "older TeamIdentifier=$old_team"
	if [ "$old_ver" = "$version" ]; then
		say "older bundle is already $version"
		return 1
	fi
	log=$HOME/.config/updater/logs/self-update.log
	before_bytes=0
	if [ -f "$log" ]; then
		before_bytes=$(wc -c <"$log" | tr -d ' ')
	fi
	say "self-update log bytes before=$before_bytes path=$log"
	snapshot_helpers "$work/helper-dirs-before"
	mkdir -p "$work/upgrade" || return 1
	copy_for_launch "$old_app" "$work/upgrade/Updater.app" || return 1
	old_app=$work/upgrade/Updater.app
	bin=$old_app/Contents/MacOS/updater
	say "command: $bin upgrade"
	"$bin" upgrade >"$work/upgrade.out" 2>"$work/upgrade.err" &
	upgrade_pid=$!
	i=0
	while [ "$i" -lt 20 ]; do
		if [ -z "${upgrade_pid:-}" ] || ! kill -0 "$upgrade_pid" 2>/dev/null; then
			if [ -n "${upgrade_pid:-}" ]; then
				wait "$upgrade_pid" || true
			fi
			upgrade_pid=
			break
		fi
		if ! cpu_is_idle "$(proc_cpu "$upgrade_pid")"; then
			break
		fi
		sleep 1
		i=$((i + 1))
	done
	if [ -n "${upgrade_pid:-}" ] && kill -0 "$upgrade_pid" 2>/dev/null && cpu_is_idle "$(proc_cpu "$upgrade_pid")"; then
		dyld_status=0
		wait_past_dyld "$upgrade_pid" "$old_app" 1 || dyld_status=$?
		if [ "$dyld_status" -eq 2 ]; then
			say "$gatekeeper_reason"
			kill -TERM "$upgrade_pid" 2>/dev/null || true
			sleep 1
			kill -KILL "$upgrade_pid" 2>/dev/null || true
			quit_new_matching "$old_app"
			quit_new_matching "updater-self-helper-"
			return 2
		fi
	fi
	deadline=$(( $(date +%s) + 180 ))
	got=$old_ver
	while [ "$(date +%s)" -lt "$deadline" ]; do
		got=$(bundle_version "$old_app" 2>/dev/null || printf '%s' missing)
		if [ "$got" = "$version" ]; then
			break
		fi
		if [ -n "${upgrade_pid:-}" ] && ! kill -0 "$upgrade_pid" 2>/dev/null; then
			wait "$upgrade_pid" || true
			upgrade_pid=
		fi
		sleep 2
	done
	if [ -n "${upgrade_pid:-}" ] && kill -0 "$upgrade_pid" 2>/dev/null; then
		kill -TERM "$upgrade_pid" 2>/dev/null || true
		sleep 1
		kill -KILL "$upgrade_pid" 2>/dev/null || true
	fi
	say "upgrade stdout:"
	say_file "$work/upgrade.out"
	say "upgrade stderr:"
	say_file "$work/upgrade.err"
	if [ -f "$log" ]; then
		say "self-update log delta:"
		tail -c +"$((before_bytes + 1))" "$log" | sed 's/^/  /' | tee -a "$evidence"
	else
		say "self-update log was not created"
	fi
	say "bundle version after upgrade=$got expected=$version"
	snapshot_helpers "$work/helper-dirs-after"
	quit_new_matching "$old_app"
	quit_new_matching "updater-self-helper-"
	if [ "$got" != "$version" ]; then
		return 1
	fi
	installed_after=$(installed_now)
	if [ "$installed_after" != "${app_snapshot_version:-missing}" ]; then
		say "self-update changed $INSTALLED_APP from $app_snapshot_version to $installed_after"
		restore_installed_app_if_changed || true
		return 1
	fi
	return 0
}

repo_root() {
	script_dir=$(CDPATH= cd -- "$(dirname "$0")" && pwd)
	CDPATH= cd -- "$script_dir/../../../.." && pwd
}

allowlist_file() {
	script_dir=$(CDPATH= cd -- "$(dirname "$0")" && pwd)
	printf '%s\n' "$script_dir/cleanup-allowlist.txt"
}

path_allowed() {
	path=$1
	allow=$(allowlist_file)
	[ -f "$allow" ] || return 1
	while IFS= read -r pat || [ -n "$pat" ]; do
		case $pat in
		'' | '#'*) continue ;;
		esac
		case $path in
		$pat) return 0 ;;
		esac
		if [ "$pat" = ".DS_Store" ]; then
			case $path in
			.DS_Store | */.DS_Store) return 0 ;;
			esac
		fi
	done < "$allow"
	return 1
}

# After temps are removed: no stage dirs, no temps this script names, and no
# unexpected untracked or ignored files in the repo outside the allowlist.
check_no_strays() {
	ok=0
	stages=$(list_self_stages || true)
	if [ -n "$stages" ]; then
		say "leftover .updater-self-* directories:"
		printf '%s\n' "$stages" | sed 's/^/  /' | tee -a "$evidence" >&2
		ok=1
	fi
	root=$(repo_root) || {
		say "verify-updater.sh is not inside the updater repo"
		return 1
	}
	status_file=$(mktemp "${TMPDIR:-/tmp}/verify-updater-status.XXXXXX")
	git -C "$root" status --ignored --porcelain -uall > "$status_file" 2>/dev/null || true
	while IFS= read -r line || [ -n "$line" ]; do
		[ -n "$line" ] || continue
		xy=$(printf '%s' "$line" | cut -c1-2)
		path=$(printf '%s' "$line" | cut -c4-)
		case $xy in
		'??' | '!!') ;;
		*) continue ;;
		esac
		if ! path_allowed "$path"; then
			say "unexpected workspace file ($xy): $path"
			ok=1
		fi
	done < "$status_file"
	rm -f "$status_file"
	temps=$(list_script_temps || true)
	if [ -n "$temps" ]; then
		say "leftover verify-updater temp paths:"
		printf '%s\n' "$temps" | sed 's/^/  /' | tee -a "$evidence" >&2
		ok=1
	fi
	return "$ok"
}

main() {
	evidence_dir=${VERIFY_UPDATER_EVIDENCE_DIR:-$HOME/Library/Logs/verify-updater}
	mkdir -p "$evidence_dir"
	evidence=$evidence_dir/$(date -u +%Y%m%dT%H%M%SZ).log
	: > "$evidence"
	work=$(mktemp -d "${TMPDIR:-/tmp}/verify-updater.XXXXXX")
	# LaunchServices normalizes /var and repeated slashes in process paths.
	work=$(cd "$work" && pwd -P)
	track "$work"
	trap cleanup EXIT INT TERM
	snapshot_pids
	list_helper_dirs > "$work/helpers-at-start" || true
	list_self_stages > "$work/stages-at-start" || true
	say "evidence=$evidence"
	say "work=$work"
	say "CHECK doctor"
	if require_tools; then
		say "PASS doctor"
	else
		say "FAIL doctor"
		exit 1
	fi
	if [ "$mode" = doctor ]; then
		if [ -d "$INSTALLED_APP" ]; then
			say "installed $(bundle_version "$INSTALLED_APP" 2>/dev/null || echo unreadable) at $INSTALLED_APP"
		fi
		brew info --cask "$CASK" >"$work/doctor-brew.out" 2>"$work/doctor-brew.err" || true
		say "brew info --cask $CASK:"
		say_file "$work/doctor-brew.out"
		say_file "$work/doctor-brew.err"
	say "doctor only; no release checks were run"
	remove_run_artifacts
	say "CHECK cleanup"
	if check_no_strays; then
		say "PASS cleanup"
	else
		say "FAIL cleanup"
		exit 1
	fi
	exit 0
	fi

	if ! snapshot_inventory "$work/before"; then
		say "FAIL brew-inventory: could not capture baseline"
		fail=$((fail + 1))
		finish
	fi
	inventory_pending=1
	say "CHECK release-published"
	if ! resolve_version; then
		say "FAIL release-published"
		fail=$((fail + 1))
		finish
	fi
	set +e
	check_release_published >"$work/published.txt"
	published_status=$?
	set -e
	say_file "$work/published.txt"
	record "$published_status" release-published

	say "CHECK brew-tap"
	tap_status=0
	refresh_tap || tap_status=$?
	record "$tap_status" brew-tap
	if [ "$tap_status" -ne 0 ]; then
		finish
	fi

	say "CHECK release-assets"
	set +e
	check_release_assets
	assets_status=$?
	set -e
	record "$assets_status" release-assets

	say "CHECK release-checksums"
	set +e
	check_checksums
	sum_status=$?
	set -e
	record "$sum_status" release-checksums

	say "CHECK dmg-trust"
	set +e
	check_dmg_trust
	dmg_status=$?
	set -e
	record "$dmg_status" dmg-trust

	say "CHECK app-trust"
	set +e
	check_app_trust
	app_status=$?
	set -e
	record "$app_status" app-trust

	say "CHECK quarantined-app"
	assessment_status=0
	check_quarantined_app || assessment_status=$?
	record "$assessment_status" quarantined-app

	if [ "$fail" -ne 0 ]; then
		say "refusing to launch or install after a failed artifact check"
		finish
	fi
	say "CHECK launch"
	launch_status=0
	check_launch || launch_status=$?
	if [ "$(xattr -p com.apple.quarantine "$assessed")" != "$qvalue" ]; then
		say "FAIL quarantined-app: quarantine changed during smoke test"
		fail=$((fail + 1))
		finish
	fi
	say "assessment copy retained its original quarantine after smoke test"
	record_outcome "$launch_status" launch "$gatekeeper_reason"

	backup_installed_app

	say "CHECK self-update"
	if [ "$launch_status" -eq 2 ]; then
		self_status=2
		say "skipped because launch is waiting on Gatekeeper"
	else
		set +e
		check_self_update
		self_status=$?
		set -e
		if [ "$self_status" -eq 1 ]; then
			restore_installed_app_if_changed || true
		fi
	fi
	record_outcome "$self_status" self-update "$gatekeeper_reason"

	say "CHECK menu-update"
	if [ "$launch_status" -eq 2 ]; then
		menu_status=2
		say "skipped because launch is waiting on Gatekeeper"
	else
		set +e
		check_menu_update
		menu_status=$?
		set -e
		restore_menu_paths
		if [ "$menu_status" -eq 1 ]; then
			restore_installed_app_if_changed || true
		fi
	fi
	record_outcome "$menu_status" menu-update "$gatekeeper_reason"

	say "CHECK cask-metadata"
	set +e
	check_cask_metadata
	cask_status=$?
	set -e
	record "$cask_status" cask-metadata

	say "CHECK brew-upgrade"
	set +e
	check_brew_upgrade
	upgrade_status=$?
	set -e
	if [ "$upgrade_status" -ne 0 ]; then
		restore_installed_app_if_changed || true
	fi
	record "$upgrade_status" brew-upgrade

	say "CHECK brew-install"
	set +e
	check_brew_install
	install_status=$?
	set -e
	if [ "$install_status" -ne 0 ]; then
		restore_installed_app_if_changed || true
	fi
	record "$install_status" brew-install

	finish
}

finish() {
	if [ "$inventory_pending" = 1 ]; then
		check_inventory || true
	fi
	remove_run_artifacts
	say "CHECK cleanup"
	set +e
	check_no_strays
	cleanup_status=$?
	set -e
	record "$cleanup_status" cleanup
	say "RESULT pass=$pass fail=$fail inconclusive=$inconclusive"
	say "evidence=$evidence"
	if [ "$fail" -ne 0 ]; then
		exit 1
	fi
	if [ "$inconclusive" -ne 0 ]; then
		exit 2
	fi
	exit 0
}

self_test() {
	ok=0
	tmp=$(mktemp -d "${TMPDIR:-/tmp}/verify-updater-selftest.XXXXXX")
	trap 'rm -rf "$tmp"' EXIT INT TERM
	mkdir -p "$tmp/source/Contents/MacOS"
	printf 'fixture' >"$tmp/source/Contents/MacOS/updater"
	xattr -w com.apple.quarantine "0083;12345678;Safari;$(uuidgen)" "$tmp/source"
	if copy_for_launch "$tmp/source" "$tmp/copy" &&
		[ "$(quarantine_flags "$tmp/source")" = 0083 ] &&
		[ -z "$(quarantine_flags "$tmp/copy")" ] &&
		! copy_for_launch "$tmp/source" "$tmp/copy"; then
		printf '%s\n' "PASS launch-copy-isolation"
	else
		printf '%s\n' "FAIL launch-copy-isolation"
		ok=1
	fi
	if ( . "$(dirname "$0")/proof_test.sh" ); then
		printf '%s\n' "PASS quarantine and Homebrew guards"
	else
		printf '%s\n' "FAIL quarantine and Homebrew guards"
		ok=1
	fi
	if ( . "$(dirname "$0")/tap_test.sh" ); then
		printf '%s\n' "PASS stale Homebrew tap"
	else
		printf '%s\n' "FAIL stale Homebrew tap"
		ok=1
	fi
	if flags_unapproved 0083 && flags_unapproved 0181; then
		printf '%s\n' "PASS flags-unapproved"
	else
		printf '%s\n' "FAIL flags-unapproved"
		ok=1
	fi
	if flags_unapproved 01c1; then
		printf '%s\n' "FAIL flags-approved-bit"
		ok=1
	else
		printf '%s\n' "PASS flags-approved-bit"
	fi
	if flags_unapproved ""; then
		printf '%s\n' "FAIL flags-empty"
		ok=1
	else
		printf '%s\n' "PASS flags-empty"
	fi
	printf '%s\n' '    10 _dyld_start  (in dyld) + 0' >"$tmp/dyld.txt"
	printf '%s\n' '    10 _cgo_nativeLoop' '    10 -[NSApplication run]' >"$tmp/running.txt"
	if sample_text_is_dyld_stall "$tmp/dyld.txt" && ! sample_text_is_dyld_stall "$tmp/running.txt"; then
		printf '%s\n' "PASS dyld-stall"
	else
		printf '%s\n' "FAIL dyld-stall"
		ok=1
	fi
	printf '%s\n' 'Prompt shown (5, 0), waiting for response: com.updater.app' >"$tmp/wait.txt"
	printf '%s\n' 'Prompt shown (5, 0), waiting for response: com.updater.app' 'Marked application as user approved: 1, com.updater.app' >"$tmp/answered.txt"
	if log_text_prompt_waiting "$tmp/wait.txt" && ! log_text_prompt_waiting "$tmp/answered.txt"; then
		printf '%s\n' "PASS prompt-waiting"
	else
		printf '%s\n' "FAIL prompt-waiting"
		ok=1
	fi
	rm -rf "$tmp"
	trap - EXIT INT TERM
	return "$ok"
}

if [ "$mode" = self-test ]; then
	self_test
	exit $?
fi
main
