import assert from 'node:assert/strict'
import { execFileSync, spawn, spawnSync } from 'node:child_process'
import { existsSync, mkdirSync, mkdtempSync, rmSync, writeFileSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { afterEach, beforeEach, test } from 'node:test'

const script = join(import.meta.dirname, 'spare-env.sh')
const skip = spawnSync('sh', ['-c', 'command -v flock']).status !== 0 && 'needs flock (Linux)'

let root, env, cache, dir
beforeEach(() => {
  root = mkdtempSync(join(tmpdir(), 'spare-env-'))
  dir = join(root, 'home/.javo/envs/abc')
  cache = join(root, 'home/.javo/pixi-cache/pkgs')
  for (const d of [dir, join(cache, 'ffmpeg-8-h1'), join(cache, 'old-1-h2'), join(cache, 'numpy-2-h3'), join(root, 'act')]) mkdirSync(d, { recursive: true })
  writeFileSync(join(dir, 'pixi.lock'), 'packages:\n- conda: https://x.example/linux-64/ffmpeg-8-h1.conda\n- conda: https://x.example/noarch/old-1-h2.tar.bz2\n')
  writeFileSync(join(dir, '.ready'), '')
  writeFileSync(join(root, 'act/activate.sh'), `. ${dir}/activate.sh\n`)
})
afterEach(() => rmSync(root, { recursive: true }))

// least is the share of the volume that has to be free, in percent: 101 is
// a full home, 0 one with room.
const vars = (least) => ({ PATH: process.env.PATH, JAVO_ENV_DIR: join(root, 'act'), TAPAS_HOME_LEAST_FREE: String(least) })
const run = (least, ...command) => spawnSync('sh', [script, 'run', ...command], { env: vars(least), encoding: 'utf8' })

test('keeps the environment while the home has room', { skip }, () => {
  assert.equal(run(0, 'echo', 'hello').stdout, 'hello\n')
  assert.ok(existsSync(join(dir, '.ready')))
})

test('removes it and its packages from a full home, and nothing else', { skip }, () => {
  const r = run(101, 'sh', '-c', 'echo drawn; exit 7')
  assert.deepEqual([r.status, r.stdout, r.stderr], [7, 'drawn\n', ''])
  assert.deepEqual([dir, join(cache, 'ffmpeg-8-h1'), join(cache, 'old-1-h2')].filter(existsSync), [])
  assert.ok(existsSync(join(cache, 'numpy-2-h3')))
})

test('leaves it to another run that is still using it', { skip }, () => {
  assert.equal(run(101, 'sh', script, 'run', 'true').status, 0)
  assert.ok(!existsSync(dir), 'the last one removes it')
  mkdirSync(dir)
  execFileSync('flock', ['-s', `${dir}.lock`, 'sh', script, 'run', 'true'], { env: vars(101) })
  assert.ok(existsSync(dir))
})

test('tells the command to stop, and waits for it', { skip }, async () => {
  const p = spawn('sh', [script, 'run', 'sh', '-c', 'trap "echo bye; exit 3" TERM; echo up; while :; do sleep 0.1; done'], { env: vars(0) })
  let out = ''
  p.stdout.on('data', (d) => (out += d) === 'up\n' && p.kill('SIGTERM'))
  assert.equal(await new Promise((done) => p.on('close', done)), 3)
  assert.equal(out, 'up\nbye\n')
})

test('a failed install leaves nothing in a full home', { skip }, () => {
  execFileSync('sh', [script, 'tidy', dir], { env: vars(101) })
  assert.ok(!existsSync(dir))
})

test('never removes a folder that is not an environment of a home', { skip }, () => {
  execFileSync('sh', [script, 'tidy', join(root, 'act')], { env: vars(101) })
  execFileSync('sh', [script, 'tidy', ''], { env: vars(101) })
  assert.ok(existsSync(join(root, 'act')))
})
