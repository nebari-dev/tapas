import assert from 'node:assert/strict'
import { test } from 'node:test'
import extension, { COMMAND, ENTRY, recordOf } from './chat-commands.mjs'

// pi's extension API, as far as the extension uses it: the command it
// registers and the entries it appends to the session.
function fakePi() {
  const pi = {
    commands: {},
    entries: [],
    registerCommand: (name, command) => {
      pi.commands[name] = command
    },
    appendEntry: (customType, data) => {
      pi.entries.push({ customType, data })
    },
  }
  return pi
}

test('keeps a command as it was typed, with its note, in the session', async () => {
  const pi = fakePi()
  extension(pi)
  await pi.commands[COMMAND].handler(JSON.stringify({ text: '/compact keep the plan', note: 'Compacted the conversation.', at: 1765640000000 }))
  assert.deepEqual(pi.entries, [{ customType: ENTRY, data: { text: '/compact keep the plan', note: 'Compacted the conversation.', at: 1765640000000 } }])
})

test('keeps a prompt command as typed, without a note', async () => {
  const pi = fakePi()
  extension(pi)
  await pi.commands[COMMAND].handler(JSON.stringify({ text: '/frame Roadmap', typed: true, at: 1765640000000 }))
  assert.deepEqual(pi.entries, [{ customType: ENTRY, data: { text: '/frame Roadmap', typed: true, at: 1765640000000 } }])
})

test('drops a record that is not one', async () => {
  const pi = fakePi()
  extension(pi)
  for (const args of ['', 'not json', '{}', '{"text":"hello","at":1}', '{"text":"/x"}', '{"text":"/x","at":"soon"}', JSON.stringify({ text: '/' + 'x'.repeat(100_001), at: 1 })]) {
    await pi.commands[COMMAND].handler(args)
  }
  assert.deepEqual(pi.entries, [])
})

test('keeps only the fields it knows', () => {
  assert.deepEqual(recordOf(JSON.stringify({ text: '/name Plan', note: 'Named it.', at: 5, extra: 'x', typed: 'yes' })), { text: '/name Plan', note: 'Named it.', at: 5 })
})
