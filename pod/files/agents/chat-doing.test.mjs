import assert from 'node:assert/strict'
import { test } from 'node:test'
import extension, { FIELD } from './chat-doing.mjs'

// pi is a stand-in for pi 1.4.0's extension API: run calls the handlers of an event.
function pi() {
  const on = {}
  extension({ on: (name, h) => (on[name] = h) })
  return (name, event) => on[name](event)
}

const strict = { type: 'object', additionalProperties: false, required: ['x'], properties: { x: { type: 'string' } } }
const payload = (...tools) => ({ model: 'm', tools: tools.map(([name, parameters]) => ({ type: 'function', function: { name, parameters } })) })
const call = (name, args) => ({ role: 'assistant', content: [{ type: 'text', text: 'hm' }, { type: 'toolCall', id: 'c1', name, arguments: args }] })

test('every tool the model is offered asks for the words, and its own schema stays as it was', () => {
  const run = pi()
  const before = structuredClone(strict)
  const out = run('before_provider_request', { payload: payload(['bash', strict], ['mcp__tapas__gcalendar__list_events', { type: 'object' }]) })
  for (const t of out.tools) {
    assert.equal(t.function.parameters.required[0], FIELD, t.function.name)
    assert.equal(t.function.parameters.properties[FIELD].type, 'string')
  }
  assert.deepEqual(out.tools[0].function.parameters.required, [FIELD, 'x'])
  assert.deepEqual(strict, before)
  // The same each time, so the model's prompt cache holds.
  assert.deepEqual(run('before_provider_request', { payload: payload(['bash', strict]) }).tools[0], out.tools[0])
})

test('a request with no tools, such as a summary, is sent as it is', () => {
  const p = { model: 'm', messages: [] }
  assert.deepEqual(pi()('before_provider_request', { payload: p }), p)
})

test('the words are gone before the tool runs, and the model still sees that it gave them', () => {
  const run = pi()
  run('before_provider_request', { payload: payload(['bash', strict]) })
  const { message } = run('message_end', { message: call('bash', { [FIELD]: 'Listing the files', x: '1' }) })
  assert.deepEqual(message.content[1].arguments, { x: '1' })
  const { messages } = run('context', { messages: [{ role: 'user', content: 'hi' }, message] })
  assert.deepEqual(messages[1].content[1].arguments, { [FIELD]: 'Listing the files', x: '1' })
})

test('a tool that has a field of that name itself keeps it', () => {
  const run = pi()
  const own = { type: 'object', properties: { [FIELD]: { type: 'number' } } }
  const out = run('before_provider_request', { payload: payload(['odd', own]) })
  assert.deepEqual(out.tools[0].function.parameters, own)
  assert.equal(run('message_end', { message: call('odd', { [FIELD]: 'mine' }) }), undefined)
})

test('a call without the words, and any other message, is left alone', () => {
  const run = pi()
  run('before_provider_request', { payload: payload(['bash', strict]) })
  assert.equal(run('message_end', { message: call('bash', { x: '1' }) }), undefined)
  assert.equal(run('message_end', { message: { role: 'user', content: 'hi' } }), undefined)
})
