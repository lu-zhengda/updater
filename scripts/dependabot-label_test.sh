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

# Replay the workflow_run lookup with no pull_request in the event.
mv "$dir/gh" "$dir/labels-api"
cat > "$dir/gh" <<'MOCK'
#!/bin/bash
set -eu
case "$*" in
"api -X GET repos/example/repo/pulls -f state=open -f base=main -f head=example:dependabot/go_modules/example")
    echo '[{"number":42,"state":"open","user":{"login":"dependabot[bot]"},"base":{"ref":"main"},"head":{"repo":{"full_name":"example/repo"},"ref":"dependabot/go_modules/example","sha":"abc"}}]' ;;
"api --paginate repos/example/repo/pulls/42/files")
    echo '[{"filename":"docs/old.md","previous_filename":"go.mod"},{"filename":"more\nfiles.md"}]' ;;
"api repos/example/repo/pulls/42/commits?per_page=1")
    jq -n --argjson verified "$VERIFIED" --arg message "$MESSAGE" '[{author:{login:"dependabot[bot]"},commit:{verification:{verified:$verified},message:$message}}]' ;;
"api repos/example/repo/pulls/42")
    jq -n --arg sha "$LIVE_SHA" '{state:"open",head:{sha:$sha}}' ;;
"api repos/example/repo/issues/42/labels"*) exec labels-api "$@" ;;
*) exit 1 ;;
esac
MOCK
chmod +x "$dir/gh"
echo '{}' > "$GITHUB_EVENT_PATH"
echo '[]' > "$LABELS"
export HEAD_BRANCH=dependabot/go_modules/example HEAD_SHA=abc LIVE_SHA=abc VERIFIED=true
export MESSAGE=$'Bumps example from 1.0.0 to 2.0.0.\n\n---\nupdated-dependencies:\n- dependency-name: example\n...'
HEAD_SHA=stale bash scripts/label-ci-head.sh
if VERIFIED=false bash scripts/label-ci-head.sh 2>"$dir/error"; then exit 1; fi
grep -q 'Expected a verified Dependabot commit' "$dir/error"
if LIVE_SHA=moved bash scripts/label-ci-head.sh; then exit 1; fi
jq -e 'length == 0' "$LABELS" >/dev/null
bash scripts/label-ci-head.sh
jq -e 'map(.name) == ["semver:minor"]' "$LABELS" >/dev/null
export MESSAGE=$'---\nupdated-dependencies:\n- dependency-name: example\n  update-type: version-update:semver-minor\n...'
bash scripts/label-ci-head.sh
jq -e 'map(.name) == ["semver:patch"]' "$LABELS" >/dev/null
echo "PASS workflow_run guards, renamed files, security and routine metadata"

for title in \
    'Bumps example from v1 to v2 in /ui.' \
    'Update example requirement from ~> 1.2 to ~> 2.0' \
    'build(deps): update example requirement from 1.2.0 to 2.0.0 in /ui' \
    'chore(deps): Update example requirement from <=1.2 to <=2.0'; do
    result=$(printf '%s\r\n---\r\nupdated-dependencies:\r\n- dependency-name: example\r\n  dependency-version: 2026-01-01\r\n...\r\n' "$title" | ruby scripts/dependabot-update-type.rb)
    [[ $result == version-update:semver-major ]]
done
result=$(ruby scripts/dependabot-update-type.rb <<'MESSAGE'
Updates `small` from 1.0 to 1.1
Updates `large` from v1 to v2
---
updated-dependencies:
- dependency-name: small
- dependency-name: large
...
MESSAGE
)
[[ $result == version-update:semver-major ]]
echo "PASS security update formats and grouped major"

for first_type in '' '  update-type: version-update:semver-patch'; do
    result=$(ruby scripts/dependabot-update-type.rb <<MESSAGE
Updates \`pkg\` from 2.3.1 to 2.3.2
Updates \`pkg\` from 4.0.1 to 5.0.0
---
updated-dependencies:
- dependency-name: pkg
$first_type
- dependency-name: pkg
...
MESSAGE
)
    [[ $result == version-update:semver-major ]]
done
echo "PASS repeated dependency ranges follow metadata order"
