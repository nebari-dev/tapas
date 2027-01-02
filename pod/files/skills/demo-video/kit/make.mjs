#!/usr/bin/env node
// Makes a film from a folder that holds film.html:
//
//   make.mjs FOLDER draft   says its lines, times it, checks it, and leaves
//                           pictures of every step in FOLDER/out/draft-*.jpg
//   make.mjs FOLDER final   the same, then draws every picture and leaves
//                           FOLDER/out/NAME.mp4 (NAME is the folder's), with pictures taken from
//                           that file in FOLDER/out/final-*.jpg
//
// It runs in the environment of the jobs-render template (Chromium, ffmpeg,
// Pocket TTS), where the job of job.mjs starts it (which
// gives FOLDER and draft or final as JAVO_PARAM_FOLDER and JAVO_PARAM_MODE). What it prints is for
// the author: what happens when, and what to fix. It exits 1 with something
// to fix, and then makes no video.
import { spawn } from 'node:child_process'
import { createHash } from 'node:crypto'
import { once } from 'node:events'
import { existsSync, mkdirSync, readFileSync, readdirSync, rmSync, statSync, writeFileSync } from 'node:fs'
import { createRequire } from 'node:module'
import { availableParallelism } from 'node:os'
import { basename, dirname, extname, join, normalize, resolve } from 'node:path'
import { FPS, plan, problems } from './plan.mjs'

const KIT = import.meta.dirname
const BIN = dirname(process.execPath)
const TYPES = { '.html': 'text/html', '.js': 'text/javascript', '.mjs': 'text/javascript', '.css': 'text/css', '.svg': 'image/svg+xml', '.png': 'image/png', '.jpg': 'image/jpeg', '.jpeg': 'image/jpeg', '.webp': 'image/webp', '.gif': 'image/gif', '.woff2': 'font/woff2', '.json': 'application/json' }
const PAGE = 'http://film/film.html'
const LONGEST = 60

const folder = resolve(process.argv[2] ?? process.env.JAVO_PARAM_FOLDER ?? '.')
const final = (process.argv[3] ?? process.env.JAVO_PARAM_MODE ?? 'draft') === 'final'
const out = join(folder, 'out')
const began = Date.now()
const note = (s) => console.log(s)

function stop(list) {
  note(`\nFix this in film.html, then make a draft again:\n${list.map((l) => `- ${l}`).join('\n')}`)
  process.exit(1)
}

/** Runs a program to its end; stdin and stdout are text. */
async function run(cmd, args, input) {
  const p = spawn(join(BIN, cmd), args, { stdio: ['pipe', 'pipe', 'pipe'] })
  let said = ''
  let err = ''
  p.stdout.on('data', (b) => (said += b))
  p.stderr.on('data', (b) => (err += b))
  p.stdin.end(input)
  const [code] = await once(p, 'close')
  if (code !== 0) throw new Error(`${cmd} failed: ${err.trim().split('\n').slice(-6).join('\n')}`)
  return said + err
}

/** A page with the film open; what it asked for and could not have is added to missing. */
async function openFilm(browser, missing) {
  const page = await browser.newPage({ viewport: { width: 1600, height: 900 }, deviceScaleFactor: 1.2 })
  page.on('pageerror', (e) => missing.add(`the page's script failed: ${e.message}`))
  // The film's own files and the kit's, and nothing from the network
  // (of the context: a window the page opens is held to it too).
  await page.context().route('**/*', (route) => {
    const url = new URL(route.request().url())
    const path = normalize(decodeURIComponent(url.pathname))
    const file = path.startsWith('/kit/') ? join(KIT, path.slice(5)) : join(folder, path)
    if (url.host !== 'film') missing.add(`${url.href} is not in the film's folder: nothing is loaded from elsewhere. Copy it there.`)
    else if (!existsSync(file)) missing.add(`there is no file ${path.slice(1)} in the film's folder.`)
    else return route.fulfill({ body: readFileSync(file), contentType: TYPES[extname(file).toLowerCase()] ?? 'application/octet-stream' })
    return route.abort()
  })
  await page.goto(PAGE)
  return page
}

/** The samples of a WAV that voice.py wrote (24 kHz, mono, 16 bits). */
function samples(file) {
  const b = readFileSync(file)
  const at = b.indexOf('data') + 8
  return new Int16Array(b.buffer.slice(b.byteOffset + at, b.byteOffset + b.length - ((b.length - at) % 2)))
}

function wav(data, rate) {
  const head = Buffer.alloc(44)
  head.write('RIFF', 0)
  head.writeUInt32LE(36 + data.byteLength, 4)
  head.write('WAVEfmt ', 8)
  head.writeUInt32LE(16, 16)
  head.writeUInt16LE(1, 20)
  head.writeUInt16LE(1, 22)
  head.writeUInt32LE(rate, 24)
  head.writeUInt32LE(rate * 2, 28)
  head.writeUInt16LE(2, 32)
  head.writeUInt16LE(16, 34)
  head.write('data', 36)
  head.writeUInt32LE(data.byteLength, 40)
  return Buffer.concat([head, Buffer.from(data.buffer)])
}

const RATE = 24000
const clock = (t) => `${Math.floor(t / 60)}:${(t % 60).toFixed(1).padStart(4, '0')}`

if (!existsSync(join(folder, 'film.html'))) {
  note(`There is no film.html in ${folder}.`)
  process.exit(1)
}
mkdirSync(join(out, 'voice'), { recursive: true })
const tmp = join(process.env.TMPDIR ?? '/tmp', `film-${process.pid}`)
mkdirSync(tmp, { recursive: true })
process.on('exit', () => rmSync(tmp, { recursive: true, force: true }))

const { chromium } = createRequire(import.meta.url)(join(BIN, '../lib/node_modules/playwright-core'))
const launch = () => chromium.launch({ executablePath: join(BIN, 'chromium') })
const browser = await launch()
const missing = new Set()
const page = await openFilm(browser, missing)
const film = await page.evaluate(() => (window.FILM && window.stage ? window.stage.open() : null))
if (missing.size > 0) stop([...missing])
if (!film) stop(['the page does not load /kit/film.js or does not call film({...}).'])
const wrong = problems(film.film, film.ids, film.views)
if (wrong.length > 0) stop(wrong)

// The voice. A line said before is kept, so a draft made again only says what changed.
const lines = [film.film.title.say, ...film.film.steps.map((s) => s.say)].map((text) => (text ? { text, file: join(out, 'voice', `${createHash('sha256').update(text).digest('hex').slice(0, 16)}.wav`) } : null))
note('Recording the voice.')
await run('python', [join(KIT, 'voice.py')], JSON.stringify(lines.filter(Boolean)))
const voice = lines.map((l) => (l ? samples(l.file) : new Int16Array(0)))
const times = plan(film.film, { words: film.words, voice: voice.map((v) => v.length / RATE) })
await page.evaluate((p) => window.stage.setTimes(p), times)

// The checks: at each step's end, when all of it is on the screen.
const bad = [...times.wrong]
const looks = times.steps.map((s) => s.end - 0.3)
note(`\nThe film is ${times.total.toFixed(0)} seconds.`)
for (const [i, s] of times.steps.entries()) {
  note(`${clock(s.start)} to ${clock(s.end)}  ${s.title ? 'title' : `step ${i} (${s.view})`}`)
  if (s.title) continue
  await page.evaluate((t) => window.stage.at(t), looks[i])
  for (const l of await page.evaluate(() => window.stage.look())) bad.push(`step ${i}: ${l}.`)
}
bad.push(...missing) // what the page asked for since it opened
const longest = Math.min(Number(film.film.longest) || LONGEST, 180)
if (times.total > longest) bad.push(`the film is ${times.total.toFixed(0)} s and may be ${longest} s: take out words or steps.`)

for (const f of readdirSync(out)) if (/^(draft|final)-\d+\.jpg$/.test(f)) rmSync(join(out, f))
/** Four pictures to a sheet, large enough to read. */
async function sheets(name) {
  await run('ffmpeg', ['-v', 'error', '-y', '-i', join(tmp, `${name}%02d.jpg`), '-vf', 'scale=960:-1,tile=2x2:padding=8:color=gray', '-q:v', '3', join(out, `${name}-%d.jpg`)])
  return readdirSync(out).filter((f) => f.startsWith(`${name}-`)).sort().map((f) => join(out, f))
}
for (const [i, t] of looks.entries()) {
  await page.evaluate((x) => window.stage.at(x), t)
  await page.screenshot({ path: join(tmp, `draft${String(i + 1).padStart(2, '0')}.jpg`), type: 'jpeg', quality: 95 })
}
if (!final || bad.length > 0) {
  note(`\nPictures of each step's end, in order, to look at:\n${(await sheets('draft')).join('\n')}`)
  if (bad.length > 0) stop(bad)
  note('\nNothing to fix was found. Look at the pictures, then make the final.')
  process.exit(0)
}

// Every picture, drawn by several browsers and put in order. A moment that
// looks like the one before is not drawn again.
const count = Math.round(times.total * FPS)
const drawn = new Map()
const wanted = []
{
  let last
  for (let i = 0; i < count; i++) {
    const state = await page.evaluate((t) => window.stage.at(t), i / FPS)
    if (state !== last) wanted.push(i)
    last = state
  }
}
note(`\nDrawing ${wanted.length} pictures.`)
const video = join(tmp, 'video.mp4')
const track = new Int16Array(Math.ceil(times.total * RATE))
times.steps.forEach((s, i) => track.set(voice[i].subarray(0, track.length), Math.round(s.voice * RATE)))
writeFileSync(join(tmp, 'voice.wav'), wav(track, RATE))
const ff = spawn(
  join(BIN, 'ffmpeg'),
  ['-v', 'error', '-y', '-f', 'image2pipe', '-c:v', 'mjpeg', '-framerate', String(FPS), '-i', 'pipe:0', '-i', join(tmp, 'voice.wav'),
    '-vf', 'scale=in_range=full:in_color_matrix=bt601:out_range=tv:out_color_matrix=bt709:flags=accurate_rnd+full_chroma_int,format=yuv420p', '-c:v', 'libopenh264', '-profile:v', 'high', '-b:v', '5M', '-maxrate', '10M', '-g', '60', '-allow_skip_frames', '0',
    '-colorspace', 'bt709', '-color_primaries', 'bt709', '-color_trc', 'bt709', '-color_range', 'tv',
    ...(lines.some(Boolean) ? ['-af', 'loudnorm=I=-16:TP=-1.5:LRA=11'] : []), '-c:a', 'aac', '-b:a', '160k', '-ar', '48000', '-ac', '2', '-t', String(count / FPS), '-movflags', '+faststart', video],
  { stdio: ['pipe', 'ignore', 'pipe'] },
)
let ffSaid = ''
ff.stderr.on('data', (b) => (ffSaid += b))
ff.stdin.on('error', () => {})
const ended = once(ff, 'close')

let next = 0
let written = 0
let waiting = []
const ahead = 60 // pictures kept for the encoder, at most
async function draw(p) {
  while (next < wanted.length) {
    const n = next++
    while (n - written > ahead) await new Promise((r) => waiting.push(r))
    await p.evaluate((t) => window.stage.at(t), wanted[n] / FPS)
    drawn.set(n, await p.screenshot({ type: 'jpeg', quality: 97 }))
    waiting.splice(0).forEach((r) => r())
  }
}
async function write() {
  for (; written < wanted.length; written++) {
    while (!drawn.has(written)) await new Promise((r) => waiting.push(r))
    const picture = drawn.get(written)
    drawn.delete(written)
    for (let i = wanted[written]; i < (wanted[written + 1] ?? count); i++) if (!ff.stdin.write(picture)) await Promise.race([once(ff.stdin, 'drain'), ended])
    waiting.splice(0).forEach((r) => r())
  }
  ff.stdin.end()
}
// At most three browsers: a job without a CPU limit sees every core of its
// machine, and each browser takes about 200 MB.
const others = await Promise.all(
  Array.from({ length: Math.min(3, availableParallelism()) - 1 }, async () => {
    const p = await openFilm(await launch(), missing)
    await p.evaluate(() => window.stage.open())
    await p.evaluate((x) => window.stage.setTimes(x), times)
    return p
  }),
)
await Promise.all([write(), ...[page, ...others].map(draw)])
const [code] = await ended
await Promise.all([browser, ...others.map((p) => p.context().browser())].map((b) => b.close()))
if (code !== 0) throw new Error(`the video could not be written: ${ffSaid}`)

// The finished file, as a player finds it.
const info = JSON.parse(await run('ffprobe', ['-v', 'error', '-show_entries', 'format=duration,size:stream=codec_name,profile,width,height,pix_fmt', '-of', 'json', video]))
const pictures = info.streams.find((s) => s.width)
const length = Number(info.format.duration)
if (pictures.codec_name !== 'h264' || pictures.width !== 1920 || pictures.height !== 1080 || pictures.pix_fmt !== 'yuv420p') bad.push(`the file is ${JSON.stringify(pictures)}`)
if (Math.abs(length - times.total) > 0.3) bad.push(`the file is ${length} s, not ${times.total} s`)
if (lines.some(Boolean)) {
  const loud = Number(/max_volume: (-?[\d.]+) dB/.exec(await run('ffmpeg', ['-hide_banner', '-nostats', '-i', video, '-vn', '-af', 'volumedetect', '-f', 'null', '-']))?.[1])
  if (!(loud > -20)) bad.push(`the voice cannot be heard (${loud} dB)`)
}
if (bad.length > 0) throw new Error(`the finished video is wrong: ${bad.join('; ')}`)
for (const [i, t] of looks.entries()) await run('ffmpeg', ['-v', 'error', '-y', '-ss', t.toFixed(2), '-i', video, '-frames:v', '1', '-vf', 'scale=in_color_matrix=bt709:out_color_matrix=bt601:out_range=full', '-q:v', '2', join(tmp, `final${String(i + 1).padStart(2, '0')}.jpg`)])
const seen = await sheets('final')
const file = join(out, `${basename(folder)}.mp4`)
writeFileSync(file, readFileSync(video))
note(`\nThe video is ${file}: ${length.toFixed(0)} seconds, 1920x1080, ${(statSync(file).size / 1e6).toFixed(1)} MB. It took ${Math.round((Date.now() - began) / 1000)} seconds to make.`)
note(`Pictures taken from it, to look at before it is sent:\n${seen.join('\n')}`)
