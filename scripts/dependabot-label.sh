#!/bin/bash
set -euo pipefail

case "$UPDATE_TYPE" in
version-update:semver-major) label=semver:minor ;;
version-update:semver-minor|version-update:semver-patch) label=semver:patch ;;
*) echo "::error::Missing or unsupported Dependabot update type" >&2; exit 1 ;;
esac

number=$(jq -er '.number' "$GITHUB_EVENT_PATH")
endpoint="repos/$GITHUB_REPOSITORY/issues/$number/labels"
live_labels() {
	gh api "$endpoint" --paginate --slurp | jq -c 'add'
}

case "$1" in
apply)
	gh api "$endpoint" -X POST -f "labels[]=$label" --silent
	labels=$(live_labels)
	for old in semver:patch semver:minor semver:major; do
		if [[ $old != "$label" ]] && jq -e --arg old "$old" 'any(.name == $old)' <<< "$labels" >/dev/null; then
			gh api "$endpoint/$old" -X DELETE --silent
		fi
	done
	;;
verify)
	# The opening event predates the write. Token-generated labels need not retrigger CI.
	for _ in {1..30}; do
		labels=$(live_labels)
		if jq -e --arg label "$label" '[.[].name | select(. == "semver:patch" or . == "semver:minor" or . == "semver:major")] == [$label]' <<< "$labels" >/dev/null; then
			exit 0
		fi
		sleep 3
	done
	echo "::error::Expected exactly $label on Dependabot PR #$number" >&2
	exit 1
	;;
*) exit 2 ;;
esac
