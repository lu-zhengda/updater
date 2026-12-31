#!/bin/sh
# Fail on added or changed Go lines that call fmt.Errorf("%s", ...) or
# fmt.Errorf(`%s`, ...), where errors.New(...) should be used instead.
# BASE_SHA overrides the base revision (default: merge base with origin/main).
set -eu

cd -P -- "$(dirname "$0")/.."

zero=0000000000000000000000000000000000000000
base=${BASE_SHA:-}
if [ -z "$base" ] || [ "$base" = "$zero" ]; then
	if ! base=$(git merge-base HEAD origin/main 2>/dev/null); then
		echo "check-errorf-percent-s: no merge base with origin/main; fetch it or set BASE_SHA" >&2
		exit 2
	fi
fi

exec go run ./internal/tools/errorfcheck -base "$base"
