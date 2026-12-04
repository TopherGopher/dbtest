#!/bin/bash
# check-go-workflow.sh exits 0 only if the Go workflow's run for the push of a
# commit to main has finished and passed. The release workflow runs it, and a
# maintainer runs it before publishing a release; see "Releasing" in
# docs/project/contributing.md.
#
#	.github/scripts/check-go-workflow.sh COMMIT
#
# COMMIT is a full 40-character hash, such as $(git rev-parse <commit>). It
# needs gh, logged in or given GH_TOKEN, run in a checkout of the repository.
set -euo pipefail

commit=${1:-}

fail() {
	echo "check-go-workflow: $*" >&2
	exit 1
}

# The API matches head_sha only against a full hash, so a short one would
# find no run.
if ! printf '%s\n' "$commit" | grep -Eqx '[0-9a-f]{40}'; then
	fail "\"$commit\" is not a full commit hash; pass \$(git rev-parse <commit>)"
fi

# The API lists the newest run first, and reports a re-run's latest attempt.
state=$(gh api "repos/{owner}/{repo}/actions/workflows/go.yml/runs?head_sha=$commit&event=push&branch=main" \
	--jq '.workflow_runs[0] | select(. != null) | "\(.status) \(.conclusion)"') ||
	fail "could not read the Go workflow's runs for $commit; check that gh is logged in"

if [ "$state" != "completed success" ]; then
	fail "the Go workflow for $commit on main is \"${state:-not found}\", not passed. Release only a commit whose Go workflow passed. If the release is already published, its root tag is public: wait for the Go workflow to pass on main, then release the next patch version"
fi
echo "the Go workflow passed for $commit"
