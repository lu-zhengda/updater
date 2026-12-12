#!/bin/sh
# Install the published Homebrew cask on a clean runner and upgrade to it
# from the previous published cask.
#
# The in-app self-updater needs a desktop session and Gatekeeper prompts, so
# this uses Homebrew: check out the previous cask from the tap, brew install
# it, return the tap to the published cask, brew upgrade, then uninstall and
# brew install the published cask on its own. The bundle version and
# `updater --version` must match. The published app must verify, be stapled,
# assess as Notarized Developer ID, and stay up under `updater menubar run`.
#
# Signing secrets and HOMEBREW_TAP_TOKEN are not read.
# VERIFY_RELEASE_ATTEMPTS (1-7) and VERIFY_RELEASE_SLEEP (0, 5, or 10) shrink
# the tap retry for the self-test. The release job does not set them.
# shellcheck shell=sh
set -eu

repo_tap=lu-zhengda/tap
cask_token=lu-zhengda/tap/updater
cask_name=updater
app_name=Updater.app

attempts=${VERIFY_RELEASE_ATTEMPTS:-7}
sleep_seconds=${VERIFY_RELEASE_SLEEP:-10}
appdir=${VERIFY_RELEASE_APPDIR:-/Applications}

usage() {
	echo "usage: verify-release.sh --install-cask [--previous X.Y.Z] [X.Y.Z]" >&2
	exit 2
}

case $attempts in
1 | 2 | 3 | 4 | 5 | 6 | 7) ;;
*)
	echo "VERIFY_RELEASE_ATTEMPTS must be 1-7" >&2
	exit 2
	;;
esac
case $sleep_seconds in
0 | 5 | 10) ;;
*)
	echo "VERIFY_RELEASE_SLEEP must be 0, 5, or 10" >&2
	exit 2
	;;
esac

install=false
previous=
while [ "$#" -gt 0 ]; do
	case $1 in
	--install-cask)
		install=true
		shift
		;;
	--previous)
		if [ "$#" -lt 2 ]; then
			usage
		fi
		previous=$2
		shift 2
		;;
	--)
		shift
		break
		;;
	-*)
		usage
		;;
	*)
		break
		;;
	esac
done
if [ "$install" != true ] || [ "$#" -gt 1 ]; then
	usage
fi
version=${1:-}

is_component() {
	case $1 in
	"" | *[!0-9]*)
		return 1
		;;
	0 | [1-9] | [1-9][0-9]*)
		return 0
		;;
	*)
		return 1
		;;
	esac
}

is_version() {
	case $1 in
	*.*.*) ;;
	*)
		return 1
		;;
	esac
	case $1 in
	*.*.*.*)
		return 1
		;;
	esac
	_major=${1%%.*}
	_rest=${1#*.}
	_minor=${_rest%%.*}
	_patch=${_rest#*.}
	is_component "$_major" && is_component "$_minor" && is_component "$_patch"
}

strip_v() {
	case $1 in
	v*)
		printf '%s' "${1#v}"
		;;
	*)
		printf '%s' "$1"
		;;
	esac
}

version=$(strip_v "$version")
previous=$(strip_v "$previous")
if [ -n "$version" ] && ! is_version "$version"; then
	echo "version must look like X.Y.Z" >&2
	exit 2
fi
if [ -n "$previous" ] && ! is_version "$previous"; then
	echo "previous version must look like X.Y.Z" >&2
	exit 2
fi

version_less() {
	_a=$1
	_b=$2
	while [ -n "$_a" ] || [ -n "$_b" ]; do
		_aa=${_a%%.*}
		_bb=${_b%%.*}
		if [ "$_a" = "$_aa" ]; then
			_a=
		else
			_a=${_a#*.}
		fi
		if [ "$_b" = "$_bb" ]; then
			_b=
		else
			_b=${_b#*.}
		fi
		if [ -z "$_aa" ]; then
			_aa=0
		fi
		if [ -z "$_bb" ]; then
			_bb=0
		fi
		if [ "$_aa" -lt "$_bb" ]; then
			return 0
		fi
		if [ "$_aa" -gt "$_bb" ]; then
			return 1
		fi
	done
	return 1
}

cask_version() {
	awk -F '"' '$1 ~ /^[[:space:]]*version / { print $2; exit }' "$1" | tr -d '\r'
}

plist_version() {
	python3 -c 'import plistlib,sys; print(plistlib.load(open(sys.argv[1], "rb"))["CFBundleShortVersionString"])' "$1"
}

fail() {
	echo "FAIL: $*" >&2
	exit 1
}

resolve_versions() {
	if [ -n "$version" ] && [ -n "$previous" ]; then
		return 0
	fi
	if ! command -v gh >/dev/null 2>&1; then
		fail "gh is required to choose the published version"
	fi
	_json=$(gh release list --repo lu-zhengda/updater --limit 100 --json tagName,isDraft,isPrerelease)
	_resolved=$(printf '%s' "$_json" | python3 -c '
import json, sys
want = sys.argv[1]
rels = json.load(sys.stdin)
tags = []
for rel in rels:
    if rel.get("isDraft") or rel.get("isPrerelease"):
        continue
    tag = rel.get("tagName") or ""
    if tag.startswith("v"):
        tags.append(tag[1:])

def ok(value):
    parts = value.split(".")
    if len(parts) != 3:
        return False
    for part in parts:
        if not part.isdigit():
            return False
        if part != "0" and part.startswith("0"):
            return False
    return True

tags = [tag for tag in tags if ok(tag)]
if want == "":
    if len(tags) < 2:
        sys.stderr.write("need two stable releases to choose an upgrade\n")
        sys.exit(1)
    sys.stdout.write(tags[0] + "\n" + tags[1] + "\n")
    sys.exit(0)
if want not in tags:
    sys.stderr.write("release %s is not a stable release\n" % want)
    sys.exit(1)
index = tags.index(want)
if index + 1 >= len(tags):
    sys.stderr.write("no stable release before %s\n" % want)
    sys.exit(1)
sys.stdout.write(tags[index + 1] + "\n")
' "$version") || fail "could not choose the previous release"
	if [ -z "$version" ]; then
		version=$(printf '%s\n' "$_resolved" | awk 'NR==1 { print; exit }')
		if [ -z "$previous" ]; then
			previous=$(printf '%s\n' "$_resolved" | awk 'NR==2 { print; exit }')
		fi
	else
		previous=$(printf '%s\n' "$_resolved" | awk 'NR==1 { print; exit }')
	fi
	if ! is_version "$version" || ! is_version "$previous"; then
		fail "resolved versions [$version] [$previous] are not X.Y.Z"
	fi
}

require_tools() {
	for _cmd in brew git python3 codesign spctl xcrun sw_vers; do
		if ! command -v "$_cmd" >/dev/null 2>&1; then
			fail "$_cmd is required"
		fi
	done
}

require_macos() {
	_product=$(sw_vers -productVersion)
	_major=${_product%%.*}
	case $_major in
	"" | *[!0-9]*)
		fail "unreadable macOS version"
		;;
	esac
	if [ "$_major" -lt 26 ]; then
		fail "updater requires macOS 26; this runner is $_product"
	fi
}

require_clean() {
	_list=$(brew list --cask --versions "$cask_name" 2>/dev/null || true)
	if [ -n "$_list" ] || [ -e "$app" ]; then
		echo "A clean runner with no existing Updater installation is required." >&2
		exit 1
	fi
}

wait_for_published_cask() {
	_attempt=1
	while :; do
		_found=$(cask_version "$cask_file")
		if [ "$_found" = "$version" ]; then
			return 0
		fi
		if [ -n "$_found" ] && version_less "$version" "$_found"; then
			fail "tap cask is $_found; this check installs the live cask, not $version"
		fi
		echo "attempt $_attempt/$attempts: cask version [${_found:-missing}] != $version" >&2
		if [ "$_attempt" -ge "$attempts" ]; then
			fail "tap cask is not $version"
		fi
		if [ "$sleep_seconds" -gt 0 ]; then
			sleep "$sleep_seconds"
		fi
		git -C "$tap_repo" pull --ff-only
		_attempt=$((_attempt + 1))
	done
}

find_previous_commit() {
	_found=
	for _commit in $(git -C "$tap_repo" log --format=%H -- Casks/updater.rb); do
		git -C "$tap_repo" show "$_commit:Casks/updater.rb" >"$work/candidate.rb"
		_got=$(cask_version "$work/candidate.rb")
		if [ "$_got" = "$previous" ]; then
			_found=$_commit
			break
		fi
	done
	if [ -z "$_found" ]; then
		fail "tap history has no updater cask at $previous"
	fi
	previous_commit=$_found
}

assert_versions() {
	_want=$1
	_list=$(brew list --cask --versions "$cask_name" 2>/dev/null || true)
	if [ "$_list" != "$cask_name $_want" ]; then
		fail "brew list [${_list:-missing}] != $cask_name $_want"
	fi
	_plist=$(plist_version "$app/Contents/Info.plist")
	if [ "$_plist" != "$_want" ]; then
		fail "CFBundleShortVersionString [$_plist] != $_want"
	fi
	_reported=$("$binary" --version 2>&1 || true)
	case $_reported in
	*"$_want"*) ;;
	*)
		fail "updater --version [${_reported:-missing}] does not contain $_want"
		;;
	esac
	_link=$prefix/bin/updater
	if [ ! -x "$_link" ]; then
		fail "brew did not link updater"
	fi
	_linked=$("$_link" --version 2>&1 || true)
	if [ "$_linked" != "$_reported" ]; then
		fail "linked updater --version [$_linked] != app [$_reported]"
	fi
	_seen=$(brew_info_version)
	if [ "$_seen" != "$_want" ]; then
		fail "brew info version [$_seen] != $_want"
	fi
}

brew_info_version() {
	brew info --json=v2 --cask "$cask_token" | python3 -c '
import json, sys
data = json.load(sys.stdin)
casks = data.get("casks") or []
if not casks:
    sys.exit(1)
print(casks[0].get("version") or "")
'
}

assert_published() {
	assert_versions "$version"
	codesign --verify --deep --strict "$app"
	_assess=$(spctl --assess --type execute --verbose=4 "$app" 2>&1) || fail "spctl rejected $app_name"
	case $_assess in
	*"Notarized Developer ID"*) ;;
	*)
		fail "spctl did not report Notarized Developer ID"
		;;
	esac
	xcrun stapler validate "$app" >/dev/null
	launch_menubar
}

launch_menubar() {
	_log=$work/launch.log
	: >"$_log"
	"$binary" menubar run </dev/null >"$_log" 2>&1 &
	child=$!
	sleep 3
	if ! kill -0 "$child" 2>/dev/null; then
		echo "updater menubar run exited" >&2
		tail -n 40 "$_log" >&2 || true
		fail "updater menubar run did not stay running"
	fi
	kill "$child" 2>/dev/null || true
	_i=0
	while kill -0 "$child" 2>/dev/null; do
		_i=$((_i + 1))
		if [ "$_i" -gt 25 ]; then
			kill -9 "$child" 2>/dev/null || true
			break
		fi
		sleep 0.2
	done
	child=
	echo "PASS updater $version menu bar stays running"
}

installed=false
child=
tap_repo=
branch=
work=

cleanup() {
	_status=$?
	trap - EXIT
	if [ -n "$child" ]; then
		kill "$child" 2>/dev/null || true
		kill -9 "$child" 2>/dev/null || true
	fi
	if [ "$installed" = true ]; then
		brew uninstall --cask "$cask_name" >/dev/null 2>&1 || true
	fi
	if [ -n "$work" ]; then
		rm -rf "$work"
	fi
	exit "$_status"
}
trap cleanup EXIT

require_tools
require_macos
resolve_versions
if ! version_less "$previous" "$version"; then
	fail "previous $previous is not older than $version"
fi
app=$appdir/$app_name
binary=$app/Contents/MacOS/updater
require_clean

export HOMEBREW_NO_AUTO_UPDATE=1
export HOMEBREW_NO_ENV_HINTS=1
export HOMEBREW_NO_ANALYTICS=1
export HOMEBREW_NO_INSTALL_CLEANUP=1
export GIT_TERMINAL_PROMPT=0

work=$(mktemp -d)
brew tap "$repo_tap"
brew trust "$repo_tap"
tap_repo=$(brew --repo lu-zhengda/homebrew-tap)
cask_file=$tap_repo/Casks/updater.rb
prefix=$(brew --prefix)
if [ ! -f "$cask_file" ]; then
	fail "tap is missing Casks/updater.rb"
fi

wait_for_published_cask
if [ "$(git -C "$tap_repo" rev-parse --is-shallow-repository)" = true ]; then
	git -C "$tap_repo" fetch --unshallow origin
	if [ "$(cask_version "$cask_file")" != "$version" ]; then
		fail "unshallow changed the published cask"
	fi
fi
if [ -n "$(git -C "$tap_repo" status --porcelain)" ]; then
	fail "tap checkout is dirty"
fi
branch=$(git -C "$tap_repo" symbolic-ref --short HEAD)
find_previous_commit

git -C "$tap_repo" checkout --detach "$previous_commit"
if [ "$(cask_version "$cask_file")" != "$previous" ]; then
	fail "checked out cask is not $previous"
fi
if [ "$(brew_info_version)" != "$previous" ]; then
	fail "brew info did not read cask $previous"
fi
brew install --cask --appdir="$appdir" "$cask_token"
installed=true
if [ "$(git -C "$tap_repo" rev-parse HEAD)" != "$previous_commit" ]; then
	fail "brew install moved the tap checkout"
fi
if [ -n "$(git -C "$tap_repo" status --porcelain)" ]; then
	fail "brew install dirtied the tap"
fi
assert_versions "$previous"
echo "PASS brew install updater $previous"

git -C "$tap_repo" checkout "$branch"
if [ "$(cask_version "$cask_file")" != "$version" ]; then
	fail "tap did not return to cask $version"
fi
if [ "$(brew_info_version)" != "$version" ]; then
	fail "brew info did not read cask $version before upgrade"
fi
brew upgrade --cask "$cask_token"
assert_published
echo "PASS brew upgrade updater $previous -> $version"

brew uninstall --cask "$cask_name"
installed=false
_left=$(brew list --cask --versions "$cask_name" 2>/dev/null || true)
if [ -n "$_left" ] || [ -e "$app" ]; then
	fail "uninstall left updater installed"
fi
echo "PASS brew uninstall updater"

brew install --cask --appdir="$appdir" "$cask_token"
installed=true
assert_published
echo "PASS brew install updater $version"
