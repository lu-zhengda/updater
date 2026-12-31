#!/bin/sh
# Run the CI Lint step locally: same golangci-lint version, same .golangci.yml,
# same --new-from-rev gate. The version is read from .github/workflows/ci.yml.
# BASE_SHA overrides the base revision (default: merge base with origin/main).
set -eu

cd -P -- "$(dirname "$0")/.."
workflow=.github/workflows/ci.yml

version=$(awk '
	/uses: golangci\/golangci-lint-action@/ { found = 1; next }
	found && $1 == "version:" { print $2; exit }
	found && /- (name|uses):/ { exit }
' "$workflow")
case "$version" in
v[0-9]*.[0-9]*.[0-9]*) ;;
*)
	echo "lint: no golangci-lint version found in $workflow" >&2
	exit 2
	;;
esac

base=${BASE_SHA:-}
if [ -z "$base" ]; then
	if ! base=$(git merge-base HEAD origin/main 2>/dev/null); then
		echo "lint: no merge base with origin/main; fetch it or set BASE_SHA" >&2
		exit 2
	fi
fi

bin_dir="${XDG_CACHE_HOME:-$HOME/.cache}/updater-golangci-lint/$version"
bin="$bin_dir/golangci-lint"
if [ ! -x "$bin" ]; then
	echo "lint: installing golangci-lint $version to $bin_dir" >&2
	GOBIN="$bin_dir" GOFLAGS= go install "github.com/golangci/golangci-lint/v2/cmd/golangci-lint@$version"
fi

echo "lint: golangci-lint $version --new-from-rev=$base" >&2
CGO_ENABLED=1 "$bin" run --new-from-rev="$base"
BASE_SHA="$base" sh scripts/check-errorf-percent-s.sh
