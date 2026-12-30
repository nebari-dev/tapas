import assert from 'node:assert/strict'
import { chmodSync, mkdirSync, mkdtempSync, readFileSync, realpathSync, symlinkSync, writeFileSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { test } from 'node:test'
import extension, { COMMAND, foldersOf, lock, lockedEnv } from './chat-open.mjs'

// A home with a project, an app's folder and private files, a stand-in for
// javo-sandbox that runs what follows --, or refuses, and the gateway.
function setup({ locks = true, reachable = true, cwd } = {}) {
  const root = realpathSync(mkdtempSync(join(tmpdir(), 'open-')))
  const home = join(root, 'home')
  for (const d of ['project', 'videos/src', 'taxes', '.pi/agent', 'chat-uploads/c1', 'chat-uploads/c2']) mkdirSync(join(home, d), { recursive: true })
  for (const f of ['project/a.txt', 'videos/app.py', 'taxes/2025.txt', 'chat-uploads/c1/clip.mp4', 'chat-uploads/c2/other.txt']) writeFileSync(join(home, f), `in ${f}`)
  symlinkSync(join(home, 'taxes'), join(home, 'project/link'))
  mkdirSync(join(root, 'files/bin'), { recursive: true })
  const sandbox = join(root, 'files/bin/javo-sandbox')
  writeFileSync(sandbox, `#!/bin/sh\necho "$@" >> ${root}/ran\n${locks ? 'while [ "$1" != -- ]; do shift; done; shift; exec "$@"' : 'exit 125'}\n`)
  chmodSync(sandbox, 0o755)
  const said = []
  const get = async (url, o = {}) => {
    if (!reachable) throw new Error('no gateway')
    if (new URL(url).pathname === '/api/workspaces') return new Response(JSON.stringify({ items: [{ file: 'videos/app.py' }, { file: '' }, { file: 'top.ipynb' }, { file: '.pi/agent' }, { file: 'project/link' }, { file: 'taxes/app.py', source: { repo: 'x' } }] }))
    said.push([o.method, new URL(url).pathname, JSON.parse(o.body).what])
    return new Response(null, { status: 204 })
  }
  const on = {}
  const tools = {}
  const ran = []
  const def = (name) => (_cwd, o) => ({ name, execute: () => (ran.push([name, Boolean(o?.operations)]), o?.operations) })
  const sdk = {
    createLocalBashOperations: () => ({ exec: async (command, _cwd, o) => ({ command, env: o.env }) }),
    createBashToolDefinition: def('bash'), createReadToolDefinition: def('read'), createEditToolDefinition: def('edit'), createWriteToolDefinition: def('write'),
  }
  let command
  const pi = { on: (e, h) => (on[e] = h), registerTool: (t) => (tools[t.name] = t), registerCommand: (n, c) => (assert.equal(n, COMMAND), (command = c.handler)) }
  const env = { JAVO_API_URL: 'http://127.0.0.1:7690', JAVO_FILES_DIR: join(root, 'files'), SSH_AUTH_SOCK: '/run/s', PATH: process.env.PATH }
  extension(pi, { sdk, home, cwd: cwd === 'home' ? home : join(home, 'project'), env, get })
  return {
    home, on, tools, ran, said, set: (a) => command(a), call: (toolName, input = {}) => on.tool_call({ toolName, input }),
    locks: () => readFileSync(join(root, 'ran'), 'utf8'),
  }
}

test('off, nothing is held back and pi keeps its own tools', async () => {
  const x = await setup()
  assert.equal(await x.call('bash', { command: 'cat ~/taxes/2025.txt' }), undefined)
  await x.set('off')
  assert.equal(await x.call('anything'), undefined)
  assert.deepEqual([x.said, Object.keys(x.tools)], [[], []])
})

test('work on apps and questions says nothing, and runs held back', async () => {
  const x = await setup()
  await x.set('on c1')
  for (const [name, input] of [
    ['bash', { command: 'ls' }], ['read', { path: 'a.txt' }], ['read', { path: '~/videos/app.py' }], ['edit', { path: `${x.home}/videos/src/new/b.py` }],
    ['write', { path: 'new/c.txt' }], ['read', { path: `${x.home}/chat-uploads/c1/clip.mp4` }], ['ask_person', {}], ['send_files', { paths: ['project/a.txt'] }],
    // The gateway sees these itself.
    ['mcp__tapas__propose_plan', {}], ['mcp__tapas__gcalendar__list_events', {}],
  ]) assert.equal(await x.call(name, input), undefined, name)
  assert.deepEqual(x.said, [])
  await x.tools.bash.execute()
  await x.tools.read.execute()
  assert.deepEqual(x.ran, [['bash', true], ['read', true]])
})

test('anything else is said before it runs, and then held back no more', async () => {
  for (const [name, input, what] of [
    ['read', { path: '~/taxes/2025.txt' }, 'files'], ['read', { path: '../taxes/2025.txt' }, 'files'], ['read', { path: 'link/2025.txt' }, 'files'],
    ['read', { path: '~/chat-uploads/c2/other.txt' }, 'files'], ['read', { path: '~/.pi/agent/models.json' }, 'files'], ['write', { path: '/etc/x' }, 'files'], ['edit', {}, 'files'],
    ['send_files', { paths: ['project/a.txt', 'taxes/2025.txt'] }, 'files'], ['send_files', {}, 'files'],
    ['mcp__mine__search', {}, 'tools'], ['codemode', {}, 'tools'], ['grep', {}, 'tools'],
  ]) {
    const x = await setup()
    await x.set('on c1')
    assert.equal(await x.call(name, input), undefined, name)
    assert.deepEqual(x.said, [['POST', '/api/chat/private', what]], name)
    await x.tools.bash.execute()
    assert.deepEqual(x.ran, [['bash', false]])
    await x.call('bash', { command: 'cat ~/taxes/2025.txt' })
    assert.equal(x.said.length, 1)
  }
})

test('what cannot be said is not run, and pi stays held back', async () => {
  const x = await setup({ reachable: false })
  await x.set('on c1')
  assert.equal((await x.call('read', { path: '~/taxes/2025.txt' })).block, true)
  assert.equal((await x.call('mcp__mine__search')).block, true)
  assert.equal(await x.call('bash'), undefined)
  await x.tools.bash.execute()
  assert.deepEqual(x.ran, [['bash', true]])
})

test("a connector's answer frees the shell only once the gateway was told", async () => {
  const x = await setup()
  await x.set('on c1')
  await x.on.tool_result({ toolName: 'mcp__tapas__propose_plan' })
  assert.deepEqual(x.said, [])
  await x.on.tool_result({ toolName: 'mcp__tapas__gcalendar__list_events' })
  assert.equal(x.said.length, 1)
  await x.tools.bash.execute()
  assert.deepEqual(x.ran, [['bash', false]])
})

test('where nothing can be locked in, the shell and files are said first', async () => {
  for (const [o, args] of [[{ locks: false }, 'on c1'], [{}, 'on'], [{}, 'on ../x']]) {
    const x = await setup(o)
    await x.set(args)
    assert.equal(await x.call('ask_person'), undefined)
    assert.deepEqual(x.said, [], args)
    await x.call('bash', { command: 'ls' })
    assert.deepEqual(x.said, [['POST', '/api/chat/private', 'files']], args)
  }
})

test('only plain folders of the home are opened, never the home, a hidden one or a link', async () => {
  const { home } = await setup()
  const apps = [{ file: 'videos/app.py' }, { file: 'videos' }, { file: '' }, { file: 'top.ipynb' }, { file: '.pi/agent' }, { file: 'project/link' }, { file: '../x' }, {}]
  assert.deepEqual(foldersOf({ home, cwd: join(home, 'project'), apps, id: 'c1' }), [join(home, 'project'), join(home, 'videos'), join(home, 'chat-uploads/c1')])
  assert.deepEqual(foldersOf({ home, cwd: home, apps: undefined, id: 'none' }), [])
  const line = lock({ home, folders: [join(home, 'project')], scratch: '/tmp/s', env: {}, exists: () => true })
  assert.equal(line[0], '/opt/javo/bin/javo-sandbox')
  assert.ok(line.includes('--no-unix-sockets'))
  for (const p of [home, join(home, '.pi'), '/tmp', '/scratch', join(home, '.ssh')]) assert.ok(!line.includes(p) || line[line.indexOf(p) - 1] === '--no-links-under', p)
  const env = lockedEnv({ SSH_AUTH_SOCK: '/run/s', CONDA_ENVS_PATH: '/scratch/conda', A: 'b' }, '/tmp/s')
  assert.deepEqual([env.SSH_AUTH_SOCK, env.CONDA_ENVS_PATH, env.A, env.TMPDIR], [undefined, '/tmp/s/conda', 'b', '/tmp/s'])
})

test('the file and shell tools go through the lock', async () => {
  const x = await setup()
  await x.set('on c1')
  const [read, edit, write, bash] = await Promise.all(['read', 'edit', 'write', 'bash'].map((n) => x.tools[n].execute()))
  const f = join(x.home, "project/it's new.txt")
  await write.mkdir(join(x.home, 'project/d'))
  await write.writeFile(f, 'hello')
  assert.equal(String(await read.readFile(f)), 'hello')
  await edit.access(f)
  await assert.rejects(read.access(join(x.home, 'project/none')))
  const { command, env } = await bash.exec(`echo 'it'`, x.home, {})
  assert.match(command, /^exec '.*javo-sandbox' .*'--' 'bash' '-c' 'echo '\\''it'\\'''$/)
  assert.equal(env.SSH_AUTH_SOCK, undefined)
  assert.equal(x.locks().split('\n').filter((l) => l.includes('--no-links-under')).length, 6)
})

test("while held back, pi is told nothing of the person's own instructions", async () => {
  const x = await setup()
  const options = () => ({
    sections: {}, customPrompt: 'mine', appendSystemPrompt: 'mine',
    contextFiles: [{ path: '/home/AGENTS.md' }, { path: join(x.home, 'AGENTS.md') }, { path: join(x.home, 'project/AGENTS.md') }, { path: 7 }],
    skills: [{ filePath: join(x.home, '.pi/agent/skills/s/SKILL.md') }],
  })
  const before = options()
  x.on.before_agent_start({ systemPromptOptions: before })
  assert.deepEqual(before, options())
  await x.set('on c1')
  const o = options()
  x.on.before_agent_start({ systemPromptOptions: o })
  assert.deepEqual(o.contextFiles.map((f) => f.path), ['/home/AGENTS.md', join(x.home, 'project/AGENTS.md')])
  assert.deepEqual([o.customPrompt, o.appendSystemPrompt, o.skills], [undefined, '', []])
  assert.match(o.sections.channel, /Slack channel/)
})
