#!/bin/sh
# Rewrite test/timings/{sqlite,postgres}.txt from the "test times" log groups
# of a CI run's Go test shards, so scripts/test/shard.sh cuts the shards by
# current test times: each package's seconds (the sum of its parts, where it
# was cut), and the seconds of each top-level test of a package that takes
# 5 s or more, by which shard.sh cuts it. Needs gh, signed in.
#
# Usage: scripts/test/update-timings.sh <run id>
set -eu

run=${1:?CI run id}
repo=${JAVO_REPO:-nebari-dev/javo}
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
# Newer versions of gh refuse a log's colours without this; older ones do not know it.
raw=$(gh api --help | grep -o -- '--allow-escape-sequences' | head -n 1)

gh run view "$run" -R "$repo" --json jobs \
  --jq '.jobs[] | select(.name | startswith("Go tests")) | "\(.databaseId) \(if (.name | test("postgres")) then "postgres" else "sqlite" end)"' |
  while read -r id db; do
    # shellcheck disable=SC2086
    gh api $raw "repos/$repo/actions/jobs/$id/logs" |
      awk '/##\[group\]test times/ { f = 1; next } /##\[endgroup\]/ { f = 0 } f { $1 = ""; print substr($0, 2) }' >> "$tmp/$db.txt"
  done

mkdir -p test/timings
for db in sqlite postgres; do
  {
    echo "# Seconds each Go test package runs on CI ($db), for scripts/test/shard.sh."
    echo "# Refresh from a CI run's \"test times\" log groups: scripts/test/update-timings.sh."
    awk 'NF == 2 { p[$1] += $2 } NF == 3 { t[$1 " " $2] = $3 }
      END {
        for (k in p) print k, p[k]
        for (k in t) { split(k, f, " "); if (p[f[1]] >= 5) print k, t[k] }
      }' "$tmp/$db.txt" | sort
  } > "test/timings/$db.txt"
done
wc -l test/timings/*.txt
