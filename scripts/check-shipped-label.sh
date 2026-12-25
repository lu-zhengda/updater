#!/bin/bash
# Read NUL-delimited paths from git diff --no-renames so moves out count too.
set -eu

while IFS= read -r -d '' path; do
	case $path in
	*.md | *_test.go | internal/tools/* | */testdata/*) continue ;;
	cmd/* | internal/* | ui/Sources/* | ui/Package.* | go.mod | go.sum | packaging/* | \
	.goreleaser.yaml | Makefile | scripts/build-panel.sh | scripts/mkapp.sh | \
	scripts/mkdmg.sh | scripts/notarize-app.sh | scripts/completions.sh) ;;
	*) continue ;;
	esac

	# Use the same comma-separated labels as plan-release-tag.sh.
	count=$(printf '%s' "${PR_LABELS:-}" | awk -v RS=, '
		/^[[:space:]]*semver:(patch|minor|major)[[:space:]]*$/ { n++ }
		END { print n+0 }
	')
	if [ "$count" -ne 1 ]; then
		echo "::error::Shipped app changes require exactly one of semver:patch, semver:minor, or semver:major before merge (found $count)."
		exit 1
	fi
	exit 0
done
