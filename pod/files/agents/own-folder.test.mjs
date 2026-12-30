import assert from 'node:assert/strict'
import { execFileSync, spawnSync } from 'node:child_process'
import { copyFileSync, mkdirSync, mkdtempSync, readFileSync, writeFileSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { test } from 'node:test'

// pod returns a copy of the script beside a javo-sandbox that only records
// what it was asked, and what it recorded.
function pod() {
  const opt = mkdtempSync(join(tmpdir(), 'own-folder-'))
  mkdirSync(join(opt, 'agents'))
  mkdirSync(join(opt, 'bin'))
  const script = join(opt, 'agents', 'own-folder.sh')
  copyFileSync(join(import.meta.dirname, 'own-folder.sh'), script)
  const calls = join(opt, 'calls')
  writeFileSync(join(opt, 'bin', 'javo-sandbox'), `#!/bin/sh\nfor a; do printf '%s\\n' "$a"; done > ${calls}\n`, { mode: 0o755 })
  return { script, argv: () => readFileSync(calls, 'utf8').split('\n').slice(0, -1) }
}

test('an app is held to its folder, and none of the rest of the home', () => {
  const { script, argv } = pod()
  const home = '/nowhere/user'
  execFileSync(script, [home, `${home}/agents/it's plain`, '--rw', '/var/x', '--', 'sh', '-c', 'echo "a b"', '--rw', '/'])
  const got = argv()
  const sep = got.indexOf('--')
  assert.deepEqual(got.slice(sep + 1), ['sh', '-c', 'echo "a b"', '--rw', '/'])
  const grants = got.slice(0, sep)
  assert.deepEqual(grants.slice(0, 4), ['--no-links-under', home, '--rw', `${home}/agents/it's plain`])
  assert.ok(grants.join(' ').includes('--rw /var/x'))
  // Of the home, only the folder: neither the agents' state nor a key.
  assert.deepEqual(grants.filter((a) => a.startsWith(home)), [home, `${home}/agents/it's plain`])
  for (const root of ['/', '/home']) assert.ok(!grants.includes(root), root)
})

test('without a command it runs nothing', () => {
  const { script } = pod()
  assert.equal(spawnSync(script, ['/nowhere/user', '/nowhere/user/a']).status, 125)
})
