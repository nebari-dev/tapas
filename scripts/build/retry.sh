#!/bin/sh
# Run a command that reads from a registry what was just pushed to it, and
# run it again when it fails: ghcr.io and quay.io can answer "not found" for
# a manifest or layer for some seconds after the push. 5 attempts in all,
# waiting RETRY_DELAY seconds (2) before the second, doubled each time
# (30 s of waiting at most); the command's output is shown as it runs.
#
# Usage: scripts/build/retry.sh <what it does> <command> [args...]
set -eu
what=${1:?what the command does}
shift
attempts=5
delay=${RETRY_DELAY:-2}

attempt=1
until "$@"; do
  if [ "$attempt" -ge "$attempts" ]; then
    echo "::error::$what failed $attempts times" >&2
    exit 1
  fi
  echo "$what: attempt $attempt of $attempts failed, trying again in ${delay}s" >&2
  sleep "$delay"
  attempt=$((attempt + 1))
  delay=$((delay * 2))
done
