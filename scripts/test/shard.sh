#!/bin/sh
# Run shard <index> of <count> of the Go test packages in <packages>, so CI
# can run them as parallel jobs. Each package with test files goes to exactly
# one shard, whole (its test binary is built once), unless it runs longer
# than half a shard lasts: then it is cut into parts, each running some of its
# top-level tests by the letter after "Test" (-run '^Test[A-F]', ...; the
# last part runs every other name, examples and fuzz targets), so each test
# still runs exactly once and no package is longer than the shards. A package
# weighs the time to link its test binary (on CI about 3 ms per package the
# binary links in) plus its run time in test/timings/<engine>.txt for the
# engine JAVO_TEST_DB names (lines "<import path> <seconds>"; a package not
# listed runs in 1 s); lines "<import path> <test> <seconds>" weigh its
# top-level tests, and only a package with those is cut. The heaviest
# package or part goes first, each to the shard with the least time so far.
# With --vet the shards also run go vet on every package in <packages>
# exactly once between them (those without test files too, in the shard with
# the least time), on the packages they test, which they compile anyway.
# Extra arguments after -- go to go test.
#
# Usage: scripts/test/shard.sh [--vet] <index> <count> <packages...> [-- <go test args>]
#        scripts/test/shard.sh [--vet] plan <count> <packages...>
#          prints "<shard> <import path>" for every package of every shard,
#          "<shard> <import path> -run <regexp>" for each part of a cut one
#          and, with --vet, "<shard> <import path> vet" for each package
#          without test files
set -eu

vet=false
if [ "${1:-}" = --vet ]; then
  vet=true
  shift
fi
index=${1:?shard index (1..count) or plan}
count=${2:?shard count}
shift 2
pkgs=""
while [ $# -gt 0 ] && [ "$1" != "--" ]; do
  pkgs="$pkgs $1"
  shift
done
[ "${1:-}" = "--" ] && shift
# The build tags among the go test arguments, for go list and go vet too.
tags=""
prev=""
for a in "$@"; do
  case "$a" in
    -tags=*) tags=$a ;;
    *) [ "$prev" = -tags ] && tags="-tags=$a" ;;
  esac
  prev=$a
done

timings=test/timings/${JAVO_TEST_DB:-sqlite}.txt
[ -f "$timings" ] || timings=/dev/null

# "<import path> <packages linked in>" for each package with test files (its
# test binary is the package "<import path>.test"), and "<import path> vet"
# for each without, when vetting.
# shellcheck disable=SC2086
listed=$(go list $tags -test -f '{{.ImportPath}} {{len .Deps}} {{len .TestGoFiles}} {{len .XTestGoFiles}}' $pkgs)
linked=$(printf '%s\n' "$listed" | awk '$1 ~ /\.test$/ { sub(/\.test$/, "", $1); print $1, $2 }' | sort)
tested=$(printf '%s\n' "$linked" | awk 'NF { print $1 }')
untested=""
if $vet; then
  untested=$(printf '%s\n' "$listed" | awk 'NF == 4 && $1 !~ /\.test$/ && $3 == 0 && $4 == 0 { print $1 }' | sort -u)
fi

plan=$({ printf '%s\n' "$linked"; printf '%s\n' "$untested" | awk 'NF { print $1, "vet" }'; } | awk -v n="$count" -v tf="$timings" '
  BEGIN {
    while ((getline l < tf) > 0) {
      if (l ~ /^#/) continue
      k = split(l, f, " ")
      if (k == 2) w[f[1]] = f[2]
      else if (k == 3) { tw[f[1], f[2]] = f[3]; tests[f[1]] = tests[f[1]] " " f[2] }
    }
  }
  NF == 2 && $2 == "vet" { u[++rows] = $1; wt[rows] = 0.05; re[rows] = "vet"; next }
  NF == 2 { pk[++np] = $1; rt[np] = ($1 in w) ? w[$1] : 1; link[np] = $2 * 0.003; pw[np] = link[np] + rt[np]; total += pw[np] }
  END {
    # A shard runs about four packages at a time (the runners have four
    # cores), so it lasts about a quarter of its weight; a package that runs
    # longer than half that is cut.
    half = total / n / 4 / 2
    for (i = 1; i <= np; i++) {
      p = pk[i]
      if (rt[i] <= half || !(p in tests)) { u[++rows] = p; wt[rows] = pw[i]; re[rows] = ""; continue }
      # Its tests by the character after "Test"; any other name goes last.
      delete gw; nk = 0; sum = 0
      m = split(substr(tests[p], 2), names, " ")
      for (j = 1; j <= m; j++) {
        c = (names[j] ~ /^Test[A-Z0-9_]/) ? substr(names[j], 5, 1) : "~"
        if (!(c in gw)) keys[++nk] = c
        gw[c] += tw[p, names[j]]; sum += tw[p, names[j]]
      }
      for (a = 2; a <= nk; a++) { c = keys[a]; for (b = a - 1; b >= 1 && keys[b] > c; b--) keys[b + 1] = keys[b]; keys[b + 1] = c }
      parts = int(rt[i] / half) + 1
      if (parts > nk) parts = nk
      acc = 0; chars = ""; seen = ""; made = 0
      for (a = 1; a <= nk; a++) {
        c = keys[a]
        if (c == "~") continue
        chars = chars c; acc += gw[c]
        if (made < parts - 1 && acc >= sum / parts) {
          u[++rows] = p; re[rows] = "^Test[" chars "]"; wt[rows] = link[i] + rt[i] * acc / sum
          seen = seen chars; chars = ""; acc = 0; made++
        }
      }
      if (seen == "") { u[++rows] = p; wt[rows] = pw[i]; re[rows] = ""; continue }
      rest = sum; for (a = 1; a <= nk; a++) if (index(seen, keys[a]) && keys[a] != "~") rest -= gw[keys[a]]
      u[++rows] = p; re[rows] = "^(Test$|Test[^" seen "]|Example|Fuzz)"; wt[rows] = link[i] + rt[i] * (sum > 0 ? rest / sum : 1)
    }
    # Heaviest first (ties by import path, then pattern), each to the
    # lightest shard (ties by shard number).
    for (i = 2; i <= rows; i++) {
      kp = u[i]; kw = wt[i]; kr = re[i]
      for (j = i - 1; j >= 1 && (wt[j] < kw || (wt[j] == kw && (u[j] > kp || (u[j] == kp && re[j] > kr)))); j--) { u[j + 1] = u[j]; wt[j + 1] = wt[j]; re[j + 1] = re[j] }
      u[j + 1] = kp; wt[j + 1] = kw; re[j + 1] = kr
    }
    for (s = 1; s <= n; s++) load[s] = 0
    for (i = 1; i <= rows; i++) {
      best = 1
      for (s = 2; s <= n; s++) if (load[s] < load[best]) best = s
      load[best] += wt[i]
      if (re[i] == "") print best, u[i]
      else if (re[i] == "vet") print best, u[i], "vet"
      else print best, u[i], "-run", re[i]
    }
  }')
plan=$(printf '%s\n' "$plan" | sed '/^$/d')

# Every tested package is in the plan once whole, or in parts of which one
# (the last, which runs every name the others do not) ends the cut; every
# untested one once to vet.
check=$(printf '%s\n' "$plan" | awk '
  NF == 2 { whole[$2]++ }
  NF == 4 { part[$2]++; if ($4 ~ /^\^\(Test\$\|/) last[$2]++ }
  END {
    for (p in whole) if (whole[p] != 1 || (p in part)) print "bad", p
    for (p in part) if (last[p] != 1) print "bad", p
  }')
if [ -n "$check" ] ||
   [ "$(printf '%s\n' "$plan" | awk 'NF != 3 { print $2 }' | sort -u)" != "$tested" ] ||
   [ "$(printf '%s\n' "$plan" | awk 'NF == 3 { print $2 }' | sort)" != "$(printf '%s\n' "$untested" | sed '/^$/d')" ]; then
  echo "::error::the shard plan does not cover every package exactly once" >&2
  printf '%s\n' "$plan" >&2
  exit 1
fi

if [ "$index" = plan ]; then
  printf '%s\n' "$plan"
  exit 0
fi

mine=$(printf '%s\n' "$plan" | awk -v idx="$index" '$1 == idx')
if [ -z "$mine" ]; then
  echo "shard $index of $count has no packages"
  exit 0
fi
whole_pkgs=$(printf '%s\n' "$mine" | awk 'NF == 2 { print $2 }')
echo "shard $index of $count:"
printf '%s\n' "$mine" | awk '{ $1 = ""; print " " $0 }'

json=$(mktemp -d)
trap 'rm -rf "$json"' EXIT
status=0

# go vet first: it compiles the packages the tests then reuse. Each package
# once: the whole ones, those only vetted, and a cut one where its last part
# runs.
if $vet; then
  vet_pkgs=$(printf '%s\n' "$mine" | awk 'NF == 2 || NF == 3 || (NF == 4 && $4 ~ /^\^\(Test\$\|/) { print $2 }')
  # shellcheck disable=SC2086
  go vet $tags $vet_pkgs || status=1
fi

# go test -json, shown as plain output as each package finishes: the whole
# packages in one go test, each part of a cut one in its own, at once. Each
# package's run time, and each of its top-level tests', goes to the log (a
# group named "test times") for test/timings/ (scripts/test/update-timings.sh).
run() {
  out=$1
  shift
  { go test -count=1 -json "$@"; echo $? > "$out.status"; } | tee "$out" |
    jq --unbuffered -r 'select(.Action == "output" or .Action == "build-output") | .Output' |
    grep --line-buffered -v -E '^(=== (RUN|PAUSE|CONT|NAME)|    --- PASS|--- PASS)' || true
}
pids=""
i=0
if [ -n "$whole_pkgs" ]; then
  # shellcheck disable=SC2086
  run "$json/0.json" "$@" $whole_pkgs &
  pids="$pids $!"
fi
printf '%s\n' "$mine" | awk 'NF == 4 { print $2, $4 }' > "$json/parts"
while read -r pkg re; do
  i=$((i + 1))
  run "$json/$i.json" "$@" -run "$re" "$pkg" &
  pids="$pids $!"
done < "$json/parts"
for p in $pids; do wait "$p"; done
for f in "$json"/*.status; do
  [ "$(cat "$f")" = 0 ] || status=1
done
echo "::group::test times"
cat "$json"/*.json | jq -r 'select((.Action == "pass" or .Action == "fail") and .Package != null and .Elapsed != null and (.Test == null or (.Test | contains("/") | not))) | if .Test == null then "\(.Package) \(.Elapsed)" else "\(.Package) \(.Test) \(.Elapsed)" end'
echo "::endgroup::"
exit "$status"
