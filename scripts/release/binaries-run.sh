#!/bin/sh
# Print the id of the run of .github/workflows/release-binaries.yml that
# compiled javo from <commit sha>, for the release to take its binaries
# from: the newest run at exactly that commit, started by a push or by hand
# (workflow_dispatch; a pull request's run builds a merge, not the commit),
# that completed with success. Refuses when there is none, or when the
# newest such run has not finished or did not pass.
# Uses gh (GH_TOKEN, with actions: read) and jq.
#
# Usage: scripts/release/binaries-run.sh <commit sha>
set -eu

sha=${1:-}
wf=release-binaries.yml
repo=${GITHUB_REPOSITORY:?GITHUB_REPOSITORY is not set}

if ! printf '%s\n' "$sha" | grep -Eqx '[0-9a-f]{40}'; then
  echo "::error::'$sha' is not a full commit SHA" >&2
  exit 1
fi

runs=$(gh api "repos/$repo/actions/workflows/$wf/runs?head_sha=$sha&per_page=50" |
  jq -c --arg sha "$sha" '[.workflow_runs[] | select(.head_sha == $sha and (.event == "push" or .event == "workflow_dispatch"))]')

id=$(printf '%s' "$runs" | jq -r '[.[] | select(.status == "completed" and .conclusion == "success")][0].id // empty')
if [ -n "$id" ]; then
  echo "$wf compiled $sha in run $id" >&2
  echo "$id"
  exit 0
fi

newest=$(printf '%s' "$runs" | jq -r '.[0] // empty | "\(.status)|\(.conclusion // "")|\(.html_url)"')
if [ -z "$newest" ]; then
  echo "::error::no $wf run at $sha; start one with: gh workflow run $wf --ref <the tag>, then re-run this release" >&2
  exit 1
fi
IFS='|' read -r state conclusion url <<EOF2
$newest
EOF2
if [ "$state" != completed ]; then
  echo "::error::$wf at $sha has not finished ($state, $url); re-run this release once it passes" >&2
else
  echo "::error::$wf at $sha did not pass ($conclusion, $url)" >&2
fi
exit 1
