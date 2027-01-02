#!/bin/sh
# Rewrite ui/src/test/timings.ts from the "test times" log groups of a CI
# run's UI test shards, so the UI's shards (ui/src/test/shard.ts) are cut by
# current test times. Needs gh, signed in.
#
# Usage: scripts/test/update-ui-timings.sh <run id>
set -eu

run=${1:?CI run id}
repo=${JAVO_REPO:-nebari-dev/tapas}
tmp=$(mktemp)
trap 'rm -f "$tmp"' EXIT
# Newer versions of gh refuse a log's colours without this; older ones do not know it.
raw=$(gh api --help | grep -o -- '--allow-escape-sequences' | head -n 1)

gh run view "$run" -R "$repo" --json jobs --jq '.jobs[] | select(.name | startswith("UI tests")) | .databaseId' |
  while read -r id; do
    # shellcheck disable=SC2086
    gh api $raw "repos/$repo/actions/jobs/$id/logs" |
      awk '/##\[group\]test times/ { f = 1; next } /##\[endgroup\]/ { f = 0 } f { print $2, $3 }' >> "$tmp"
  done
[ -s "$tmp" ] || { echo "no test times in run $run" >&2; exit 1; }
ui/scripts/write-timings.sh "$tmp"
