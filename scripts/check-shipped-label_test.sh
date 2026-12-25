#!/bin/bash
set -eu
script=$(dirname "$0")/check-shipped-label.sh

check() {
	local expected=$1 labels=$2 status=0 output
	shift 2
	output=$(printf '%s\0' "$@" | PR_LABELS="$labels" bash "$script") || status=$?
	if [[ $status != "$expected" || ($status != 0 && $output != *'::error::'* ) ]]; then
		echo "FAIL: labels [$labels], paths [$*], exit $status: $output" >&2
		exit 1
	fi
}

check 0 '' docs/lessons.md AGENTS.md cmd/updater/README.md
check 0 '' .github/workflows/ci.yml .github/workflows/release-publish.yml
check 0 '' scripts/pr-standard.sh internal/tools/commentcheck/main.go
check 0 '' internal/app/app_test.go ui/Tests/PanelTests.swift scripts/mkdmg_test.sh
check 1 '' README.md cmd/updater/main.go
check 1 bug ui/Sources/Panel/View.swift
check 1 semver:other internal/app/app.go
check 1 semver:minor,bug,semver:major packaging/Info.plist
check 1 'semver:minor, semver:patch' cmd/updater/main.go
check 0 bug,semver:patch cmd/updater/main.go
check 0 semver:minor ui/Sources/Panel/View.swift
check 0 semver:major go.mod
for path in .goreleaser.yaml scripts/build-panel.sh scripts/mkdmg.sh ui/Package.swift; do
	check 1 '' "$path"
done
echo "shipped label tests passed"
