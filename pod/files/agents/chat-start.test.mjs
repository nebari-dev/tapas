import assert from 'node:assert/strict'
import { execFileSync } from 'node:child_process'
import { existsSync, mkdtempSync, readFileSync, writeFileSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { test } from 'node:test'

const dir = import.meta.dirname
const temp = () => mkdtempSync(join(tmpdir(), 'chat-start-'))

// start runs chat-start.sh as the chat template does, with node running this
// folder's pi-setup.mjs in place of the image's and a javo in the
// environment's folder that only logs its arguments. It returns them.
function start(home, args, env = {}, script = 'chat-start.sh') {
  const bin = temp()
  const envDir = temp()
  const log = join(envDir, 'calls')
  const stub = (path, body) => writeFileSync(path, `#!/bin/sh\n${body}\n`, { mode: 0o755 })
  stub(join(bin, 'node'), `a=$1; shift; [ "$a" = /opt/javo/agents/pi-setup.mjs ] && a=${join(dir, 'pi-setup.mjs')}; exec ${process.execPath} "$a" "$@"`)
  stub(join(envDir, 'javo'), `for a; do printf '[%s]' "$a"; done >>${log}`)
  execFileSync('sh', [join(dir, script), ...args], {
    env: { PATH: `${bin}:${process.env.PATH}`, HOME: home, JAVO_ENV_DIR: envDir, ...env },
  })
  return readFileSync(log, 'utf8')
}

test('runs the bridge from the environment with the arguments given', () => {
  assert.equal(
    start(temp(), ['--listen=0.0.0.0:7681', '--dir=/home/user']),
    '[chat-bridge][--pi-extension=/opt/javo/agents/chat-results.mjs][--pi-extension=/opt/javo/agents/chat-connectors.mjs][--pi-extension=/opt/javo/agents/chat-commands.mjs][--pi-extension=/opt/javo/agents/chat-style.mjs][--pi-extension=/opt/javo/agents/chat-ask.mjs][--pi-extension=/opt/javo/agents/chat-tell.mjs][--pi-extension=/opt/javo/agents/chat-doing.mjs][--pi-public-extension=/opt/javo/agents/chat-public.mjs][--pi-prompt-template=/opt/javo/agents/chat-prompts][--listen=0.0.0.0:7681][--dir=/home/user]',
  )
})

test('in a channel pi has only the extensions of a channel', () => {
  assert.equal(
    start(temp(), ['--listen=0.0.0.0:7681'], {}, 'channel-start.sh'),
    '[chat-bridge][--pi-extension=/opt/javo/agents/chat-channel.mjs][--pi-extension=/opt/javo/agents/chat-tell.mjs][--pi-extension=/opt/javo/agents/chat-doing.mjs][--listen=0.0.0.0:7681]',
  )
})

test("points pi at the app's model before the bridge starts pi", () => {
  const home = temp()
  start(home, [], { JAVO_AGENT_MODE: 'platform', JAVO_AGENT_MODEL: 'admin/model', JAVO_AGENT_BASE_URL: 'http://127.0.0.1:7690/model' })
  const models = JSON.parse(readFileSync(join(home, '.pi', 'agent', 'models.json'), 'utf8'))
  assert.equal(models.providers.javo.baseUrl, 'http://127.0.0.1:7690/model')
  assert.equal(models.providers.javo.models[0].id, 'admin/model')
})

test('asks Tapas to hold a write that needs approval until the person decides', () => {
  const home = temp()
  start(home, [], { JAVO_AGENT_MODE: 'platform', JAVO_AGENT_MODEL: 'admin/model', JAVO_AGENT_BASE_URL: 'http://127.0.0.1:7690/model' })
  const mcp = JSON.parse(readFileSync(join(home, '.pi', 'agent', 'mcp.json'), 'utf8'))
  assert.deepEqual(mcp.mcpServers.tapas.headers, { 'X-Javo-Hold': 'approval' })
})

test('leaves pi to its own sign-in when the app has no model', () => {
  const home = temp()
  start(home, [])
  assert.equal(existsSync(join(home, '.pi', 'agent', 'models.json')), false)
})
