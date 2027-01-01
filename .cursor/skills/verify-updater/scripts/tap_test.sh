#!/bin/sh
# Sourced only in the --self-test subshell. Uses real git repositories and a
# stand-in for brew --repository.
work=$tmp/tap-work
evidence=$tmp/test.log
version=2.0.0
mkdir -p "$work" || exit 1
brew() {
	[ "$*" = "--repository lu-zhengda/tap" ] || return 1
	printf '%s\n' "$clone"
}
fixture_git() { git -c user.name=test -c user.email=test@example.invalid -c commit.gpgsign=false "$@"; }
publish() {
	mkdir -p "$1/Casks" || return 1
	printf 'cask "updater" do\n  version "%s"\nend\n' "$2" >"$1/Casks/updater.rb" &&
		fixture_git -C "$1" add Casks && fixture_git -C "$1" commit -qm "$2"
}
cask() { sed -n 's/^  version "\(.*\)"$/\1/p' "$clone/Casks/updater.rb"; }
origin=$tmp/tap-origin
git init -q "$origin" && publish "$origin" 1.0.0 || exit 1
for name in behind offline local-work; do
	git clone -q "$origin" "$tmp/tap-$name" || exit 1
done

# The release has not reached the tap's origin yet.
clone=$tmp/tap-behind
if refresh_tap 2>"$work/log"; then exit 1; fi
grep -q "tap is behind the release" "$work/log" || exit 1

publish "$origin" 2.0.0 || exit 1
refresh_tap 2>"$work/log" || exit 1
[ "$(cask)" = 2.0.0 ] || exit 1

# An unreachable origin fails an old tap and accepts a current one.
git -C "$clone" remote set-url origin "$tmp/missing" || exit 1
refresh_tap 2>"$work/log" || exit 1
clone=$tmp/tap-offline
git -C "$clone" remote set-url origin "$tmp/missing" || exit 1
if refresh_tap 2>"$work/log"; then exit 1; fi
grep -q "tap is behind the release" "$work/log" || exit 1
[ "$(cask)" = 1.0.0 ] || exit 1

# Local commits stop the fast-forward and stay in place.
clone=$tmp/tap-local-work
publish "$clone" 1.5.0 || exit 1
head=$(git -C "$clone" rev-parse HEAD)
if refresh_tap 2>"$work/log"; then exit 1; fi
[ "$(git -C "$clone" rev-parse HEAD)" = "$head" ] || exit 1

clone=$tmp/not-tapped
if refresh_tap 2>"$work/log"; then exit 1; fi
grep -q "not checked out" "$work/log" || exit 1
