#!/bin/sh
# Download the pinned nebi release binary for this machine into <dest>,
# checked against the sha256 in the release's checksums.txt (DEPENDENCIES.md).
# The same release the Tapas image carries (Dockerfile stage nebi). For the
# tests that check workflow bundles against nebi's own import and publish.
#
# Usage: scripts/build/fetch-nebi.sh <dest>
set -eu

version=0.16
dest=${1:?destination path}

case "$(uname -s)" in
  Linux) os=linux ;;
  Darwin) os=macOS ;;
  *) echo "no nebi release for $(uname -s)" >&2; exit 1 ;;
esac
case "$(uname -m)" in
  x86_64 | amd64) arch=x86_64 ;;
  aarch64 | arm64) arch=arm64 ;;
  *) echo "no nebi release for $(uname -m)" >&2; exit 1 ;;
esac
case "${os}_${arch}" in
  linux_x86_64) sum=f23f55f3ab7f58d7c6a9b94d3db836406320f4763d91aecffc330f83967b4567 ;;
  linux_arm64) sum=f4a024cf1cf0c3cdf78697ebefafc760e705cd6e718a4deb6c939093fcfe2ae3 ;;
  macOS_x86_64) sum=836cb82b060b7b2b72fb8ea69395570b5942197b1235f9751d8b091bbf29f2a4 ;;
  macOS_arm64) sum=6ce6c91b321661c654061aebfbddfeba44da44f7ad3c7607059d18a7b61af2f8 ;;
esac

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
file=nebi_${version}_${os}_${arch}.tar.gz
"$(dirname "$0")/retry.sh" "fetch nebi" curl -fsSL -o "$tmp/$file" "https://github.com/nebari-dev/nebi/releases/download/v${version}/${file}"
if command -v sha256sum >/dev/null 2>&1; then
  got=$(sha256sum "$tmp/$file" | cut -d' ' -f1)
else
  got=$(shasum -a 256 "$tmp/$file" | cut -d' ' -f1)
fi
if [ "$got" != "$sum" ]; then
  echo "nebi checksum mismatch for $file: got $got, want $sum" >&2
  exit 1
fi
tar -xzf "$tmp/$file" -C "$tmp" nebi
mkdir -p "$(dirname "$dest")"
mv "$tmp/nebi" "$dest.tmp"
chmod 755 "$dest.tmp"
mv "$dest.tmp" "$dest"
