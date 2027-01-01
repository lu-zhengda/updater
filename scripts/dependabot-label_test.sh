#!/bin/bash
set -euo pipefail

dir=$(mktemp -d)
trap 'rm -rf "$dir"' EXIT
export GITHUB_EVENT_PATH="$dir/event" GITHUB_REPOSITORY=example/repo LABELS="$dir/labels"
export PATH="$dir:$PATH"
cat > "$dir/gh" <<'MOCK'
#!/bin/bash
set -eu
[[ $1 == api && $2 == repos/example/repo/issues/42/labels* ]]
case "$4" in
POST) jq --arg name "${6#labels[]=}" '. + [{name:$name}] | unique_by(.name)' "$LABELS" > "$LABELS.tmp" ;;
DELETE) jq --arg name "${2##*/}" 'map(select(.name != $name))' "$LABELS" > "$LABELS.tmp" ;;
--slurp) jq -s . "$LABELS"; exit ;;
*) exit 1 ;;
esac
mv "$LABELS.tmp" "$LABELS"
MOCK
chmod +x "$dir/gh"

check() {
	local ecosystem=$1 kind=$2 bump=$3 expected=$4
	export UPDATE_TYPE="version-update:semver-$bump"
	jq -n --arg title "$kind $ecosystem bump" '{number:42,pull_request:{title:$title,labels:[]}}' > "$GITHUB_EVENT_PATH"
	echo '[{"name":"dependencies"},{"name":"semver:major"}]' > "$LABELS"
	bash scripts/dependabot-label.sh apply
	bash scripts/dependabot-label.sh apply
	jq -e --arg expected "$expected" 'map(.name) | sort == ["dependencies",$expected]' "$LABELS" >/dev/null
	bash scripts/dependabot-label.sh verify
	echo "PASS $kind $ecosystem $bump -> $expected"
}

check github-actions routine minor semver:patch
check github-actions routine major semver:minor
check gomod security patch semver:patch
check gomod routine major semver:minor
check npm security minor semver:patch
