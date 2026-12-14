#!/bin/sh
# Wait until this workflow run has an artifact of each name given, then
# download each into <dir>/<name>/. A job can so start its own work at once
# and take what other jobs of the run upload (the compiled binaries, the
# compile runners' build caches) when it needs it, instead of starting only
# after they finish. Only this run's artifacts count (GITHUB_RUN_ID):
# nothing from another run or workflow. Each zip must have the sha256 the
# run's artifact list names for it. Exits 1, naming what is missing, if
# they are not all there within <seconds>; nothing is downloaded then. A
# zip still Not Found is asked for again, up to 30 times.
# Uses gh (GH_TOKEN, with actions: read), jq, sha256sum and unzip. Lists
# every FETCH_ARTIFACTS_INTERVAL seconds (1).
#
# Usage: scripts/release/fetch-artifacts.sh <seconds> <dir> <artifact name>...
set -eu

timeout=${1:?seconds to wait}
dir=${2:?folder to download into}
shift 2
[ $# -gt 0 ] || { echo "no artifact names" >&2; exit 2; }
repo=${GITHUB_REPOSITORY:?GITHUB_REPOSITORY is not set}
run=${GITHUB_RUN_ID:?GITHUB_RUN_ID is not set}
interval=${FETCH_ARTIFACTS_INTERVAL:-1}

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

# "<name> <id> <digest>" for each of the run's artifacts.
start=$(date +%s)
while :; do
  gh api "repos/$repo/actions/runs/$run/artifacts?per_page=100" |
    jq -r '.artifacts[] | select(.expired | not) | "\(.name) \(.id) \(.digest // "")"' >"$tmp/list" || true
  missing=""
  for name in "$@"; do
    awk -v n="$name" '$1 == n { found = 1 } END { exit !found }' "$tmp/list" || missing="$missing $name"
  done
  waited=$(($(date +%s) - start))
  [ -z "$missing" ] && break
  if [ "$waited" -ge "$timeout" ]; then
    echo "::error::waited ${waited}s for this run's artifacts;${missing} not there"
    exit 1
  fi
  sleep "$interval"
done
echo "all there after ${waited}s:" "$@"

pids=""
for name in "$@"; do
  (
    set -eu
    read -r id digest <<EOF
$(awk -v n="$name" '$1 == n { print $2, $3; exit }' "$tmp/list")
EOF
    # A zip can be Not Found for a moment after its artifact is listed.
    tries=0
    until gh api "repos/$repo/actions/artifacts/$id/zip" >"$tmp/$id.zip"; do
      tries=$((tries + 1))
      [ "$tries" -lt 30 ] || exit 1
      sleep "$interval"
    done
    got="sha256:$(sha256sum "$tmp/$id.zip" | cut -d' ' -f1)"
    if [ "$got" != "$digest" ]; then
      echo "::error::artifact $name: the zip downloaded is $got, the run lists ${digest:-no digest}"
      exit 1
    fi
    mkdir -p "$dir/$name"
    unzip -q -o "$tmp/$id.zip" -d "$dir/$name"
  ) &
  pids="$pids $!"
done
status=0
for p in $pids; do wait "$p" || status=1; done
exit "$status"
