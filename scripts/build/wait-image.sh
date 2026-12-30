#!/bin/sh
# Wait until <repository>:<tag> is in the registry and print its digest, for
# a job that starts while another job of the same run still builds and pushes
# the image (branch-image.yml's cnpg job sets up its cluster meanwhile). Asks
# the registry every 2 s. With GH_TOKEN, GITHUB_REPOSITORY and GITHUB_RUN_ID
# set and IMAGE_JOB naming the job that pushes it, stops as soon as that job
# ended without success, instead of waiting out the timeout.
#
# Usage: [IMAGE_JOB=Image] scripts/build/wait-image.sh <repository> <tag> [<timeout seconds, default 1200>]
set -eu
repository=${1:?image repository}
tag=${2:?image tag}
timeout=${3:-1200}

start=$(date +%s)
n=0
while :; do
  if digest=$(docker buildx imagetools inspect --format '{{.Manifest.Digest}}' "$repository:$tag" 2>/dev/null) &&
     [ -n "$digest" ]; then
    echo "$repository:$tag is $digest after $(($(date +%s) - start)) s" >&2
    echo "$digest"
    exit 0
  fi
  # The job's state every 10 s: a failed or cancelled build pushes nothing.
  if [ -n "${IMAGE_JOB:-}" ] && [ $((n % 5)) -eq 0 ]; then
    state=$(gh api "repos/$GITHUB_REPOSITORY/actions/runs/$GITHUB_RUN_ID/jobs" \
      --jq ".jobs[] | select(.name == \"$IMAGE_JOB\") | \"\(.status) \(.conclusion)\"" 2>/dev/null || true)
    case "$state" in
      "completed success" | "" | "in_progress "* | "queued "* | "waiting "* | "pending "*) ;;
      *)
        echo "the job $IMAGE_JOB ended ($state) without pushing $repository:$tag" >&2
        exit 1
        ;;
    esac
  fi
  if [ $(($(date +%s) - start)) -ge "$timeout" ]; then
    echo "$repository:$tag was not pushed within $timeout s" >&2
    exit 1
  fi
  n=$((n + 1))
  sleep 2
done
