#!/bin/sh
# Install the Go that go.mod's toolchain line names into <dir>, as Go's own
# toolchain switch does: the runner's Go downloads the module
# golang.org/toolchain at that version, checked against Go's checksum
# database. Writes the toolchain's GOROOT to <dir>/goroot, for a later step
# to put <goroot>/bin on the PATH with GOTOOLCHAIN=local. CI runs it in the
# background while the Go caches restore.
#
# Usage: scripts/build/install-go.sh <dir>
set -eu
dir=${1:?install folder}
want=$(awk '$1 == "toolchain" { print $2 }' go.mod)
[ -n "$want" ] || { echo "go.mod names no toolchain" >&2; exit 1; }
mkdir -p "$dir"
# Its own module cache: the Go caches restore into the build's at the same time.
goroot=$(GOMODCACHE="$dir/mod" GOTOOLCHAIN="$want" "$(dirname "$0")/retry.sh" "fetch $want" go env GOROOT)
got=$(GOTOOLCHAIN=local "$goroot/bin/go" env GOVERSION)
if [ "$got" != "$want" ]; then
  echo "go.mod names toolchain $want, installed $got" >&2
  exit 1
fi
echo "$goroot" > "$dir/goroot"
echo "installed $got at $goroot"
