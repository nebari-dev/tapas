import assert from 'node:assert/strict'
import { test } from 'node:test'
import extension, { COMMAND, offOf } from './chat-skills.mjs'

const HOME = '/home/user'

// A skill as pi 1.4.0 loads it (core/skills.d.ts, Skill).
const skill = (folder, name) => ({
  name,
  description: `What ${name} does`,
  filePath: `${HOME}/${folder}/SKILL.md`,
  baseDir: `${HOME}/${folder}`,
  sourceInfo: { path: `${HOME}/${folder}/SKILL.md`, source: 'auto', scope: 'user', origin: 'top-level' },
  disableModelInvocation: false,
})

const pdf = skill('.pi/agent/skills/pdf-tools', 'pdf-tools')
const notes = skill('.agents/skills/notes', 'notes')

// pi's extension API, as far as the extension uses it: its command, its
// event handlers and the commands pi lists (skills among them).
function fakePi() {
  const pi = {
    commands: {},
    handlers: {},
    notices: [],
    registerCommand: (name, command) => {
      pi.commands[name] = command
    },
    on: (event, handler) => {
      pi.handlers[event] = handler
    },
    getCommands: () =>
      [pdf, notes].map((s) => ({ name: `skill:${s.name}`, description: s.description, source: 'skill', sourceInfo: s.sourceInfo })),
  }
  return pi
}

const ctx = (pi) => ({ ui: { notify: (message, type) => pi.notices.push({ message, type }) } })

// What pi builds the system prompt from for one run: before_agent_start's
// systemPromptOptions, which handlers change in place (docs/extensions.md).
async function givenToModel(pi) {
  const event = { type: 'before_agent_start', messageType: 'user', prompt: 'hello', systemPromptOptions: { cwd: HOME, skills: [pdf, notes], selectedTools: ['read'] } }
  await pi.handlers.before_agent_start(event, ctx(pi))
  return event.systemPromptOptions.skills.map((s) => s.name)
}

test('a skill that is off is not in what the model is given, from the next message', async () => {
  const pi = fakePi()
  extension(pi, { home: HOME })
  assert.deepEqual(await givenToModel(pi), ['pdf-tools', 'notes'])
  await pi.commands[COMMAND].handler(JSON.stringify(['.pi/agent/skills/pdf-tools']), ctx(pi))
  assert.deepEqual(await givenToModel(pi), ['notes'])
})

test('turning a skill on again gives it back to the model', async () => {
  const pi = fakePi()
  extension(pi, { home: HOME })
  await pi.commands[COMMAND].handler(JSON.stringify(['.pi/agent/skills/pdf-tools', '.agents/skills/notes']), ctx(pi))
  assert.deepEqual(await givenToModel(pi), [])
  await pi.commands[COMMAND].handler('[]', ctx(pi))
  assert.deepEqual(await givenToModel(pi), ['pdf-tools', 'notes'])
})

test('typing a skill that is off does not load it, and says why', async () => {
  const pi = fakePi()
  extension(pi, { home: HOME })
  await pi.commands[COMMAND].handler(JSON.stringify(['.pi/agent/skills/pdf-tools']), ctx(pi))
  assert.deepEqual(await pi.handlers.input({ type: 'input', text: '/skill:pdf-tools read report.pdf', source: 'rpc' }, ctx(pi)), { action: 'handled' })
  assert.match(pi.notices[0].message, /pdf-tools is off/)
  assert.deepEqual(await pi.handlers.input({ type: 'input', text: '/skill:notes', source: 'rpc' }, ctx(pi)), { action: 'continue' })
  assert.deepEqual(await pi.handlers.input({ type: 'input', text: 'hello', source: 'rpc' }, ctx(pi)), { action: 'continue' })
})

test('a list it cannot read turns every skill off until a good one comes', async () => {
  const pi = fakePi()
  extension(pi, { home: HOME })
  await pi.commands[COMMAND].handler('not json', ctx(pi))
  assert.deepEqual(await givenToModel(pi), [])
  assert.deepEqual(await pi.handlers.input({ type: 'input', text: '/skill:notes', source: 'rpc' }, ctx(pi)), { action: 'handled' })
  await pi.commands[COMMAND].handler('[]', ctx(pi))
  assert.deepEqual(await givenToModel(pi), ['pdf-tools', 'notes'])
})

test('reads only home paths that stay in the home', () => {
  assert.deepEqual(offOf('["a/b", "c"]'), new Set(['a/b', 'c']))
  for (const bad of ['', '{}', '"a"', '[1]', '["../etc"]', '["/etc/skills"]', '["a/../../b"]', JSON.stringify(Array(201).fill('a'))]) {
    assert.equal(offOf(bad), undefined, bad)
  }
})
