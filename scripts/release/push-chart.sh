#!/bin/sh
# Push a packaged chart and print the digest of its manifest on stdout; helm's
# own output goes to stderr. The caller logs in first. Used by
# .github/workflows/release.yaml and branch-image.yml.
#
# A failed push is tried again (scripts/build/retry.sh). helm uploads the
# manifest, reads it back by digest and only then tags it, and ghcr.io
# sometimes answers that read with a 404 ('failed to perform "Tag" on
# destination: ... not found'), which helm does not retry.
#
# Usage: scripts/release/push-chart.sh <chart.tgz> <oci://registry/path>
# PUSH_RETRY_DELAY: seconds before the second attempt (3), doubled each time.
set -eu

chart=${1:?packaged chart}
target=${2:?registry path (oci://...)}

log=$(mktemp)
trap 'rm -f "$log"' EXIT

if ! RETRY_DELAY=${PUSH_RETRY_DELAY:-3} "$(dirname "$0")/../build/retry.sh" "helm push" helm push "$chart" "$target" >"$log" 2>&1; then
  cat "$log" >&2
  exit 1
fi
cat "$log" >&2

# helm prints the pushed manifest as "Digest: sha256:...".
digest=$(sed -n 's/^Digest: \(sha256:[0-9a-f]\{64\}\)$/\1/p' "$log")
if [ -z "$digest" ]; then
  echo "::error::helm push printed no digest" >&2
  exit 1
fi
echo "$digest"
