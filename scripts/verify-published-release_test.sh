#!/bin/sh
# Proves verify-published-release.sh fails closed on a stale cask, a bad
# tarball URL, a non-200 download, a body that is not larger than 1 MiB, a cask
# sha256 that is not the tarball's, and a DMG missing from or wrong in checksums.txt.
# A contents API 403 or 429 must succeed only through the raw fallback when
# that body passes the same checks, and the refusal line must show rate-limit
# headers without tokens.
# Curl is a fixture. No network and no credentials.
# shellcheck shell=sh
set -eu

root=$(cd -- "$(dirname "$0")/.." && pwd)
script=$root/scripts/verify-published-release.sh
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

fail() {
	echo "FAIL: $*" >&2
	exit 1
}

log=$tmp/curl.log
count=$tmp/curl.count
sleeplog=$tmp/sleep.log
bin=$tmp/bin
mkdir -p "$bin"

# The fixture curl writes this body for both assets.
dd if=/dev/zero of="$tmp/big" bs=1048577 count=1 >/dev/null 2>&1
if command -v sha256sum >/dev/null 2>&1; then
	big_sha=$(sha256sum "$tmp/big" | awk '{ print $1 }')
else
	big_sha=$(shasum -a 256 "$tmp/big" | awk '{ print $1 }')
fi
export FIX_BIG_SHA=$big_sha
cat >"$tmp/good.rb" <<EOF
cask "updater" do
  version "0.25.0"
  sha256 "$big_sha"
  url "https://github.com/lu-zhengda/updater/releases/download/v#{version}/updater_#{version}_darwin.tar.gz"
end
EOF
cat >"$tmp/bad-sha.rb" <<'EOF'
cask "updater" do
  version "0.25.0"
  sha256 "0000000000000000000000000000000000000000000000000000000000000000"
  url "https://github.com/lu-zhengda/updater/releases/download/v#{version}/updater_#{version}_darwin.tar.gz"
end
EOF
cat >"$tmp/old.rb" <<'EOF'
cask "updater" do
  version "0.24.9"
  url "https://github.com/lu-zhengda/updater/releases/download/v#{version}/updater_#{version}_darwin.tar.gz"
end
EOF
cat >"$tmp/newer.rb" <<'EOF'
cask "updater" do
  version "0.27.0"
  sha256 "0000000000000000000000000000000000000000000000000000000000000000"
  url "https://github.com/lu-zhengda/updater/releases/download/v#{version}/updater_#{version}_darwin.tar.gz"
end
EOF
cat >"$tmp/bad-url.rb" <<'EOF'
cask "updater" do
  version "0.25.0"
  url "https://github.com/lu-zhengda/updater/releases/download/v#{version}/not-the-asset.tar.gz"
end
EOF

cat >"$bin/curl" <<'EOF'
#!/bin/sh
set -eu
printf '%s\n' "$*" >>"$FIX_LOG"
if [ -n "${GITHUB_TOKEN:-}" ] || [ -n "${GH_TOKEN:-}" ] || [ -n "${HOMEBREW_TAP_TOKEN:-}" ] || [ -n "${GITHUB_ENTERPRISE_TOKEN:-}" ]; then
	printf '%s\n' leak >>"$FIX_LOG"
	exit 9
fi
out=
hdr=
prev=
for arg in "$@"; do
	if [ "$prev" = "-o" ]; then
		out=$arg
	fi
	if [ "$prev" = "-D" ]; then
		hdr=$arg
	fi
	prev=$arg
done
url=$prev
if [ -z "${out:-}" ]; then
	echo "fixture curl missing -o" >&2
	exit 2
fi
write_big() {
	dd if=/dev/zero of="$out" bs=1048577 count=1 >/dev/null 2>&1
	printf '%s' 200
}
poison_body() {
	pad=
	i=0
	while [ "$i" -lt 300 ]; do
		pad="${pad}A"
		i=$((i + 1))
	done
	printf '%s' "{\"message\":\"API rate limit exceeded\",\"tok\":\"super-secret\",\"pat\":\"github_pat_11AAAAzzzz\"}${pad}" >"$out"
}
write_rate_headers() {
	status=$1
	style=$2
	[ -n "${hdr:-}" ] || return 0
	{
		printf '%s\n' 'HTTP/1.1 302 Found'
		printf '%s\n' 'retry-after: 7'
		printf '%s\n' 'x-ratelimit-remaining: 50'
		printf '%s\n' 'x-ratelimit-reset: 111'
		printf '%s\n' ''
		printf 'HTTP/2 %s\n' "$status"
		printf '%s\n' 'authorization: Bearer super-secret'
		printf '%s\n' 'x-ratelimit-remaining: 0'
		printf '%s\n' 'set-cookie: session=super-secret'
		case $style in
		retry)
			printf '%s\n' 'x-ratelimit-reset: 4000000000'
			printf '%s\n' 'retry-after: 12'
			;;
		reset)
			printf '%s\n' 'x-ratelimit-reset: 4000000000'
			;;
		budget)
			printf '%s\n' 'x-ratelimit-reset: 4000000000'
			printf '%s\n' 'retry-after: 100'
			;;
		zero)
			printf '%s\n' 'retry-after: 0'
			;;
		esac
	} >"$hdr"
}
api_refused() {
	status=403
	style=retry
	case $FIX_MODE in
	cask-429-raw-ok)
		status=429
		;;
	cask-403-reset)
		style=reset
		;;
	cask-403-budget)
		style=budget
		;;
	cask-403-zero)
		style=zero
		;;
	esac
	poison_body
	write_rate_headers "$status" "$style"
	printf '%s' "$status"
}
case $url in
*raw.githubusercontent.com/lu-zhengda/homebrew-tap/main/Casks/updater.rb*)
	case $FIX_MODE in
	cask-403-raw-ok | cask-429-raw-ok)
		cp "$FIX_GOOD" "$out"
		printf '%s' 200
		;;
	cask-403-raw-stale)
		cp "$FIX_OLD" "$out"
		printf '%s' 200
		;;
	cask-403-raw-badsha)
		cp "$FIX_BAD_SHA" "$out"
		printf '%s' 200
		;;
	cask-403-raw-badurl)
		cp "$FIX_BAD_URL" "$out"
		printf '%s' 200
		;;
	cask-403-both | cask-403-reset | cask-403-budget | cask-403-zero)
		api_refused
		;;
	*)
		echo "fixture curl unexpected raw url" >&2
		exit 9
		;;
	esac
	;;
*Casks/updater.rb)
	case $FIX_MODE in
	cask-403-raw-ok | cask-403-raw-stale | cask-403-raw-badsha | cask-403-raw-badurl | cask-403-both | cask-403-reset | cask-403-budget | cask-403-zero | cask-429-raw-ok)
		api_refused
		;;
	cask-404)
		printf '%s' nope >"$out"
		printf '%s' 404
		;;
	retry-version)
		n=0
		if [ -f "$FIX_COUNT" ]; then
			n=$(cat "$FIX_COUNT")
		fi
		n=$((n + 1))
		printf '%s\n' "$n" >"$FIX_COUNT"
		if [ "$n" -eq 1 ]; then
			cp "$FIX_OLD" "$out"
		else
			cp "$FIX_GOOD" "$out"
		fi
		printf '%s' 200
		;;
	bad-version)
		cp "$FIX_OLD" "$out"
		printf '%s' 200
		;;
	bad-url)
		cp "$FIX_BAD_URL" "$out"
		printf '%s' 200
		;;
	bad-sha)
		cp "$FIX_BAD_SHA" "$out"
		printf '%s' 200
		;;
	moved-on)
		cp "$FIX_NEWER" "$out"
		printf '%s' 200
		;;
	*)
		cp "$FIX_GOOD" "$out"
		printf '%s' 200
		;;
	esac
	;;
*checksums.txt)
	case $FIX_MODE in
	checksums-404)
		printf '%s' nope >"$out"
		printf '%s' 404
		;;
	checksums-wrong)
		printf '%s  %s\n' 1111111111111111111111111111111111111111111111111111111111111111 Updater-0.25.0.dmg >"$out"
		printf '%s' 200
		;;
	checksums-missing)
		printf '%s  %s\n' "$FIX_BIG_SHA" updater_0.25.0_darwin.tar.gz >"$out"
		printf '%s' 200
		;;
	*)
		printf '%s  %s\n%s  %s\n' "$FIX_BIG_SHA" Updater-0.25.0.dmg "$FIX_BIG_SHA" updater_0.25.0_darwin.tar.gz >"$out"
		printf '%s' 200
		;;
	esac
	;;
*_darwin.tar.gz)
	case $FIX_MODE in
	tarball-404)
		printf '%s' missing >"$out"
		printf '%s' 404
		;;
	curl-fail)
		exit 28
		;;
	*)
		write_big
		;;
	esac
	;;
*.dmg)
	case $FIX_MODE in
	dmg-small)
		printf '%s' tiny >"$out"
		printf '%s' 200
		;;
	dmg-exact)
		dd if=/dev/zero of="$out" bs=1048576 count=1 >/dev/null 2>&1
		printf '%s' 200
		;;
	curl-fail)
		exit 28
		;;
	*)
		write_big
		;;
	esac
	;;
*)
	echo "fixture curl unexpected url" >&2
	exit 9
	;;
esac
EOF
chmod 755 "$bin/curl"
cat >"$bin/sleep" <<'EOF'
#!/bin/sh
printf '%s\n' "$1" >>"$FIX_SLEEP_LOG"
EOF
chmod 755 "$bin/sleep"

export PATH="$bin:$PATH"
export FIX_SLEEP_LOG="$sleeplog"
export FIX_LOG=$log
export FIX_COUNT=$count
export FIX_GOOD=$tmp/good.rb
export FIX_OLD=$tmp/old.rb
export FIX_BAD_URL=$tmp/bad-url.rb
export FIX_BAD_SHA=$tmp/bad-sha.rb
export FIX_NEWER=$tmp/newer.rb
export VERIFY_PUBLISHED_TAP_REMOTE=$tmp/no-such-tap

run() {
	name=$1
	mode=$2
	tag=$3
	want=$4
	needle=$5
	attempts=${6:-}
	pace=${7:-fast}
	rm -f "$log" "$count"
	: >"$sleeplog"
	export FIX_MODE=$mode
	set +e
	if [ "$pace" = real ]; then
		env -u VERIFY_PUBLISHED_SLEEP VERIFY_PUBLISHED_ATTEMPTS="$attempts" \
			GITHUB_TOKEN=super-secret GH_TOKEN=super-secret \
			HOMEBREW_TAP_TOKEN=tap-secret GITHUB_ENTERPRISE_TOKEN=super-secret \
			sh "$script" "$tag" >"$tmp/$name.out" 2>"$tmp/$name.err"
	elif [ -n "$attempts" ]; then
		VERIFY_PUBLISHED_ATTEMPTS=$attempts VERIFY_PUBLISHED_SLEEP=0 \
			GITHUB_TOKEN=super-secret GH_TOKEN=super-secret \
			HOMEBREW_TAP_TOKEN=tap-secret GITHUB_ENTERPRISE_TOKEN=super-secret \
			sh "$script" "$tag" >"$tmp/$name.out" 2>"$tmp/$name.err"
	else
		GITHUB_TOKEN=super-secret GH_TOKEN=super-secret \
			HOMEBREW_TAP_TOKEN=tap-secret GITHUB_ENTERPRISE_TOKEN=super-secret \
			sh "$script" "$tag" >"$tmp/$name.out" 2>"$tmp/$name.err"
	fi
	status=$?
	set -e
	if [ "$status" -ne "$want" ]; then
		echo "---- stdout ----" >&2
		cat "$tmp/$name.out" >&2
		echo "---- stderr ----" >&2
		cat "$tmp/$name.err" >&2
		fail "$name exited $status, want $want"
	fi
	if [ -n "$needle" ] && ! grep -F "$needle" "$tmp/$name.out" "$tmp/$name.err" >/dev/null; then
		echo "---- stdout ----" >&2
		cat "$tmp/$name.out" >&2
		echo "---- stderr ----" >&2
		cat "$tmp/$name.err" >&2
		fail "$name did not report: $needle"
	fi
	if grep -F 'super-secret' "$tmp/$name.out" "$tmp/$name.err" >/dev/null; then
		fail "$name printed a token"
	fi
	if [ -f "$log" ] && grep -F 'leak' "$log" >/dev/null; then
		fail "$name curl saw a token"
	fi
	if [ -f "$log" ] && grep -F 'super-secret' "$log" >/dev/null; then
		fail "$name put a token on the curl command line"
	fi
	if [ "$pace" != real ] && [ -s "$sleeplog" ]; then
		fail "$name slept unexpectedly: $(cat "$sleeplog")"
	fi
	echo "ok: $name"
}

grep -F 'VERIFY_PUBLISHED_ATTEMPTS:-7' "$script" >/dev/null || fail "attempt bound drifted"
grep -F 'max_wait_seconds=180' "$script" >/dev/null || fail "wait budget drifted"
grep -F 'one_wait_seconds=60' "$script" >/dev/null || fail "per-gap cap drifted"

run success pass v0.25.0 0 "PASS verify-published-release version=0.25.0"
grep -F -- '-q -sS -L --proto =https' "$log" >/dev/null || fail "success curl was not anonymous https"
grep -F 'Cache-Control: no-cache' "$log" >/dev/null || fail "cask request does not bypass cache"
grep -F 'https://api.github.com/repos/lu-zhengda/homebrew-tap/contents/Casks/updater.rb' "$log" >/dev/null || fail "cask url drifted"
grep -F 'https://github.com/lu-zhengda/updater/releases/download/v0.25.0/updater_0.25.0_darwin.tar.gz' "$log" >/dev/null || fail "tarball url drifted"
grep -F 'https://github.com/lu-zhengda/updater/releases/download/v0.25.0/Updater-0.25.0.dmg' "$log" >/dev/null || fail "dmg url drifted"
grep -F 'Authorization' "$log" >/dev/null && fail "curl was given an Authorization header"
cask_calls=$(grep -c 'Casks/updater.rb' "$log" || true)
[ "$cask_calls" -eq 1 ] || fail "success fetched the cask $cask_calls times"

run stale-cask bad-version v0.25.0 1 "cask version [0.24.9] != 0.25.0" 2
grep -F 'updater_0.25.0_darwin.tar.gz' "$log" >/dev/null && fail "stale cask still downloaded a tarball"
cask_calls=$(grep -c 'Casks/updater.rb' "$log" || true)
[ "$cask_calls" -eq 2 ] || fail "stale cask tried $cask_calls times, want 2"
grep -F 'FAIL verify-published-release after 2 attempts' "$tmp/stale-cask.err" >/dev/null || fail "stale cask did not exhaust retries"

run bad-url bad-url v0.25.0 1 "not-the-asset.tar.gz" 1
grep -F 'Updater-0.25.0.dmg' "$log" >/dev/null && fail "bad cask url still downloaded the dmg"

run bad-sha bad-sha v0.25.0 1 "cask sha256 [0000000000000000000000000000000000000000000000000000000000000000] != tarball sha256" 1
grep -F 'Updater-0.25.0.dmg' "$log" >/dev/null && fail "bad cask sha256 still downloaded the dmg"

run tarball-404 tarball-404 v0.25.0 1 "tarball HTTP 404" 1
grep -F 'Updater-0.25.0.dmg' "$log" >/dev/null && fail "failed tarball still downloaded the dmg"

run dmg-small dmg-small v0.25.0 1 "dmg HTTP 200 size 4, want > 1048576" 1
run dmg-exact dmg-exact v0.25.0 1 "dmg HTTP 200 size 1048576, want > 1048576" 1

run checksums-404 checksums-404 v0.25.0 1 "checksums HTTP 404" 1
run checksums-wrong checksums-wrong v0.25.0 1 "checksums.txt dmg sha256 [1111111111111111111111111111111111111111111111111111111111111111] != dmg sha256" 1
run checksums-missing checksums-missing v0.25.0 1 "checksums.txt dmg sha256 [missing] != dmg sha256" 1

run retry retry-version v0.25.0 0 "PASS verify-published-release version=0.25.0" 3
cask_calls=$(grep -c 'Casks/updater.rb' "$log" || true)
[ "$cask_calls" -eq 2 ] || fail "retry fetched the cask $cask_calls times, want 2"
grep -F 'retrying in 0s' "$tmp/retry.err" >/dev/null || fail "retry did not record the bounded wait"

run cask-404 cask-404 v0.25.0 1 "cask HTTP 404" 1
grep -F 'raw.githubusercontent.com' "$log" >/dev/null && fail "cask 404 used the raw fallback"
run curl-fail curl-fail v0.25.0 1 "tarball curl exit 28" 1

run fallback-ok cask-403-raw-ok v0.25.0 0 "PASS verify-published-release version=0.25.0"
grep -F 'https://raw.githubusercontent.com/lu-zhengda/homebrew-tap/main/Casks/updater.rb?nocache=' "$log" >/dev/null || fail "raw fallback url drifted"
grep -F 'cask contents API HTTP 403; raw fallback accepted' "$tmp/fallback-ok.err" >/dev/null || fail "raw fallback was not accepted"
grep -F 'x-ratelimit-remaining=0' "$tmp/fallback-ok.err" >/dev/null || fail "remaining header was not logged"
grep -F 'x-ratelimit-reset=4000000000' "$tmp/fallback-ok.err" >/dev/null || fail "reset header was not logged"
grep -F 'retry-after=12' "$tmp/fallback-ok.err" >/dev/null || fail "retry-after was not logged"
grep -F 'body={"message":"API rate limit exceeded"' "$tmp/fallback-ok.err" >/dev/null || fail "body snippet missing"
grep -F 'github_pat_' "$tmp/fallback-ok.err" >/dev/null && fail "fallback logged a token prefix"
grep -F 'authorization:' "$tmp/fallback-ok.err" >/dev/null && fail "fallback logged an authorization header"
grep -F 'set-cookie' "$tmp/fallback-ok.err" >/dev/null && fail "fallback logged a cookie"
grep -F 'retry-after=7' "$tmp/fallback-ok.err" >/dev/null && fail "fallback logged the redirect hop"
grep -F 'x-ratelimit-remaining=50' "$tmp/fallback-ok.err" >/dev/null && fail "fallback logged the redirect remaining"
grep -F 'x-ratelimit-reset=111' "$tmp/fallback-ok.err" >/dev/null && fail "fallback logged the redirect reset"
grep -F 'could not read tap history' "$tmp/fallback-ok.err" >/dev/null && fail "403 cloned the tap"
body=$(sed -n 's/.* body=//p' "$tmp/fallback-ok.err" | head -n 1)
[ "${#body}" -le 200 ] || fail "body snippet is ${#body} bytes"
api_calls=$(grep -c 'api.github.com/repos/lu-zhengda/homebrew-tap/contents/Casks/updater.rb' "$log" || true)
raw_calls=$(grep -c 'raw.githubusercontent.com/lu-zhengda/homebrew-tap/main/Casks/updater.rb' "$log" || true)
[ "$api_calls" -eq 1 ] || fail "fallback success called the contents API $api_calls times"
[ "$raw_calls" -eq 1 ] || fail "fallback success called raw $raw_calls times"
grep 'raw.githubusercontent.com' "$log" | grep -F -- '-q ' >/dev/null || fail "raw fallback was not anonymous curl"

run fallback-stale cask-403-raw-stale v0.25.0 1 "cask version [0.24.9] != 0.25.0" 1
grep -F 'updater_0.25.0_darwin.tar.gz' "$log" >/dev/null && fail "stale raw fallback downloaded a tarball"

run fallback-sha cask-403-raw-badsha v0.25.0 1 "cask sha256 [0000000000000000000000000000000000000000000000000000000000000000] != tarball sha256" 1
grep -F 'Updater-0.25.0.dmg' "$log" >/dev/null && fail "bad raw sha256 still downloaded the dmg"

run fallback-url cask-403-raw-badurl v0.25.0 1 "not-the-asset.tar.gz" 1
grep -F 'updater_0.25.0_darwin.tar.gz' "$log" >/dev/null && fail "bad raw url still downloaded the tarball"

run fallback-429 cask-429-raw-ok v0.25.0 0 "PASS verify-published-release version=0.25.0"
grep -F 'cask HTTP 429' "$tmp/fallback-429.err" >/dev/null || fail "429 was not logged"
grep -F 'raw fallback accepted' "$tmp/fallback-429.err" >/dev/null || fail "429 did not accept the raw fallback"

run rate-retry cask-403-both v0.25.0 1 "cask-raw HTTP 403" 2 real
printf '%s\n' 12 >"$tmp/want-sleep"
cmp -s "$sleeplog" "$tmp/want-sleep" || fail "retry-after sleep was [$(cat "$sleeplog")]"
grep -F 'raw fallback accepted' "$tmp/rate-retry.err" >/dev/null && fail "refused raw was accepted"

run rate-reset cask-403-reset v0.25.0 1 "x-ratelimit-reset=4000000000" 2 real
printf '%s\n' 60 >"$tmp/want-sleep"
cmp -s "$sleeplog" "$tmp/want-sleep" || fail "reset sleep was [$(cat "$sleeplog")]"
grep -F 'retry-after=' "$tmp/rate-reset.err" >/dev/null && fail "reset-only response logged retry-after"

run rate-budget cask-403-budget v0.25.0 1 "wait budget 180s exhausted" 7 real
printf '%s\n' 60 60 60 >"$tmp/want-sleep"
cmp -s "$sleeplog" "$tmp/want-sleep" || fail "budget sleeps were [$(cat "$sleeplog")]"

run rate-zero cask-403-zero v0.25.0 1 "retry-after=0" 2 real
printf '%s\n' 5 >"$tmp/want-sleep"
cmp -s "$sleeplog" "$tmp/want-sleep" || fail "zero retry-after sleep was [$(cat "$sleeplog")]"

run cask-404-wait cask-404 v0.25.0 1 "cask HTTP 404" 3 real
printf '%s\n' 5 10 >"$tmp/want-sleep"
cmp -s "$sleeplog" "$tmp/want-sleep" || fail "404 backoff was [$(cat "$sleeplog")]"
grep -F 'raw.githubusercontent.com' "$log" >/dev/null && fail "404 backoff used the raw fallback"

init_tap() {
	repo=$1
	rm -rf "$repo"
	mkdir -p "$repo/Casks"
	git -C "$repo" init -b main >/dev/null
	git -C "$repo" config user.email test@example.com
	git -C "$repo" config user.name test
	git -C "$repo" config commit.gpgsign false
}

init_tap "$tmp/tap-history"
cp "$tmp/good.rb" "$tmp/tap-history/Casks/updater.rb"
git -C "$tmp/tap-history" add Casks/updater.rb
git -C "$tmp/tap-history" commit -m "0.25.0" >/dev/null
cp "$tmp/newer.rb" "$tmp/tap-history/Casks/updater.rb"
git -C "$tmp/tap-history" add Casks/updater.rb
git -C "$tmp/tap-history" commit -m "0.27.0" >/dev/null

init_tap "$tmp/tap-missing"
cp "$tmp/newer.rb" "$tmp/tap-missing/Casks/updater.rb"
git -C "$tmp/tap-missing" add Casks/updater.rb
git -C "$tmp/tap-missing" commit -m "0.27.0" >/dev/null

VERIFY_PUBLISHED_TAP_REMOTE=$tmp/tap-history \
	run moved-on moved-on v0.25.0 0 "PASS verify-published-release version=0.25.0" 1
cask_calls=$(grep -c 'Casks/updater.rb' "$log" || true)
[ "$cask_calls" -eq 1 ] || fail "moved-on fetched the live cask $cask_calls times, want 1"
grep -F 'updater_0.25.0_darwin.tar.gz' "$log" >/dev/null || fail "moved-on skipped the historical tarball"

VERIFY_PUBLISHED_TAP_REMOTE=$tmp/tap-missing \
	run history-missing moved-on v0.25.0 1 "tap history has no updater cask at 0.25.0" 2
cask_calls=$(grep -c 'Casks/updater.rb' "$log" || true)
[ "$cask_calls" -eq 1 ] || fail "history-missing retried the live cask $cask_calls times"
grep -F 'updater_0.25.0_darwin.tar.gz' "$log" >/dev/null && fail "history-missing downloaded a tarball" || true

run bad-attempts pass v0.25.0 2 "VERIFY_PUBLISHED_ATTEMPTS must be 1-7" 8
[ ! -f "$log" ] || fail "rejected attempt bound still ran curl"

run bad-tag pass v1.2 2 "tag must look like vX.Y.Z"
[ ! -f "$log" ] || fail "rejected tag still ran curl"

run bare-tag pass 0.25.0 2 "tag must look like vX.Y.Z"
[ ! -f "$log" ] || fail "bare version still ran curl"

VERIFY_PUBLISHED_SLEEP=11 \
	GITHUB_TOKEN=super-secret \
	sh "$script" v0.25.0 >"$tmp/sleep.out" 2>"$tmp/sleep.err" && fail "sleep 11 was accepted"
grep -F 'VERIFY_PUBLISHED_SLEEP must be 0' "$tmp/sleep.err" >/dev/null || fail "sleep bound message missing"
grep -F 'super-secret' "$tmp/sleep.out" "$tmp/sleep.err" >/dev/null && fail "sleep rejection printed a token"

echo "verify-published-release tests ok"
