#!/bin/sh
# Write src/test/timings.ts from lines "<file> <seconds>" (scripts/test-times.mjs
# prints them; the last line for a file wins).
#
# Usage (from the repository root or ui/): ui/scripts/write-timings.sh <lines>
set -eu
lines=${1:?file of "<file> <seconds>" lines}
out="$(dirname "$0")/../src/test/timings.ts"
{
  echo "// Seconds each UI test file takes on CI, for the shards of shard.ts."
  echo "// Refresh from a CI run's \"test times\" log groups: scripts/test/update-ui-timings.sh."
  echo "export const timings: ReadonlyMap<string, number> = new Map(["
  awk 'NF == 2 { s[$1] = $2 } END { for (f in s) printf "  [\x27%s\x27, %s],\n", f, s[f] }' "$lines" | sort
  echo "])"
} > "$out"
echo "wrote $(grep -c "^  \[" "$out") files to $out"
