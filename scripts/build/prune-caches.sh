#!/bin/sh
# Delete the Actions cache entries main saved before <kept key> under keys
# that start with <key prefix>, so each Go cache keeps one entry in the
# repository's 10 GB: CI saves one per main commit (the key ends in the
# commit), and every older one is then never restored again. An entry saved
# after <kept key> (a later commit's) stays, and when <kept key> is not
# there (the save did not happen) nothing is deleted.
# Uses gh (GH_TOKEN, with actions: write) and jq.
#
# Usage: scripts/build/prune-caches.sh <key prefix> <kept key>
set -eu
prefix=${1:?key prefix}
keep=${2:?kept key}
repo=${GITHUB_REPOSITORY:?GITHUB_REPOSITORY is not set}

list=$(gh api "repos/$repo/actions/caches?key=$prefix&ref=refs/heads/main&per_page=100")
ids=$(printf '%s' "$list" | jq -r --arg p "$prefix" --arg k "$keep" '
  [.actions_caches[] | select(.ref == "refs/heads/main" and (.key | startswith($p)))] as $c
  | ($c | map(select(.key == $k)) | first | .created_at) as $kept
  | if $kept == null then empty
    else $c[] | select(.key != $k and .created_at < $kept) | "\(.id) \(.key)" end')
printf '%s\n' "$ids" | while read -r id key; do
  [ -n "$id" ] || continue
  echo "deleting $key"
  gh api -X DELETE "repos/$repo/actions/caches/$id"
done
