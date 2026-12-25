#!/bin/sh
# Filter whole names before joining for plan-release-tag.sh. Labels can contain commas.
set -eu
jq -er '[.pull_request.labels[].name |
  select(. == "semver:patch" or . == "semver:minor" or . == "semver:major")] |
  join(",")' "$GITHUB_EVENT_PATH"
