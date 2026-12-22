#!/bin/sh
# Push a packaged chart and print the digest of its manifest on stdout; helm's
# own output goes to stderr. The caller logs in first. Used by
# .github/workflows/release.yaml and branch-image.yml.
#
# A failed push is tried again, 5 attempts in all. helm uploads the manifest,
# reads it back by digest and only then tags it, and ghcr.io sometimes answers
# that read with a 404 ('failed to perform "Tag" on destination: ... not
# found'), which helm does not retry.
#
# Usage: scripts/release/push-chart.sh <chart.tgz> <oci://registry/path>
# PUSH_RETRY_DELAY: seconds before the second attempt (3), doubled each time.
set -eu

chart=${1:?packaged chart}
target=${2:?registry path (oci://...)}
attempts=5
delay=${PUSH_RETRY_DELAY:-3}

log=$(mktemp)
trap 'rm -f "$log"' EXIT

attempt=1
until helm push "$chart" "$target" >"$log" 2>&1; do
  cat "$log" >&2
  if [ "$attempt" -ge "$attempts" ]; then
    echo "::error::helm push failed $attempts times" >&2
    exit 1
  fi
  echo "helm push: attempt $attempt of $attempts failed, trying again in ${delay}s" >&2
  sleep "$delay"
  attempt=$((attempt + 1))
  delay=$((delay * 2))
done
cat "$log" >&2

# helm prints the pushed manifest as "Digest: sha256:...".
digest=$(sed -n 's/^Digest: \(sha256:[0-9a-f]\{64\}\)$/\1/p' "$log")
if [ -z "$digest" ]; then
  echo "::error::helm push printed no digest" >&2
  exit 1
fi
echo "$digest"
