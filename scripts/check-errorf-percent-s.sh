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

status=0

if ! git diff --unified=0 --no-color "$base" -- '*.go' | awk '
	/^\+\+\+ b\// {
		file = substr($0, 7)
		next
	}
	/^@@ / {
		split($3, a, /[+,]/)
		line = a[2] + 0
		next
	}
	/^\+/ && !/^\+\+\+/ {
		code = substr($0, 2)
		if (code !~ /^[[:space:]]*\/\//) {
			sub(/[[:space:]]\/\/.*$/, "", code)
			if (code ~ /fmt\.Errorf\([[:space:]]*("%s"|`%s`)[[:space:]]*,/) {
				printf "%s:%d: use errors.New instead of fmt.Errorf(\"%%s\", ...)\n", file, line > "/dev/stderr"
				found = 1
			}
		}
		line++
	}
	END { exit found ? 1 : 0 }
'; then
	status=1
fi

untracked=$(git ls-files --others --exclude-standard -- '*.go')
if [ -n "$untracked" ]; then
	printf '%s\n' "$untracked" | while IFS= read -r file; do
		if ! awk -v file="$file" '
			{
				code = $0
				if (code !~ /^[[:space:]]*\/\//) {
					sub(/[[:space:]]\/\/.*$/, "", code)
					if (code ~ /fmt\.Errorf\([[:space:]]*("%s"|`%s`)[[:space:]]*,/) {
						printf "%s:%d: use errors.New instead of fmt.Errorf(\"%%s\", ...)\n", file, NR > "/dev/stderr"
						found = 1
					}
				}
			}
			END { exit found ? 1 : 0 }
		' "$file"; then
			exit 1
		fi
	done || status=1
fi

exit "$status"
