#!/bin/sh
# Fail when a vX.Y.Z tag has no GitHub Release.
#
# The greatest unreleased tag is ignored: release-on-merge creates the tag
# before the Release exists. Every older unreleased tag is a failed publish
# that was left behind. v0.24.1 is listed in scripts/known-orphan-tags.txt
# because that tag stays.
#
# Tests set ORPHAN_TAGS and ORPHAN_RELEASES to newline-separated tag names
# and ORPHAN_ALLOWLIST to a file. Without those, this reads origin and GitHub.
# Each read gets ORPHAN_ATTEMPTS tries, with a wait that starts at
# ORPHAN_RETRY_DELAY seconds and doubles. A read that still fails is a failure:
# an unread tag list must not pass as "no orphans".
# shellcheck shell=sh
set -eu

root=$(cd -- "$(dirname "$0")/.." && pwd)
allowlist=${ORPHAN_ALLOWLIST:-$root/scripts/known-orphan-tags.txt}
repo=${ORPHAN_REPO:-lu-zhengda/updater}
attempts=${ORPHAN_ATTEMPTS:-4}
retry_delay=${ORPHAN_RETRY_DELAY:-2}
try_limit=${ORPHAN_TRY_LIMIT:-30}

fail() {
	echo "FAIL: $*" >&2
	exit 1
}

max_version() {
	printf '%s\n' "$1" | sed '/^$/d' | while IFS= read -r tag; do
		printf '%s\t%s\n' "${tag#v}" "$tag"
	done | sort -t. -k1,1n -k2,2n -k3,3n | tail -n 1 | awk -F '	' '{print $2}'
}

greater() {
	top=$(max_version "$(printf '%s\n%s\n' "$1" "$2")")
	[ "$top" = "$1" ] && [ "$1" != "$2" ]
}

read_allowlist() {
	if [ ! -f "$allowlist" ]; then
		return 0
	fi
	sed -e 's/#.*//' -e '/^[[:space:]]*$/d' "$allowlist"
}

# read_with_retry WHAT FILE COMMAND... leaves the output of the first try that
# succeeds in FILE. Each try starts the file again, so a cut-off read is dropped.
read_with_retry() {
	what=$1
	out=$2
	shift 2
	try=1
	delay=$retry_delay
	until "$@" >"$out"; do
		if [ "$try" -ge "$attempts" ]; then
			fail "could not read $what after $attempts tries; this is a network or GitHub failure, not an orphan tag"
		fi
		echo "reading $what failed (try $try of $attempts); next try in ${delay}s" >&2
		sleep "$delay"
		try=$((try + 1))
		delay=$((delay * 2))
	done
}

# git has no connect timeout of its own and waits 75 seconds on macOS. Its
# transfer runs in a child process, so the limit ends the whole group.
# shellcheck disable=SC2329 # called through read_with_retry
ls_remote_tags() {
	python3 -c 'import os, signal, subprocess, sys
limit = float(sys.argv[1])
child = subprocess.Popen(sys.argv[2:], start_new_session=True)
try:
    code = child.wait(timeout=limit)
except subprocess.TimeoutExpired:
    os.killpg(child.pid, signal.SIGKILL)
    child.wait()
    sys.exit("git ls-remote gave no answer within %g seconds" % limit)
sys.exit(code if code >= 0 else 128 - code)' \
		"$try_limit" git ls-remote --tags "https://github.com/$repo.git"
}

# shellcheck disable=SC2329 # called through read_with_retry
get_releases() {
	set -- -fsSL --connect-timeout 15 --max-time "$try_limit" \
		-H "Accept: application/vnd.github+json" \
		-H "User-Agent: updater-orphan-check"
	if [ -n "$auth_header" ]; then
		set -- "$@" -H "$auth_header"
	fi
	curl "$@" "https://api.github.com/repos/${repo}/releases?per_page=100"
}

if [ -n "${ORPHAN_TAGS:-}" ]; then
	tags=$(printf '%s\n' "$ORPHAN_TAGS" | sed '/^$/d')
	releases=$(printf '%s\n' "${ORPHAN_RELEASES:-}" | sed '/^$/d')
else
	tmp=$(mktemp -d)
	trap 'rm -rf "$tmp"' EXIT
	read_with_retry "the tags of $repo" "$tmp/tags" ls_remote_tags
	tags=$(python3 -c 'import re, sys
names = set()
for line in filter(None, sys.stdin.read().split("\n")):
    if not re.fullmatch(r"([0-9a-f]{40}|[0-9a-f]{64})\trefs/tags/[!-~]+", line):
        raise SystemExit("FAIL: git ls-remote gave a line that is not a tag: %r" % line[:200])
    name = line.split("refs/tags/", 1)[1]
    if re.fullmatch(r"v[0-9]+\.[0-9]+\.[0-9]+", name):
        names.add(name)
print("\n".join(sorted(names)))' <"$tmp/tags")
	if [ -z "$tags" ]; then
		fail "could not read version tags for $repo"
	fi
	# Actions blocks unauthenticated api.github.com and does not put a token
	# in GH_TOKEN. The checkout credential is already on this repo.
	auth_header=$(git config --get http.https://github.com/.extraheader || true)
	if [ -z "$auth_header" ] && [ -n "${GITHUB_TOKEN:-}" ]; then
		auth_header=$(printf 'AUTHORIZATION: bearer %s' "$GITHUB_TOKEN")
	fi
	read_with_retry "the GitHub Releases of $repo" "$tmp/releases" get_releases
	releases=$(python3 -c 'import json, re, sys

def reject(what):
    raise ValueError(what)

def unique(pairs):
    keys = [key for key, _ in pairs]
    return dict(pairs) if len(set(keys)) == len(keys) else reject("repeated key")

try:
    data = json.loads(sys.stdin.buffer.read().decode("utf-8"),
                      object_pairs_hook=unique, parse_constant=reject)
except ValueError as err:
    raise SystemExit("FAIL: the GitHub Releases answer is not valid JSON: %s" % err)
if isinstance(data, dict):
    raise SystemExit("FAIL: GitHub Releases: %s" % data.get("message", "the answer is not a list"))
if not isinstance(data, list):
    raise SystemExit("FAIL: GitHub Releases: the answer is not a list")
names = [item.get("tag_name") if isinstance(item, dict) else None for item in data]
for name in names:
    if not isinstance(name, str) or not re.fullmatch(r"[!-~]+", name):
        raise SystemExit("FAIL: GitHub gave a release with a bad tag name: %r" % (name,))
print("\n".join(names))' <"$tmp/releases")
	if [ -z "$releases" ]; then
		fail "could not read GitHub Releases for $repo"
	fi
	release_count=$(printf '%s\n' "$releases" | sed '/^$/d' | wc -l | tr -d ' ')
	if [ "$release_count" -ge 100 ]; then
		fail "GitHub returned 100 releases; the check would miss older ones"
	fi
fi

allowed=$(read_allowlist || true)
unreleased=$(printf '%s\n' "$tags" | while IFS= read -r tag; do
	[ -n "$tag" ] || continue
	if printf '%s\n' "$releases" | grep -Fxq "$tag"; then
		continue
	fi
	if printf '%s\n' "$allowed" | grep -Fxq "$tag"; then
		continue
	fi
	printf '%s\n' "$tag"
done)

if [ -z "$unreleased" ]; then
	echo "every tag has a Release or is allowlisted"
	exit 0
fi

max_unreleased=$(max_version "$unreleased")
max_released=$(max_version "$releases")
if [ -n "$max_released" ] && greater "$max_unreleased" "$max_released"; then
	unreleased=$(printf '%s\n' "$unreleased" | grep -Fxv "$max_unreleased" || true)
fi

if [ -z "$unreleased" ]; then
	echo "unreleased $max_unreleased is the newest tag; publish may still be running"
	exit 0
fi

echo "tags with no GitHub Release:" >&2
printf '%s\n' "$unreleased" >&2
fail "a tag was published without a Release"
