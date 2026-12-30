import assert from 'node:assert/strict'
import { chmodSync, mkdirSync, mkdtempSync, readFileSync, realpathSync, symlinkSync, writeFileSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { test } from 'node:test'
import extension, { COMMAND, foldersOf, lock, lockedEnv } from './chat-open.mjs'

const OWN = 'project/channels/c1'

// A home with a project, an app's folder and private files, a stand-in for
// javo-sandbox that runs what follows --, or refuses, and the gateway.
function setup({ locks = true, reachable = true, answers = {} } = {}) {
  const root = realpathSync(mkdtempSync(join(tmpdir(), 'open-')))
  const home = join(root, 'home')
  for (const d of ['project', 'free', 'videos/src', 'taxes', '.pi/agent', 'chat-uploads/c1', 'chat-uploads/c2']) mkdirSync(join(home, d), { recursive: true })
  for (const f of ['project/a.txt', 'videos/app.py', 'free/app.py', 'taxes/2025.txt', 'chat-uploads/c1/clip.mp4', 'chat-uploads/c2/other.txt']) writeFileSync(join(home, f), `in ${f}`)
  symlinkSync(join(home, 'taxes'), join(home, 'project/link'))
  mkdirSync(join(root, 'files/bin'), { recursive: true })
  const sandbox = join(root, 'files/bin/javo-sandbox')
  writeFileSync(sandbox, `#!/bin/sh\necho "$@" >> ${root}/ran\n${locks ? 'while [ "$1" != -- ]; do shift; done; shift; exec "$@"' : 'exit 125'}\n`)
  chmodSync(sandbox, 0o755)
  const said = []
  const asked = []
  const opened = new Set()
  const get = async (url, o = {}) => {
    if (!reachable) throw new Error('no gateway')
    const body = JSON.parse(o.body)
    if (new URL(url).pathname === '/api/chat/open') {
      // As internal/gateway/confine: the app in videos opens once it is held to its folder, no other file does.
      asked.push(body)
      const folders = ['chat-uploads/c1', OWN, ...opened]
      const isPrivate = Boolean(body.file && !folders.some((d) => body.file === d || body.file.startsWith(`${d}/`)))
      if (isPrivate) said.push('open')
      return new Response(JSON.stringify({ private: isPrivate, project: OWN, folders: isPrivate ? [] : folders, ...answers }))
    }
    said.push(body.what)
    return new Response(null, { status: 204 })
  }
  const on = {}
  const tools = {}
  const ran = []
  // As pi's own: the session's folder, which a call brings, goes before the one it was made with.
  const def = (name) => (dir, o) => ({ name, execute: (_id, _args, _signal, _update, ctx) => (ran.push([name, Boolean(o?.operations), ctx?.cwd || dir]), o?.operations) })
  const sdk = {
    createLocalBashOperations: () => ({ exec: async (command, dir, o) => ({ command, dir, env: o.env }) }),
    createBashToolDefinition: def('bash'), createReadToolDefinition: def('read'), createEditToolDefinition: def('edit'), createWriteToolDefinition: def('write'),
  }
  let command
  const pi = { on: (e, h) => (on[e] = h), registerTool: (t) => (tools[t.name] = t), registerCommand: (n, c) => (assert.equal(n, COMMAND), (command = c.handler)) }
  const env = { JAVO_API_URL: 'http://127.0.0.1:7690', JAVO_FILES_DIR: join(root, 'files'), SSH_AUTH_SOCK: '/run/s', PATH: process.env.PATH }
  extension(pi, { sdk, home, cwd: join(home, 'project'), env, get })
  return {
    home, own: join(home, OWN), on, tools, ran, said, asked, holds: (app) => opened.add(app), stop: () => (reachable = false), set: (a) => command(a), call: (toolName, input = {}) => on.tool_call({ toolName, input }),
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
  x.holds('videos')
  await x.set('on c1 7')
  for (const [name, input] of [
    ['bash', { command: 'ls' }], ['write', { path: 'new/c.txt' }], ['read', { path: 'a.txt' }], ['read', { path: '~/videos/app.py' }], ['edit', { path: `${x.home}/videos/src/new/b.py` }],
    ['read', { path: `${x.home}/chat-uploads/c1/clip.mp4` }], ['ask_person', {}], ['send_files', { paths: [`${OWN}/a.txt`, 'videos/app.py'] }],
    // The gateway sees these itself.
    ['mcp__tapas__propose_plan', {}], ['mcp__tapas__gcalendar__list_events', {}],
  ]) assert.equal(await x.call(name, input), undefined, name)
  assert.deepEqual(x.said, [])
  const ctx = { cwd: join(x.home, 'project') }
  await x.tools.bash.execute('1', {}, undefined, undefined, ctx)
  await x.tools.read.execute('2', {}, undefined, undefined, ctx)
  assert.deepEqual(x.ran, [['bash', true, x.own], ['read', true, x.own]])
})

test('an app opens to the shell once the platform holds it to its folder, which naming it does not do', async () => {
  const x = await setup()
  await x.set('on c1 7')
  const locked = async () => (await (await x.tools.bash.execute()).exec('true', '/', {})).command
  assert.ok(!(await locked()).includes(`${x.home}/videos`))
  await x.call('bash', { command: 'cat ~/videos/app.py' })
  assert.deepEqual(x.asked.at(-1), { conversation: 'c1' })
  assert.ok(!(await locked()).includes(`${x.home}/videos`))
  x.holds('videos')
  await x.call('bash', { command: 'ls' })
  const line = await locked()
  assert.ok(line.includes(`'--rw' '${x.home}/videos'`))
  assert.ok(line.includes(`'--mark' '7'`))
  // Nor do the person's other chats' files, which are in the project.
  for (const p of ['project', 'free', 'taxes']) assert.ok(!line.includes(`'--rw' '${x.home}/${p}'`), p)
  assert.deepEqual(x.said, [])
})

test('anything else is said before it runs, and then held back no more', async () => {
  for (const [name, input, what] of [
    ['read', { path: '~/taxes/2025.txt' }, 'open'], ['read', { path: '../../../taxes/2025.txt' }, 'open'], ['read', { path: '~/free/app.py' }, 'open'], ['read', { path: '~/videos/app.py' }, 'open'],
    ['read', { path: '~/project/a.txt' }, 'open'], ['read', { path: '~/project/channels/c2/a.txt' }, 'open'],
    ['read', { path: '~/chat-uploads/c2/other.txt' }, 'open'], ['read', { path: '~/.pi/agent/models.json' }, 'open'], ['write', { path: '/etc/x' }, 'files'], ['edit', {}, 'files'],
    ['read', { path: '~' }, 'files'], ['read', { path: 'link/2025.txt' }, 'files'],
    ['send_files', { paths: [`${OWN}/a.txt`, 'taxes/2025.txt'] }, 'open'], ['send_files', {}, 'files'], ['send_files', { paths: [] }, 'files'],
    ['mcp__mine__search', {}, 'tools'], ['codemode', {}, 'tools'], ['grep', {}, 'tools'],
  ]) {
    const x = await setup()
    await x.set('on c1 7')
    symlinkSync(join(x.home, 'taxes'), join(x.own, 'link'))
    assert.equal(await x.call(name, input), undefined, name)
    assert.deepEqual(x.said, [what], `${name} ${JSON.stringify(input)}`)
    await x.tools.bash.execute()
    assert.deepEqual(x.ran, [['bash', false, x.own]])
    await x.call('bash', { command: 'cat ~/taxes/2025.txt' })
    assert.equal(x.said.length, 1)
  }
})

test('what cannot be said is not run, and pi stays held back', async () => {
  const x = await setup()
  await x.set('on c1 7')
  x.stop()
  for (const [name, input] of [['read', { path: '~/taxes/2025.txt' }], ['mcp__mine__search'], ['bash', { command: 'ls' }]]) assert.equal((await x.call(name, input)).block, true, name)
  await x.tools.bash.execute()
  assert.deepEqual(x.ran, [['bash', true, x.own]])
})

test('calls at the same time do not free one another before the gateway knows', async () => {
  const x = await setup()
  await x.set('on c1 7')
  await Promise.all([x.call('bash', { command: 'ls' }), x.call('read', { path: '~/taxes/2025.txt' }), x.call('bash', { command: 'ls ~/videos' })])
  assert.deepEqual(x.said, ['open'])
})

test("a connector's answer frees the shell only once the gateway was told", async () => {
  const x = await setup()
  await x.set('on c1 7')
  await x.on.tool_result({ toolName: 'mcp__tapas__propose_plan' })
  assert.deepEqual(x.said, [])
  await x.on.tool_result({ toolName: 'mcp__tapas__gcalendar__list_events' })
  assert.equal(x.said.length, 1)
  await x.tools.bash.execute()
  assert.deepEqual(x.ran, [['bash', false, x.own]])
})

test('where nothing can be locked in, the shell and files are said first', async () => {
  for (const [o, args] of [[{ locks: false }, 'on c1 7'], [{}, 'on'], [{}, 'on ../x 7'], [{}, 'on c1'], [{}, 'on c1 0'], [{ answers: { folders: ['chat-uploads/c1'] } }, 'on c1 7']]) {
    const x = await setup(o)
    await x.set(args)
    assert.equal(await x.call('ask_person'), undefined)
    assert.deepEqual(x.said, [], args)
    await x.call('bash', { command: 'ls' })
    assert.deepEqual(x.said, ['files'], args)
    // pi's own tools are left, which the gateway knows of.
    assert.deepEqual(Object.keys(x.tools), [])
  }
  const x = await setup({ reachable: false })
  await x.set('on c1 7')
  assert.equal((await x.call('bash', { command: 'ls' })).block, true)
})

test('only plain folders of the home are opened, never the home, a hidden one or a link', async () => {
  const { home } = await setup()
  assert.deepEqual(foldersOf(home, ['project', 'videos', 'videos', '.', '', '.pi/agent', 'project/link', '../x', 'none', 'videos/app.py']), [join(home, 'project'), join(home, 'videos')])
  const line = lock({ home, folders: [join(home, 'project')], scratch: '/tmp/s', mark: 7, env: {}, exists: () => true })
  assert.equal(line[0], '/opt/javo/bin/javo-sandbox')
  assert.ok(line.includes('--no-unix-sockets'))
  for (const p of [home, join(home, '.pi'), '/tmp', '/scratch', join(home, '.ssh'), '/dev', '/dev/shm', '/proc']) assert.ok(!line.includes(p) || line[line.indexOf(p) - 1] === '--no-links-under', p)
  const env = lockedEnv({ SSH_AUTH_SOCK: '/run/s', CONDA_ENVS_PATH: '/scratch/conda', A: 'b' }, '/tmp/s')
  assert.deepEqual([env.SSH_AUTH_SOCK, env.CONDA_ENVS_PATH, env.A, env.TMPDIR], [undefined, '/tmp/s/conda', 'b', '/tmp/s'])
})

test('the file and shell tools go through the lock, in the folder of the conversation', async () => {
  const x = await setup()
  await x.set('on c1 7')
  const [read, edit, write, bash] = await Promise.all(['read', 'edit', 'write', 'bash'].map((n) => x.tools[n].execute()))
  const f = join(x.own, "it's new.txt")
  await write.mkdir(join(x.own, 'd'))
  await write.writeFile(f, 'hello')
  assert.equal(String(await read.readFile(f)), 'hello')
  await edit.access(f)
  await assert.rejects(read.access(join(x.own, 'none')))
  const { command, dir, env } = await bash.exec(`echo 'it'`, x.home, {})
  assert.match(command, /^exec '.*javo-sandbox' .*'--' 'bash' '-c' 'echo '\\''it'\\'''$/)
  assert.deepEqual([env.SSH_AUTH_SOCK, env.TAPAS_OPEN_FOLDERS, dir], [undefined, `${x.home}/chat-uploads/c1 ${x.own}`, x.own])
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
  await x.set('on c1 7')
  const o = options()
  x.on.before_agent_start({ systemPromptOptions: o })
  assert.deepEqual(o.contextFiles.map((f) => f.path), ['/home/AGENTS.md'])
  assert.deepEqual([o.customPrompt, o.appendSystemPrompt, o.skills], [undefined, '', []])
  assert.match(o.sections.channel, /Slack channel/)
  assert.ok(o.sections.channel.includes(x.own))
})
