#!/bin/bash
# Read NUL-delimited paths from git diff --no-renames so moves out count too.
set -eu

labels=$(sh "$(dirname "$0")/semver-labels.sh")
case $labels in
*,*) echo "::error::Multiple semver labels. Keep exactly one of semver:patch, semver:minor, or semver:major."; exit 1 ;;
?*) exit 0 ;;
esac

shipped=$(bash "$(dirname "$0")/shipped-files.sh")
if [[ $shipped == true ]]; then
	echo "::error::Shipped app changes require exactly one of semver:patch, semver:minor, or semver:major before merge."
	exit 1
fi
