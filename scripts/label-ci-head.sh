#!/bin/bash
set -euo pipefail

# workflow_run.pull_requests can be empty. Resolve the branch against live PRs.
repo="repos/$GITHUB_REPOSITORY"
pr=$(gh api -X GET "$repo/pulls" -f state=open -f base=main -f "head=${GITHUB_REPOSITORY%/*}:$HEAD_BRANCH" |
    jq -cer --arg repo "$GITHUB_REPOSITORY" --arg sha "$HEAD_SHA" --arg branch "$HEAD_BRANCH" '
      map(select(.user.login == "dependabot[bot]" and .head.repo.full_name == $repo
        and .head.ref == $branch and .head.sha == $sha and .base.ref == "main" and .state == "open"))
      | if length > 1 then error("ambiguous head") else .[0] // {} end')
number=$(jq -r '.number // empty' <<<"$pr")
if [[ -z $number ]]; then
    echo "No open Dependabot PR matches this CI head."
    exit 0
fi
shipped=$(gh api --paginate "$repo/pulls/$number/files" |
    jq -j '.[] | (.filename, .previous_filename) | select(. != null) | ., "\u0000"' |
    bash scripts/shipped-files.sh)
update_type=
if [[ $shipped == true ]]; then
    # Match fetch-metadata: an update-branch merge can follow the signed bump.
    message=$(gh api "$repo/pulls/$number/commits?per_page=1" |
        jq -er '.[0] | if .author.login == "dependabot[bot]" and .commit.verification.verified == true
            then .commit.message else error("Expected a verified Dependabot commit") end')
    update_type=$(ruby scripts/dependabot-update-type.rb <<<"$message")
fi
gh api "$repo/pulls/$number" | jq -e --arg sha "$HEAD_SHA" '.state == "open" and .head.sha == $sha' >/dev/null
export SHIPPED="$shipped" UPDATE_TYPE="$update_type"
export PR_NUMBER="$number"
echo "PR #$number at $HEAD_SHA shipped=$SHIPPED update=$UPDATE_TYPE"
bash scripts/dependabot-label.sh apply
bash scripts/dependabot-label.sh verify
