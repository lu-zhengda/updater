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
	shift 4
	export SHIPPED UPDATE_TYPE
	SHIPPED=$(printf '%s\0' "$@" | bash scripts/shipped-files.sh)
	UPDATE_TYPE=
	if [[ $SHIPPED == true ]]; then
		UPDATE_TYPE="version-update:semver-$bump"
	fi
	jq -n --arg title "$kind $ecosystem bump" '{number:42,pull_request:{title:$title,labels:[]}}' > "$GITHUB_EVENT_PATH"
	echo '[{"name":"dependencies"}]' > "$LABELS"
	if [[ $kind == security ]]; then
		echo '[{"name":"dependencies"},{"name":"semver:major"}]' > "$LABELS"
	fi
	bash scripts/dependabot-label.sh apply
	bash scripts/dependabot-label.sh apply
	jq -e --arg expected "$expected" 'map(.name) | sort == (["dependencies",$expected] | map(select(length > 0)))' "$LABELS" >/dev/null
	bash scripts/dependabot-label.sh verify
	jq -n --slurpfile labels "$LABELS" '{number:42,pull_request:{labels:$labels[0]}}' > "$GITHUB_EVENT_PATH"
	printf '%s\0' "$@" | bash scripts/check-shipped-label.sh
	echo "PASS $kind $ecosystem $bump -> ${expected:-no release label}"
}

check github-actions routine minor '' .github/workflows/ci.yml
check github-actions security major '' .github/workflows/release.yml
check gomod security patch semver:patch go.mod go.sum
check gomod routine minor semver:patch go.mod go.sum
check gomod routine major semver:minor go.mod
check swift security major semver:minor ui/Package.resolved
check swift routine minor semver:patch ui/Package.swift
check mixed routine patch semver:patch .github/workflows/ci.yml go.sum

# A queued label job can outlast the old 30-read cutoff. Simulate elapsed
# intervals without making the suite sleep.
cat > "$dir/sleep" <<'MOCK'
#!/bin/bash
set -eu
echo tick >> "$LABELS.ticks"
[[ $(wc -l < "$LABELS.ticks") -le 31 ]] || exit 1
if [[ $(wc -l < "$LABELS.ticks") -eq 31 ]]; then
	echo '[{"name":"semver:patch"}]' > "$LABELS"
fi
MOCK
chmod +x "$dir/sleep"
echo '[]' > "$LABELS"
SHIPPED=true UPDATE_TYPE=version-update:semver-patch bash scripts/dependabot-label.sh verify
echo "PASS delayed release label"
