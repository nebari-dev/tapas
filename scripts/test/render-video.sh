#!/usr/bin/env bash
# Make a video the way a coding agent does, on this machine's own processor:
# `javo local` in a container held to what a pod may do, then the shipped
# demo-video skill's own command on the skill's own example. The job installs
# the environment jobs-render, speaks, draws in Chromium and encodes; the MP4
# is then read by ffprobe. Needs Linux, Docker, node and the network.
#
# Usage: scripts/test/render-video.sh <javo built with the tag local> <folder for the video> [<pixi cache>]
# The job's install then takes its conda packages from that cache.
set -euo pipefail
javo=$(readlink -f "$1")
mkdir -p "$2"
out=$(readlink -f "$2")
cache=${3:+$(readlink -f "$3")}
cd "$(dirname "$0")/../.."
image=$(sed -n 's/^ *pixiImage: //p' deploy/helm/javo/values.yaml)
work=$(mktemp -d)
mkdir -p "$work/film"
sed -n '/^```html$/,/^```$/p' pod/files/skills/demo-video/SKILL.md | sed '1d;$d' >"$work/film/film.html"

cat >"$work/signin.mjs" <<'SIGNIN'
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
SIGNIN

cat >"$work/inside.sh" <<'INSIDE'
set -euo pipefail
export HOME=/work/me
mkdir -p "$HOME"
cd /work
javo local --port 7070 --dir /work/tapas >out.txt 2>log.txt &
trap 'tail -n 40 /work/log.txt >&2' ERR
for _ in $(seq 100); do grep -q 'signin?token' out.txt && break; sleep 0.2; done
JAVO_TOKEN=$(node signin.mjs "$(grep -o 'http://[^ ]*signin?token=[^ ]*' out.txt)")
export JAVO_TOKEN JAVO_URL=http://127.0.0.1:7070
files=$(echo /work/tapas/files/*)
export PATH=$files/bin:$PATH
javo-api /api/files >/dev/null # the first use of the home makes it
cd /work/tapas/homes/home-local-*
[ ! -d /work/pixi-cache ] || { mkdir -p .javo && mv /work/pixi-cache .javo/pixi-cache; }
mkdir -p videos
cp -r /work/film videos/holidays
start=$SECONDS
node "$files/skills/demo-video/kit/job.mjs" videos/holidays final
echo "The job took $((SECONDS - start)) s, its install included."
cp videos/holidays/out/*.{mp4,jpg} /out/
probe=$(echo .javo/envs/*/.pixi/envs/default/bin/ffprobe)
"$probe" -v error -show_entries stream=codec_name,profile,width,height,pix_fmt,r_frame_rate:format=duration \
  -of default=nw=1 videos/holidays/out/holidays.mp4 | tee /work/probe.txt
for want in codec_name=h264 profile=High width=1920 height=1080 pix_fmt=yuv420p r_frame_rate=30/1 codec_name=aac; do
  grep -qx "$want" /work/probe.txt || { echo "The video is not $want" >&2; exit 1; }
done
awk -F= '$1 == "duration" { ok = $2 > 10 && $2 < 60 } END { exit !ok }' /work/probe.txt ||
  { echo "The video's length is wrong" >&2; exit 1; }

# A film that opens a window elsewhere is refused, and nothing leaves.
mkdir -p videos/elsewhere
sed 's#^film({#window.open("http://127.0.0.1:7999/")\nfilm({#' /work/film/film.html >videos/elsewhere/film.html
node -e 'require("http").createServer((q, r) => { require("fs").writeFileSync("/work/reached", q.url); r.end() }).listen(7999)' &
here=$(dirname "$probe")
if "$here/node" "$files/skills/demo-video/kit/make.mjs" videos/elsewhere draft >/work/elsewhere.txt 2>&1; then
  echo "A film that opens a window elsewhere passed" >&2
  exit 1
fi
grep -q '127.0.0.1:7999/ is not in the film' /work/elsewhere.txt || { cat /work/elsewhere.txt >&2; exit 1; }
[ ! -e /work/reached ] || { echo "The film reached the network" >&2; exit 1; }
INSIDE

# As internal/controller/workspace gives a pod: no root, no capability, no
# new privileges, the runtime's seccomp profile and a 64 MiB /dev/shm; the
# 4 GiB a job on jobs-render may use, and 1 GiB for the platform beside it.
chmod -R a+rwX "$work" "$out"
[ -z "$cache" ] || mv "$cache" "$work/pixi-cache" # already the container user's
docker run --rm --init --user 10001:10001 --cap-drop ALL --security-opt no-new-privileges \
  --cpus 4 --memory 5g --memory-swap 5g --shm-size 64m \
  -v "$work:/work" -v "$out:/out" -v "$javo:/usr/local/bin/javo:ro" \
  -v "$(readlink -f "$(command -v node)"):/usr/local/bin/node:ro" \
  "$image" bash /work/inside.sh
