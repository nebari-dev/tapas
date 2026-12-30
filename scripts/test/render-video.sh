#!/usr/bin/env bash
# Make a video the way a coding agent does, on this machine's own processor:
# `javo local` in a container held to what a pod may do, then the shipped
# demo-video skill's own command on the skill's own example. The job installs
# the environment jobs-render, speaks, draws in Chromium and encodes; the MP4
# is then read by ffprobe. Needs Linux, Docker, node and the network.
#
# Usage: scripts/test/render-video.sh <javo built by local-javo.sh> <folder for the video>
set -euo pipefail
javo=$(readlink -f "$1")
mkdir -p "$2"
out=$(readlink -f "$2")
cd "$(dirname "$0")/../.."
image=$(sed -n 's/^ *pixiImage: //p' deploy/helm/javo/values.yaml)
work=$(mktemp -d)
mkdir -p "$work/film"
sed -n '/^```html$/,/^```$/p' pod/files/skills/demo-video/SKILL.md | sed '1d;$d' >"$work/film/film.html"

cat >"$work/signin.mjs" <<'E'
// Signs in with the one-time link and prints a token, as the Tokens page makes one.
const base = 'http://127.0.0.1:7070'
const page = await fetch(process.argv[2], { redirect: 'manual' })
const cookie = page.headers.getSetCookie().map((c) => c.split(';')[0]).join('; ')
const made = await fetch(`${base}/api/tokens`, {
  method: 'POST',
  headers: { cookie, 'content-type': 'application/json', 'x-javo-request': '1' },
  body: JSON.stringify({ name: 'render', scope: 'read-write' }),
})
if (!made.ok) throw new Error(`no token: ${made.status} ${await made.text()}`)
console.log((await made.json()).token)
