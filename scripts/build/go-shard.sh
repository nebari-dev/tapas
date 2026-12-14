#!/bin/sh
# Split the compilation of the packages <packages> need (the dependencies
# of javo, say) across <count> runners. Each runner compiles its share into
# Go's build cache; the caches are then merged on runner 1, whose go build
# finds most packages compiled, compiles the rest and links. A package
# compiled for a binary is the same file on any runner (same Go, flags,
# paths and sources), so the merged cache gives the binary a full build
# would.
#
# The plan: a package weighs 20 ms, plus 2.9 ms per KB of its Go source,
# plus 0.5 ms per package it imports directly or not (fitted to the compile
# times of javo's packages on GitHub's 4-core runners), and building a
# package builds everything it imports. Commands (package main: go build
# would write them out), and the packages whose imports weigh more than a
# threshold, are left to the final build on runner 1; each other package
# that nothing else left to the runners imports is a root, and the roots
# go, heaviest first, to the runner where they finish earliest: the longer
# of the heaviest import chain and the total weight over GO_SHARD_CORES (4)
# cores, plus GO_SHARD_HANDOFF_MS (8000) on runners 2..count for handing
# their cache to runner 1. The threshold kept is the one with the earliest
# estimated finish of the final build (simulated on the cores, as the
# packages left to it form long import chains). Every runner computes the
# same plan from the same sources.
#
# Usage: scripts/build/go-shard.sh plan <count> <packages...>
#          prints "<runner> <import path>" for every root of every runner
#          (1..count); a runner compiles its share with go build <roots>.
#        scripts/build/go-shard.sh handoff <runner> <plan file>
#          prints the files of GOCACHE (relative to it) that runner hands
#          to runner 1: every action entry (small), and the compiled
#          packages that neither runner 1 nor a lower-numbered runner
#          compiles, so the same package is downloaded once.
# GOOS, GOARCH, CGO_ENABLED and GOFLAGS are those of the build.
set -eu

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

if [ "${1:-}" = handoff ]; then
  me=${2:?runner}
  plan=${3:?plan file}
  cache=$(go env GOCACHE)
  # "<runner> <package>" for every package each runner compiles.
  for r in $(awk '{ print $1 }' "$plan" | sort -un); do
    # shellcheck disable=SC2046
    go list -deps $(awk -v r="$r" '$1 == r { print $2 }' "$plan") | sed "s/^/$r /"
  done >"$tmp/compiled"
  awk -v me="$me" '$1 < me { lower[$2] = 1 } $1 == me { mine[$2] = 1 }
    END { for (p in mine) if (!(p in lower)) print p }' "$tmp/compiled" | sort >"$tmp/owned"
  if [ -s "$tmp/owned" ]; then
    # shellcheck disable=SC2046
    go list -export -f '{{.Export}}' $(cat "$tmp/owned") | while read -r f; do printf '%s\n' "${f#"$cache"/}"; done
  fi
  (cd "$cache" && find . -type f -name '*-a' | sed 's|^\./||')
  exit 0
fi

[ "${1:-}" = plan ] || { echo "usage: $0 plan <count> <packages...> | handoff <runner> <plan file>" >&2; exit 2; }

count=${2:?count}
shift 2
[ $# -gt 0 ] || { echo "no packages" >&2; exit 2; }

# One line per package, imports before the packages that import them:
# <path>|<package name>|<dir>|<files, comma-separated>|<all imports, direct and indirect>
go list -deps -f '{{.ImportPath}}|{{.Name}}|{{.Dir}}|{{join .GoFiles ","}}|{{join .Deps ","}}' "$@" >"$tmp/pkgs"

# Every Go file of every package, then wc -c's "<bytes> <file>" for each.
awk -F'|' '$4 != "" { n = split($4, f, ","); for (i = 1; i <= n; i++) print $3 "/" f[i] }' "$tmp/pkgs" >"$tmp/files"
: >"$tmp/sizes"
if [ -s "$tmp/files" ]; then
  tr '\n' '\0' <"$tmp/files" | xargs -0 wc -c >"$tmp/sizes"
fi

awk -v count="$count" -v cores="${GO_SHARD_CORES:-4}" -v handoff="${GO_SHARD_HANDOFF_MS:-8000}" '
  # wc -c lines: "<bytes> <file>".
  FILENAME == ARGV[1] {
    sub(/^ */, "")
    b = $0; sub(/ .*/, "", b)
    f = $0; sub(/^[^ ]* /, "", f)
    bytes[f] = b
    next
  }
  {
    split($0, col, "|")
    n++
    path[n] = col[1]; name[n] = col[2]; id[col[1]] = n
    src = 0
    if (col[4] != "") {
      k = split(col[4], fs, ",")
      for (j = 1; j <= k; j++) src += bytes[col[3] "/" fs[j]]
    }
    nd[n] = 0
    if (col[5] != "") {
      k = split(col[5], ds, ",")
      for (j = 1; j <= k; j++) if (ds[j] in id) { nd[n]++; dep[n, nd[n]] = id[ds[j]] }
    }
    w[n] = 20 + int(src / 347) + int(nd[n] / 2)
  }
  function max(a, b) { return a > b ? a : b }
  # Assigns the roots for threshold t and returns the estimated finish of
  # the final build (ms).
  function plan(t,   i, j, s, r, d, nr, m, e, best, be, ready, c, fm, x) {
    delete inF; delete mask; delete roots; delete rootOf
    for (i = 1; i <= n; i++) inF[i] = (name[i] == "main" || ccost[i] > t)
    nr = 0
    for (i = 1; i <= n; i++) {
      # A root: not left to the final build, and imported by nothing that
      # is not (the lightest package importing it is left to it).
      if (inF[i] || ((i in lightest) && lightest[i] <= t)) continue
      # Heaviest first, then by import path.
      for (j = nr; j >= 1 && (ccost[roots[j]] < ccost[i] || (ccost[roots[j]] == ccost[i] && path[roots[j]] > path[i])); j--) roots[j + 1] = roots[j]
      roots[j + 1] = i
      nr++
    }
    for (s = 1; s <= count; s++) { cost[s] = 0; cr[s] = 0 }
    # mask[p]: the runners already compiling p, bit s-1 for runner s.
    for (x = 1; x <= nr; x++) {
      r = roots[x]
      for (s = 1; s <= count; s++) add[s] = 0
      for (j = 0; j <= nd[r]; j++) {
        d = j ? dep[r, j] : r
        m = mask[d] + 0
        for (s = 1; s <= count; s++) if (int(m / bit[s]) % 2 == 0) add[s] += w[d]
      }
      best = 0
      for (s = 1; s <= count; s++) {
        e = max(max(cr[s], crit[r]), (cost[s] + add[s]) / cores) + (s > 1 ? handoff : 0)
        if (best == 0 || e < be) { best = s; be = e }
      }
      for (j = 0; j <= nd[r]; j++) {
        d = j ? dep[r, j] : r
        if (int((mask[d] + 0) / bit[best]) % 2 == 0) mask[d] += bit[best]
      }
      cost[best] += add[best]; cr[best] = max(cr[best], crit[r]); rootOf[r] = best
    }
    ready = 0
    for (s = 1; s <= count; s++) {
      est[s] = max(cr[s], cost[s] / cores)
      if (cost[s] > 0) ready = max(ready, est[s] + (s > 1 ? handoff : 0))
    }
    # The final build, simulated: in import order, each package starts on
    # the first core free once its imports left to it are done.
    for (s = 1; s <= cores; s++) free[s] = 0
    fm = 0
    for (i = 1; i <= n; i++) {
      if (!inF[i]) continue
      m = 0
      for (j = 1; j <= nd[i]; j++) if (inF[dep[i, j]]) m = max(m, done[dep[i, j]])
      c = 1
      for (s = 2; s <= cores; s++) if (free[s] < free[c]) c = s
      done[i] = max(m, free[c]) + w[i]
      free[c] = done[i]
      fm = max(fm, done[i])
    }
    return ready + fm
  }
  END {
    for (s = 1; s <= count; s++) bit[s] = 2 ^ (s - 1)
    total = 0
    for (i = 1; i <= n; i++) {
      m = 0; c = w[i]
      for (j = 1; j <= nd[i]; j++) { m = max(m, crit[dep[i, j]]); c += w[dep[i, j]] }
      crit[i] = w[i] + m; ccost[i] = c; total += w[i]
    }
    # lightest[p]: the least weight with imports of a package importing p,
    # commands aside (they are always left to the final build).
    for (i = 1; i <= n; i++) {
      if (name[i] == "main") continue
      for (j = 1; j <= nd[i]; j++) {
        d = dep[i, j]
        if (!(d in lightest) || ccost[i] < lightest[d]) lightest[d] = ccost[i]
      }
    }
    # From no threshold down to 5% of the total weight; a lower threshold
    # is kept only when it finishes earlier.
    bestT = total + 1; bestF = plan(bestT)
    for (k = 12; k >= 1; k--) {
      t = total * k / 20
      f = plan(t)
      if (f < bestF) { bestF = f; bestT = t }
    }
    plan(bestT)
    for (s = 1; s <= count; s++) printf "go-shard: runner %d of %d: about %.0f s\n", s, count, est[s] / 1000 > "/dev/stderr"
    nf = 0; wf = 0
    for (i = 1; i <= n; i++) if (inF[i]) { nf++; wf += w[i] }
    printf "go-shard: final build: %d packages, about %.0f s of compiling; done after about %.0f s\n", nf, wf / 1000, bestF / 1000 > "/dev/stderr"
    for (s = 1; s <= count; s++)
      for (x = 1; x <= n; x++) if ((x in rootOf) && rootOf[x] == s) print s, path[x]
  }
' "$tmp/sizes" "$tmp/pkgs"
