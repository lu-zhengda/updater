#!/bin/sh
# Proves verify-release.sh installs the previous cask, upgrades, uninstalls,
# and installs the published cask, and fails closed when the upgrade or the
# menu bar launch does not stick. Brew, codesign, and spctl are fixtures.
# shellcheck shell=sh
set -eu

root=$(cd -- "$(dirname "$0")/.." && pwd)
script=$root/scripts/verify-release.sh

fail() {
	echo "FAIL: $*" >&2
	exit 1
}

tmp=
cleanup() {
	if [ -n "$tmp" ]; then
		rm -rf "$tmp"
	fi
}
trap cleanup EXIT

new_case() {
	if [ -n "$tmp" ]; then
		rm -rf "$tmp"
	fi
	tmp=$(mktemp -d)
	appdir=$tmp/Applications
	prefix=$tmp/prefix
	tap=$tmp/tap
	bin=$tmp/bin
	log=$tmp/brew.log
	ghlog=$tmp/gh.log
	mkdir -p "$appdir" "$prefix/bin" "$bin" "$tap/Casks"
	cat >"$bin/sw_vers" <<'EOF'
#!/bin/sh
echo 26.2
EOF
	cat >"$bin/codesign" <<'EOF'
#!/bin/sh
exit 0
EOF
	cat >"$bin/spctl" <<'EOF'
#!/bin/sh
echo "accepted" >&2
echo "source=Notarized Developer ID" >&2
exit 0
EOF
	cat >"$bin/xcrun" <<'EOF'
#!/bin/sh
if [ "${1:-}" = "stapler" ] && [ "${2:-}" = "validate" ]; then
	exit 0
fi
exit 1
EOF
	cat >"$bin/gh" <<'EOF'
#!/bin/sh
printf '%s\n' "$*" >>"$VERIFY_GH_LOG"
if printf '%s' "$*" | grep -F 'super-secret' >/dev/null; then
	echo leak >>"$VERIFY_GH_LOG"
	exit 9
fi
cat <<'JSON'
[{"tagName":"v0.27.0","isDraft":false,"isPrerelease":false},{"tagName":"v0.26.7","isDraft":false,"isPrerelease":false},{"tagName":"v0.9.0-rc.1","isDraft":false,"isPrerelease":true}]
JSON
EOF
	cat >"$bin/brew" <<'EOF'
#!/bin/sh
set -eu
printf '%s\n' "$*" >>"$VERIFY_BREW_LOG"
case ${1:-} in
tap | trust)
	exit 0
	;;
--repo)
	printf '%s\n' "$VERIFY_TAP"
	;;
--prefix)
	printf '%s\n' "$VERIFY_PREFIX"
	;;
list)
	if [ -f "$VERIFY_STATE" ]; then
		cat "$VERIFY_STATE"
		exit 0
	fi
	exit 1
	;;
info)
	ver=$(awk -F '"' '$1 ~ /^[[:space:]]*version / { print $2; exit }' "$VERIFY_TAP/Casks/updater.rb")
	printf '%s\n' "{\"casks\":[{\"version\":\"$ver\"}]}"
	;;
install | upgrade)
	if [ "${1:-}" = "upgrade" ] && [ "${VERIFY_UPGRADE_KEEPS:-}" = 1 ]; then
		exit 0
	fi
	ver=$(awk -F '"' '$1 ~ /^[[:space:]]*version / { print $2; exit }' "$VERIFY_TAP/Casks/updater.rb")
	app=$VERIFY_APPDIR/Updater.app
	mkdir -p "$app/Contents/MacOS"
	cat >"$app/Contents/Info.plist" <<PLIST
<?xml version="1.0" encoding="UTF-8"?>
<plist version="1.0"><dict><key>CFBundleShortVersionString</key><string>$ver</string></dict></plist>
PLIST
	printf '%s\n' "$ver" >"$app/Contents/MacOS/cli-version"
	cat >"$app/Contents/MacOS/updater" <<'BIN'
#!/bin/sh
target=$0
while [ -L "$target" ]; do
	link=$(readlink "$target")
	case $link in
	/*) target=$link ;;
	*) target=$(dirname "$target")/$link ;;
	esac
done
dir=$(CDPATH= cd -- "$(dirname "$target")" && pwd)
ver=$(cat "$dir/cli-version")
if [ "${1:-}" = "--version" ]; then
	printf 'updater version %s\n' "$ver"
	exit 0
fi
if [ "${1:-}" = "menubar" ] && [ "${2:-}" = "run" ]; then
	if [ "${VERIFY_LAUNCH_DIES:-}" = 1 ]; then
		echo "menu bar failed" >&2
		exit 1
	fi
	sleep 30
	exit 0
fi
echo "unexpected args" >&2
exit 9
BIN
	chmod 755 "$app/Contents/MacOS/updater"
	ln -sfn "$app/Contents/MacOS/updater" "$VERIFY_PREFIX/bin/updater"
	printf '%s\n' "updater $ver" >"$VERIFY_STATE"
	;;
uninstall)
	rm -rf "$VERIFY_APPDIR/Updater.app" "$VERIFY_PREFIX/bin/updater" "$VERIFY_STATE"
	;;
*)
	echo "fixture brew unexpected: $*" >&2
	exit 9
	;;
esac
EOF
	chmod 755 "$bin/sw_vers" "$bin/codesign" "$bin/spctl" "$bin/xcrun" "$bin/gh" "$bin/brew"
	git -C "$tap" init -b main >/dev/null
	git -C "$tap" config user.email test@example.com
	git -C "$tap" config user.name test
	git -C "$tap" config commit.gpgsign false
	write_cask 0.26.0
	git -C "$tap" add Casks/updater.rb
	git -C "$tap" commit -m "older" >/dev/null
	write_cask 0.26.7
	git -C "$tap" add Casks/updater.rb
	git -C "$tap" commit -m "old" >/dev/null
	write_cask 0.27.0
	git -C "$tap" add Casks/updater.rb
	git -C "$tap" commit -m "new" >/dev/null
}

write_cask() {
	cat >"$tap/Casks/updater.rb" <<EOF
cask "updater" do
  version "$1"
  url "https://github.com/lu-zhengda/updater/releases/download/v#{version}/updater_#{version}_darwin.tar.gz"
end
EOF
}

run_case() {
	name=$1
	shift
	rm -f "$log" "$ghlog"
	export PATH="$bin:/usr/bin:/bin"
	export VERIFY_BREW_LOG=$log
	export VERIFY_GH_LOG=$ghlog
	export VERIFY_TAP=$tap
	export VERIFY_PREFIX=$prefix
	export VERIFY_APPDIR=$appdir
	export VERIFY_STATE=$tmp/state
	export VERIFY_RELEASE_APPDIR=$appdir
	export VERIFY_RELEASE_ATTEMPTS=1
	export VERIFY_RELEASE_SLEEP=0
	export GH_TOKEN=super-secret
	set +e
	sh "$script" "$@" >"$tmp/$name.out" 2>"$tmp/$name.err"
	status=$?
	set -e
	unset GH_TOKEN
}

expect() {
	name=$1
	want=$2
	needle=$3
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
	echo "ok: $name"
}

new_case

run_case success --install-cask --previous 0.26.7 0.27.0
expect success 0 "PASS brew upgrade updater 0.26.7 -> 0.27.0"
grep -F 'PASS brew install updater 0.26.7' "$tmp/success.out" >/dev/null || fail "success skipped the old install"
grep -F 'PASS brew uninstall updater' "$tmp/success.out" >/dev/null || fail "success skipped uninstall"
grep -F 'PASS brew install updater 0.27.0' "$tmp/success.out" >/dev/null || fail "success skipped the fresh install"
launches=$(grep -c 'PASS updater 0.27.0 menu bar stays running' "$tmp/success.out")
[ "$launches" -eq 2 ] || fail "success launched $launches times, want 2"
grep -F 'install --cask --appdir=' "$log" >/dev/null || fail "success did not pass appdir"
[ "$(grep -c '^upgrade --cask lu-zhengda/tap/updater$' "$log")" -eq 1 ] || fail "success upgrade count drifted"
[ ! -e "$appdir/Updater.app" ] || fail "success left the app installed"
[ "$(git -C "$tap" rev-parse --abbrev-ref HEAD)" = main ] || fail "success left the tap detached"
[ ! -s "$ghlog" ] || fail "explicit versions still called gh"
grep -F 'VERIFY_RELEASE_ATTEMPTS:-7' "$script" >/dev/null || fail "attempt bound drifted"
grep -F 'VERIFY_RELEASE_SLEEP:-10' "$script" >/dev/null || fail "sleep bound drifted"

new_case
shallow=$tmp/shallow
git clone --quiet --depth 1 "file://$tap" "$shallow"
[ "$(git -C "$shallow" rev-parse --is-shallow-repository)" = true ] || fail "fixture clone was not shallow"
git -C "$shallow" config user.email test@example.com
git -C "$shallow" config user.name test
tap=$shallow
run_case shallow --install-cask --previous 0.26.7 0.27.0
expect shallow 0 "PASS brew upgrade updater 0.26.7 -> 0.27.0"
[ "$(git -C "$shallow" rev-parse --is-shallow-repository)" = false ] || fail "shallow tap stayed shallow"

new_case
export VERIFY_UPGRADE_KEEPS=1
run_case upgrade-keeps --install-cask --previous 0.26.7 0.27.0
unset VERIFY_UPGRADE_KEEPS
expect upgrade-keeps 1 "brew list [updater 0.26.7] != updater 0.27.0"

new_case
export VERIFY_LAUNCH_DIES=1
run_case launch-dies --install-cask --previous 0.26.7 0.27.0
unset VERIFY_LAUNCH_DIES
expect launch-dies 1 "updater menubar run did not stay running"
grep -F 'menu bar failed' "$tmp/launch-dies.err" >/dev/null || fail "launch-dies hid the menu bar output"

new_case
mkdir -p "$appdir/Updater.app"
run_case dirty --install-cask --previous 0.26.7 0.27.0
expect dirty 1 "A clean runner with no existing Updater installation is required."
grep -F 'install --cask' "$log" >/dev/null && fail "dirty runner still installed" || true

new_case
run_case missing-history --install-cask --previous 0.1.0 0.27.0
expect missing-history 1 "tap history has no updater cask at 0.1.0"

new_case
run_case auto --install-cask
expect auto 0 "PASS brew upgrade updater 0.26.7 -> 0.27.0"
grep -F 'release list --repo lu-zhengda/updater' "$ghlog" >/dev/null || fail "auto did not list releases"
grep -F leak "$ghlog" >/dev/null && fail "gh saw a token" || true

new_case
run_case keep-previous --install-cask --previous 0.26.0
expect keep-previous 0 "PASS brew upgrade updater 0.26.0 -> 0.27.0"
grep -F 'PASS brew install updater 0.26.0' "$tmp/keep-previous.out" >/dev/null || fail "keep-previous did not install 0.26.0"
grep -F 'PASS brew upgrade updater 0.26.7 -> 0.27.0' "$tmp/keep-previous.out" >/dev/null && fail "keep-previous replaced --previous" || true
grep -F 'release list --repo lu-zhengda/updater' "$ghlog" >/dev/null || fail "keep-previous did not resolve the target"
grep -F leak "$ghlog" >/dev/null && fail "gh saw a token" || true

new_case
write_cask 0.28.0
git -C "$tap" add Casks/updater.rb
git -C "$tap" commit -m "newer" >/dev/null
run_case older-than-tap --install-cask --previous 0.26.7 0.27.0
expect older-than-tap 0 "PASS brew upgrade updater 0.26.7 -> 0.27.0"
grep -F 'PASS brew install updater 0.27.0' "$tmp/older-than-tap.out" >/dev/null || fail "older-than-tap skipped the requested install"
grep -F 'PASS brew install updater 0.28.0' "$tmp/older-than-tap.out" >/dev/null && fail "older-than-tap installed the live cask" || true
grep -F 'tap cask is not' "$tmp/older-than-tap.err" >/dev/null && fail "older-than-tap waited for the live cask" || true
[ "$(git -C "$tap" rev-parse --abbrev-ref HEAD)" = main ] || fail "older-than-tap left the tap detached"
got=$(awk -F '"' '$1 ~ /^[[:space:]]*version / { print $2; exit }' "$tap/Casks/updater.rb")
[ "$got" = "0.28.0" ] || fail "older-than-tap left the tap at ${got:-missing}"

new_case
write_cask 0.28.0
git -C "$tap" add Casks/updater.rb
git -C "$tap" commit -m "newer" >/dev/null
older_shallow=$tmp/older-shallow
git clone --quiet --depth 1 "file://$tap" "$older_shallow"
git -C "$older_shallow" config user.email test@example.com
git -C "$older_shallow" config user.name test
tap=$older_shallow
run_case older-shallow --install-cask --previous 0.26.7 0.27.0
expect older-shallow 0 "PASS brew upgrade updater 0.26.7 -> 0.27.0"
[ "$(git -C "$older_shallow" rev-parse --is-shallow-repository)" = false ] || fail "older-shallow stayed shallow"
[ "$(git -C "$older_shallow" rev-parse --abbrev-ref HEAD)" = main ] || fail "older-shallow left the tap detached"
got=$(awk -F '"' '$1 ~ /^[[:space:]]*version / { print $2; exit }' "$older_shallow/Casks/updater.rb")
[ "$got" = "0.28.0" ] || fail "older-shallow left the tap at ${got:-missing}"

new_case
run_case missing-target --install-cask --previous 0.1.0 0.25.0
expect missing-target 1 "tap history has no updater cask at 0.25.0"
grep -F 'tap cask is not' "$tmp/missing-target.err" >/dev/null && fail "missing-target waited for the live cask" || true
grep -F 'install --cask' "$log" >/dev/null && fail "missing-target still installed" || true

new_case
run_case same --install-cask --previous 0.27.0 0.27.0
expect same 1 "previous 0.27.0 is not older than 0.27.0"
[ ! -s "$log" ] || fail "same version still ran brew"

run_case usage
expect usage 2 "usage: verify-release.sh --install-cask"

VERIFY_RELEASE_ATTEMPTS=8 sh "$script" --install-cask 0.27.0 >"$tmp/attempts.out" 2>"$tmp/attempts.err" && fail "attempts 8 was accepted"
grep -F 'VERIFY_RELEASE_ATTEMPTS must be 1-7' "$tmp/attempts.err" >/dev/null || fail "attempt bound message missing"

echo "verify-release tests ok"
