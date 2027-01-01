#!/bin/bash
set -euo pipefail

case "$SHIPPED:$UPDATE_TYPE" in
false:*) label= ;;
true:version-update:semver-major) label=semver:minor ;;
true:version-update:semver-minor|true:version-update:semver-patch) label=semver:patch ;;
*) echo "::error::Missing or unsupported Dependabot update type" >&2; exit 1 ;;
esac

number=${PR_NUMBER:-$(jq -er '.number' "$GITHUB_EVENT_PATH")}
endpoint="repos/$GITHUB_REPOSITORY/issues/$number/labels"
live_labels() {
	gh api "$endpoint" --paginate --slurp | jq -c 'add'
}

case "$1" in
apply)
	if [[ -n $label ]]; then
		gh api "$endpoint" -X POST -f "labels[]=$label" --silent
	fi
	labels=$(live_labels)
	for old in semver:patch semver:minor semver:major; do
		if [[ $old != "$label" ]] && jq -e --arg old "$old" 'any(.name == $old)' <<< "$labels" >/dev/null; then
			gh api "$endpoint/$old" -X DELETE --silent
		fi
	done
	;;
verify)
	# The opening event predates the write. Token-generated labels need not retrigger CI.
	# The workflow job timeout bounds this wait, including any runner queue delay.
	while true; do
		labels=$(live_labels)
		if jq -e --arg label "$label" '[.[].name | select(. == "semver:patch" or . == "semver:minor" or . == "semver:major")] == (if $label == "" then [] else [$label] end)' <<< "$labels" >/dev/null; then
			exit 0
		fi
		echo "Waiting for ${label:-no release label} on Dependabot PR #$number" >&2
		sleep 15
	done
	;;
*) exit 2 ;;
esac
