#!/bin/sh
# v0.24.1 is the real tag that has no Release. After v0.24.2 existed, that
# tag was no longer the in-progress publish. The checker must fail on that
# pair unless the tag is allowlisted, and must pass once it is.
# shellcheck shell=sh
set -eu

root=$(cd -- "$(dirname "$0")/.." && pwd)
checker=$root/scripts/orphan-release-tags.sh
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

fail() {
	echo "FAIL: $*" >&2
	exit 1
}

run() {
	name=$1
	ORPHAN_TAGS=$2
	ORPHAN_RELEASES=$3
	ORPHAN_ALLOWLIST=$4
	shift 4
	export ORPHAN_TAGS ORPHAN_RELEASES ORPHAN_ALLOWLIST
	set +e
	sh "$checker" >"$tmp/$name.out" 2>"$tmp/$name.err"
	status=$?
	set -e
	unset ORPHAN_TAGS ORPHAN_RELEASES ORPHAN_ALLOWLIST
	if [ "$status" -ne "$1" ]; then
		echo "exit $status want $1" >&2
		cat "$tmp/$name.out" "$tmp/$name.err" >&2
		fail "$name"
	fi
	if [ -n "${2:-}" ] && ! grep -F "$2" "$tmp/$name.out" "$tmp/$name.err" >/dev/null; then
		cat "$tmp/$name.out" "$tmp/$name.err" >&2
		fail "$name missing $2"
	fi
	echo "ok: $name"
}

printf '%s\n' v0.24.1 >"$tmp/allow.txt"
: >"$tmp/empty"
run historical-orphan 'v0.24.0
v0.24.1
v0.24.2' 'v0.24.0
v0.24.2' "$tmp/empty" 1 "v0.24.1"
run allowlisted 'v0.24.0
v0.24.1
v0.24.2' 'v0.24.0
v0.24.2' "$tmp/allow.txt" 0 "allowlisted"
run in-progress 'v0.24.0
v0.24.1' 'v0.24.0' "$tmp/empty" 0 "newest tag"
run new-orphan 'v0.24.3
v0.24.5
v0.24.6' 'v0.24.3
v0.24.6' "$tmp/allow.txt" 1 "v0.24.5"

# The live reads, with git and curl replaced by stubs. Each stub fails its
# first *_FAILS calls, writing half an answer before it dies, and counts calls.
sha=e8fed2641a45c41bde56be276726a7e9af4f9426
bin=$tmp/bin
mkdir "$bin"
cat >"$bin/git" <<'EOF'
#!/bin/sh
if [ "$1" != ls-remote ]; then
	exit 1
fi
echo x >>"$STUB/git.calls"
if [ "$(wc -l <"$STUB/git.calls")" -le "$GIT_FAILS" ]; then
	printf '%s\trefs/tags/v9.9.9\n' "$SHA"
	if [ -n "${GIT_HANGS:-}" ]; then
		sleep 20 &
		echo $! >"$STUB/git.child"
		wait
	fi
	echo "fatal: unable to access: Failed to connect" >&2
	exit 128
fi
tr '@%^' '\000\013\011' <"$STUB/tags"
EOF
cat >"$bin/curl" <<'EOF'
#!/bin/sh
echo x >>"$STUB/curl.calls"
case " $* " in
*" --connect-timeout 15 --max-time "[1-9]*) ;;
*)
	echo "curl has no time limit" >&2
	exit 2
	;;
esac
if [ "$(wc -l <"$STUB/curl.calls")" -le "$CURL_FAILS" ]; then
	printf '[{"tag_name":'
	echo "curl: (28) Connection timed out" >&2
	exit 28
fi
printf '%s' "$RELEASES_JSON"
EOF
chmod +x "$bin/git" "$bin/curl"

# live NAME GIT-FAILS CURL-FAILS TAGS WANT-EXIT WANT-TEXT WANT-GIT WANT-CURL
live() {
	name=$1
	stub=$tmp/$name
	mkdir "$stub"
	: >"$stub/git.calls"
	: >"$stub/curl.calls"
	for tag in $4; do
		printf '%s\trefs/tags/%s\n' "$sha" "$tag"
	done >"$stub/tags"
	set +e
	env -u ORPHAN_TAGS -u ORPHAN_RELEASES -u GITHUB_TOKEN PATH="$bin:$PATH" \
		STUB="$stub" SHA="$sha" GIT_FAILS="$2" CURL_FAILS="$3" ORPHAN_ATTEMPTS=3 \
		ORPHAN_RETRY_DELAY=0 ORPHAN_ALLOWLIST="$tmp/allow.txt" \
		sh "$checker" >"$stub/out" 2>"$stub/err"
	status=$?
	set -e
	git_calls=$(wc -l <"$stub/git.calls" | tr -d ' ')
	curl_calls=$(wc -l <"$stub/curl.calls" | tr -d ' ')
	if [ "$status" -ne "$5" ] || [ "$git_calls" -ne "$7" ] || [ "$curl_calls" -ne "$8" ] ||
		! grep -F "$6" "$stub/out" "$stub/err" >/dev/null; then
		echo "exit $status want $5; git $git_calls want $7; curl $curl_calls want $8; text: $6" >&2
		cat "$stub/out" "$stub/err" >&2
		fail "$name"
	fi
	if [ "$5" -ne 0 ] && grep -F "every tag has" "$stub/out" >/dev/null; then
		fail "$name also reported a pass"
	fi
	echo "ok: $name"
}

# shellcheck disable=SC2089 # JSON text, only ever used quoted
good_json='[{"tag_name":"v0.24.0"},{"tag_name":"v0.24.2"}]'
RELEASES_JSON=$good_json
# shellcheck disable=SC2090
export RELEASES_JSON
all='v0.24.0 v0.24.1 v0.24.2'
live network-ok 0 0 "$all" 0 "allowlisted" 1 1
live git-fails-once 1 0 "$all" 0 "allowlisted" 2 1
live curl-fails-once 0 1 "$all" 0 "allowlisted" 1 2
live git-outage 99 0 "$all" 1 "could not read the tags" 3 0
live curl-outage 0 99 "$all" 1 "could not read the GitHub Releases" 1 3
live orphan-after-retry 1 1 "v0.23.9 $all" 1 "v0.23.9" 2 2
live no-tags 0 0 "" 1 "could not read version tags" 1 0
sha_ok=$sha
sha=truncated
live bad-tag-line 0 0 "$all" 1 "not a tag" 1 0
sha=$sha_ok
live nul-in-tag 0 0 "v0.23.9@ $all" 1 "not a tag" 1 0
live control-character-in-tag 0 0 "v0.23.9%$sha^refs/tags/v0.24.0 $all" 1 "not a tag" 1 0
RELEASES_JSON='[{"tag_name":"v0.24.0\nv0.23.9"},{"tag_name":"v0.24.2"}]'
live bad-release-name 0 0 "v0.23.9 $all" 1 "bad tag name" 1 1
RELEASES_JSON='[{"tag_name":"v0.24.0"},{"tag_name":"v0.23.9\u0000"},{"tag_name":"v0.24.2"}]'
live nul-in-release-name 0 0 "v0.23.9 $all" 1 "bad tag name" 1 1
RELEASES_JSON='[{"tag_name":"v0.24.0"},{"tag_name":"v0.23.8","tag_name":"v0.23.9"},{"tag_name":"v0.24.2"}]'
live repeated-tag-name 0 0 "v0.23.9 $all" 1 "not valid JSON: repeated key" 1 1
RELEASES_JSON='[{"tag_name":"v0.24.0","id":NaN},{"tag_name":"v0.24.2"}]'
live not-a-json-number 0 0 "$all" 1 "not valid JSON: NaN" 1 1
RELEASES_JSON='[{"tag_name":"v0.24.0"},'
live cut-off-json 0 0 "$all" 1 "not valid JSON" 1 1
RELEASES_JSON='<html>busy</html>'
live html-answer 0 0 "$all" 1 "not valid JSON" 1 1
RELEASES_JSON=
live empty-answer 0 0 "$all" 1 "not valid JSON" 1 1
RELEASES_JSON='"v0.24.0"'
live not-a-list 0 0 "$all" 1 "not a list" 1 1
RELEASES_JSON='{"message":"Bad credentials"}'
live error-object 0 0 "$all" 1 "FAIL: GitHub Releases: Bad credentials" 1 1
RELEASES_JSON='[{"tag_name":"v0.24.0"},{"tag_name":"v0.24.2"},{"name":"v0.24.1"}]'
live release-without-tag 0 0 "$all" 1 "bad tag name: None" 1 1
RELEASES_JSON=$good_json

GIT_HANGS=1 ORPHAN_TRY_LIMIT=2
export GIT_HANGS ORPHAN_TRY_LIMIT
live git-hangs-once 1 0 "$all" 0 "no answer within 2 seconds" 2 1
unset GIT_HANGS ORPHAN_TRY_LIMIT
child=$(cat "$tmp/git-hangs-once/git.child")
if [ "${child:-0}" -le 1 ]; then
	fail "the hanging git never started its child"
fi
if kill -0 "$child" 2>/dev/null; then
	fail "a timed-out git left its child running"
fi
echo "ok: timed-out git leaves no child"

if [ -f "$root/scripts/known-orphan-tags.txt" ] &&
	grep -Fxq 'v0.24.1' "$root/scripts/known-orphan-tags.txt"; then
	echo "ok: allowlist names v0.24.1"
else
	fail "known-orphan-tags.txt dropped v0.24.1"
fi

echo "orphan release tag tests ok"
