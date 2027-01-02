import assert from 'node:assert/strict'
import { execFileSync } from 'node:child_process'
import { existsSync, mkdirSync, mkdtempSync, readFileSync, readdirSync, writeFileSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { test } from 'node:test'

const dir = import.meta.dirname
const temp = () => mkdtempSync(join(tmpdir(), 'claude-start-'))

// start runs claude-start.sh as the agent's tmux window would, with a claude
// that logs its arguments one per line (a blank line ends a call) and exits
// with the given statuses in turn, and a bash that does nothing. It returns
// the calls, each a list of arguments.
function start(env = {}, statuses = [0]) {
  const bin = temp()
  const log = join(bin, 'calls')
  const stub = (name, body) => writeFileSync(join(bin, name), `#!/bin/sh\n${body}\n`, { mode: 0o755 })
  stub(
    'claude',
    `n=$(cat ${bin}/n 2>/dev/null || echo 0); echo $((n+1)) >${bin}/n
for a; do printf '%s\\n' "$a" >>${log}; done; echo >>${log}
set -- ${statuses.join(' ')}; shift $n 2>/dev/null; exit \${1:-0}`,
  )
  stub('bash', 'exit 0')
  execFileSync('sh', [join(dir, 'claude-start.sh')], { env: { PATH: `${bin}:${process.env.PATH}`, ...env } })
  return readFileSync(log, 'utf8').split('\n\n').filter(Boolean).map((c) => c.split('\n').filter((l) => l !== ''))
}

const URL = 'http://127.0.0.1:7690/mcp'
const TOOLS = 'mcp__tapas__frames__list_frames,mcp__tapas__frames__get_frame'
const FRAMES_ARGS = [
  '--mcp-config',
  JSON.stringify({ mcpServers: { tapas: { type: 'http', url: URL } } }),
  '--allowedTools',
  TOOLS,
]

test('without the MCP address it runs exactly the command it replaces', () => {
  assert.deepEqual(start({}, [0]), [['--continue']])
  assert.deepEqual(start({ JAVO_MCP_URL: '' }, [1, 0]), [['--continue'], []])
})

test('with the MCP address it adds the tapas server and Frames\' two read tools, no strict flag', () => {
  const calls = start({ JAVO_MCP_URL: URL }, [0])
  assert.deepEqual(calls, [[...FRAMES_ARGS, '--continue']])
  assert.ok(!calls[0].includes('--strict-mcp-config'))
})

test('with the MCP address a new conversation starts with the same flags when there is none to continue', () => {
  assert.deepEqual(start({ JAVO_MCP_URL: URL }, [1, 0]), [[...FRAMES_ARGS, '--continue'], FRAMES_ARGS])
})

test('a URL with characters JSON and the shell care about stays one argument', () => {
  const url = 'http://127.0.0.1:7690/mcp?a="b"&c=$d'
  const [[, cfg]] = start({ JAVO_MCP_URL: url }, [0])
  assert.equal(JSON.parse(cfg).mcpServers.tapas.url, url)
})

// Claude Code reads the skills in .claude/skills of a folder added with
// --add-dir, after the person's own (checked with 2.1.302).
test("it reads the platform's skills, and starts without them where there are none", () => {
  const files = temp()
  mkdirSync(join(files, 'skills', 'demo-video'), { recursive: true })
  const [[flag, dir, ...rest]] = start({ JAVO_FILES_DIR: files, TMPDIR: temp() })
  assert.equal(flag, '--add-dir')
  assert.deepEqual(readdirSync(join(dir, '.claude', 'skills')), ['demo-video'])
  assert.deepEqual(rest, ['--continue'])
  assert.ok(!existsSync(join(files, '.claude')))
})
