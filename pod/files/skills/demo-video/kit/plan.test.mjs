import assert from 'node:assert/strict'
import { test } from 'node:test'
import { plan, problems, readSeconds } from './plan.mjs'

// film is a film of one view, chat, with words of text in each of its elements.
const film = (steps, more = {}) => ({ title: { name: 'Demo', line: 'A line' }, steps, ...more })
const words = { chat: { chat: 0 }, a: { chat: 4 }, b: { chat: 10 }, c: { queue: 3 }, queue: { queue: 6 } }
const at = (p, kind, id) => p.steps.flatMap((s) => s.actions).find((a) => a.kind === kind && a.id === id)

test('a step lasts at least as long as its voice', () => {
  const p = plan(film([{ view: 'chat', say: 'x', do: [['show', 'a']] }]), { words, voice: [1, 9] })
  const s = p.steps[1]
  assert.ok(s.voice >= s.start)
  assert.ok(s.end >= s.voice + 9)
  assert.equal(p.total, s.end)
})

test('text stays until it can be read before its view goes', () => {
  const p = plan(film([{ view: 'chat', do: [['show', 'b']] }, { view: 'queue', do: [] }]), { words, voice: [] })
  const shown = at(p, 'show', 'b')
  assert.ok(p.steps[2].start >= shown.end + readSeconds(10))
})

test('text that another takes the place of can be read first', () => {
  const p = plan(film([{ view: 'chat', do: [['show', 'b'], ['swap', 'b', 'a']] }]), { words, voice: [] })
  assert.ok(at(p, 'swap', 'b').start >= at(p, 'show', 'b').end + readSeconds(10))
})

test('two texts shown together take the time of both', () => {
  const p = plan(film([{ view: 'chat', do: [['show', 'a'], ['show', 'b']] }]), { words, voice: [] })
  assert.ok(p.total >= at(p, 'show', 'a').end + readSeconds(4) + readSeconds(10))
})

test('actions follow each other, spread over the voice', () => {
  const p = plan(film([{ view: 'chat', say: 'x', do: [['show', 'a'], ['click', 'a'], ['show', 'b']] }]), { words, voice: [0, 8] })
  const [a, b, c] = p.steps[1].actions
  assert.ok(a.end < b.start && b.end < c.start)
  assert.ok(c.start - p.steps[1].start > 3)
})

test('typing takes as long as a person types', () => {
  const p = plan(film([{ view: 'chat', do: [['type', 'a', 'x'.repeat(56)]] }]), { words, voice: [] })
  const typed = at(p, 'type', 'a')
  assert.ok(typed.end - typed.start >= 2)
})

test('says what is wrong with a film in words the author can act on', () => {
  const ids = ['a', 'b', 'chat']
  assert.deepEqual(problems(film([{ view: 'chat', do: [['show', 'a']] }]), ids, ['chat']), [])
  assert.deepEqual(problems(film([{ view: 'nope', do: [['fly', 'a'], ['show', 'zz'], ['type', 'a']] }]), ids, ['chat']), [
    'step 1: there is no view "nope" (a <section class="view" id="nope">).',
    'step 1: "fly" is not an action. Use show, hide, swap, type, text, click or mark.',
    'step 1: show "zz": no element has that id.',
    'step 1: type "a" needs its text.',
  ])
  assert.deepEqual(problems({ steps: [] }, ids, ['chat']), ['film({title: {name, line}}) is missing.', 'film({steps: [...]}) is missing or empty.'])
})
