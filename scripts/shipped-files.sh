#!/bin/bash
# Consume all NUL-delimited paths so upstream file producers can finish.
set -eu
shipped=false
while IFS= read -r -d '' path; do
	case $path in
	*.md | *_test.go | internal/tools/* | */testdata/*) continue ;;
	cmd/* | internal/* | ui/Sources/* | ui/Package.* | go.mod | go.sum | packaging/* | \
	.goreleaser.yaml | Makefile | scripts/build-panel.sh | scripts/mkapp.sh | \
	scripts/mkdmg.sh | scripts/notarize-app.sh | scripts/completions.sh) ;;
	*) continue ;;
	esac

	shipped=true
done
echo "$shipped"
