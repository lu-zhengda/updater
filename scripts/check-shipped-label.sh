#!/bin/bash
# Read NUL-delimited paths from git diff --no-renames so moves out count too.
set -eu

labels=$(sh "$(dirname "$0")/semver-labels.sh")
case $labels in
*,*) echo "::error::Multiple semver labels. Keep exactly one of semver:patch, semver:minor, or semver:major."; exit 1 ;;
?*) exit 0 ;;
esac

while IFS= read -r -d '' path; do
	case $path in
	*.md | *_test.go | internal/tools/* | */testdata/*) continue ;;
	cmd/* | internal/* | ui/Sources/* | ui/Package.* | go.mod | go.sum | packaging/* | \
	.goreleaser.yaml | Makefile | scripts/build-panel.sh | scripts/mkapp.sh | \
	scripts/mkdmg.sh | scripts/notarize-app.sh | scripts/completions.sh) ;;
	*) continue ;;
	esac

	echo "::error::Shipped app changes require exactly one of semver:patch, semver:minor, or semver:major before merge."
	exit 1
done
