#!/bin/sh
# Wait until another job of this run has pushed its image and print the
# image's digest, for a job that runs beside it (branch-image.yml's cnpg job
# sets up its cluster meanwhile). That job uploads the digest as an artifact
# image-digest-<attempt>; the one taken was made since the job as this attempt
# of the run has it began. So when every job is run again, this waits for the
# new image; when only failed jobs are, GitHub carries the image job over with
# its old times, and its digest is found. Stops as soon as the image job ends
# without success. Asks GitHub every 3 s, with gh (GH_TOKEN, actions: read).
#
# Usage: scripts/build/wait-digest.sh <name of the job> [<timeout seconds, default 720>]
set -eu
job=${1:?name of the job that pushes the image}
timeout=${2:-720}
run=repos/$GITHUB_REPOSITORY/actions/runs/$GITHUB_RUN_ID

zip=$(mktemp)
trap 'rm -f "$zip"' EXIT
start=$(date +%s)
while :; do
  # A call that fails is made again in the next round.
  state=$(gh api "$run/attempts/$GITHUB_RUN_ATTEMPT/jobs?per_page=100" \
    --jq ".jobs[] | select(.name == \"$job\") | \"\(.status) \(.conclusion) \(.started_at)\"" || true)
  began=${state##* }
  case "$state" in
    "completed success "*) ;;
    "completed "*)
      state=${state#completed }
      echo "::error::the job $job ended (${state% *}) without an image" >&2
      exit 1
      ;;
  esac
  id=""
  [ -z "$state" ] || id=$(gh api "$run/artifacts?per_page=100" \
    --jq "[.artifacts[] | select((.name | startswith(\"image-digest-\")) and .created_at >= \"$began\")] | sort_by(.created_at) | last | .id // empty" || true)
  if [ -n "$id" ] && gh api "repos/$GITHUB_REPOSITORY/actions/artifacts/$id/zip" > "$zip"; then
    digest=$(unzip -p "$zip")
    if ! printf '%s\n' "$digest" | grep -Eqx 'sha256:[0-9a-f]{64}'; then
      echo "::error::artifact $id holds no image digest" >&2
      exit 1
    fi
    echo "the job $job pushed $digest; waited $(($(date +%s) - start)) s" >&2
    echo "$digest"
    exit 0
  fi
  if [ $(($(date +%s) - start)) -ge "$timeout" ]; then
    echo "::error::the job $job gave no digest within $timeout s" >&2
    exit 1
  fi
  sleep 3
done
