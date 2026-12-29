import assert from 'node:assert/strict'
import { test } from 'node:test'
import extension, { problems } from './chat-ask.mjs'

function tool() {
  let t
  extension({ registerTool: (x) => (t = x) })
  return t
}
const slots = {
  question: 'Which time works?',
  people: [{ name: 'Alice', zone: 'America/New_York' }],
  fields: [{ name: 'slot', label: 'Time', kind: 'choice', options: [{ start: '2026-01-05T14:00:00Z', end: '2026-01-05T14:30:00Z' }] }],
}

test('a question ends the run: the answer is the next message', async () => {
  const t = tool()
  assert.equal(t.name, 'ask_person')
  const r = await t.execute('c1', slots)
  assert.equal(r.terminate, true)
  assert.match(r.content[0].text, /next message/)
})

test('a question that cannot be shown is refused with what to fix', async () => {
  const field = (f) => ({ question: 'Which?', fields: [{ name: 'a', label: 'A', kind: 'choice', options: [{ label: 'One' }], ...f }] })
  for (const [what, q, re] of [
    ['no question', { ...slots, question: ' ' }, /question/],
    ['no fields', { question: 'Which?', fields: [] }, /fields/],
    ['a choice of nothing', field({ options: [] }), /options/],
    ['two options alike', field({ options: [{ label: 'One' }, { label: 'One' }] }), /same/],
    ['an option with no words', field({ options: [{}] }), /label/],
    ['a time with no offset', field({ options: [{ start: '2026-01-05T14:00:00' }] }), /offset/],
    ['an end before the start', field({ options: [{ start: '2026-01-05T14:00:00Z', end: '2026-01-05T13:00:00Z' }] }), /end/],
    ['an unknown time zone', { ...slots, people: [{ name: 'Alice', zone: 'Mars/Base' }] }, /zone/],
    ['two fields of one name', { question: 'Which?', fields: [{ name: 'a', label: 'A', kind: 'text' }, { name: 'a', label: 'B', kind: 'text' }] }, /name/],
  ]) {
    assert.match(problems(q).join('\n'), re, what)
    await assert.rejects(tool().execute('c1', q), re, what)
  }
  assert.deepEqual(problems(slots), [])
})
