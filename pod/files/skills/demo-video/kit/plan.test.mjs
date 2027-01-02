import assert from 'node:assert/strict'
import { test } from 'node:test'
import { OVER, plan, problems, readSeconds } from './plan.mjs'

// words of text in each element, in the views chat and queue.
const film = (steps, more = {}) => ({ title: { name: 'Demo', line: 'A line' }, why: false, steps, ...more })
const words = { chat: { chat: 4 }, a: { chat: 4 }, b: { chat: 8 }, btn: { chat: 0 }, queue: { queue: 6 } }
const make = (steps, voice = []) => plan(film(steps), { words, voice })
const at = (p, kind, id) => p.steps.flatMap((s) => s.actions).find((a) => a.kind === kind && a.id === id)
const near = (got, want) => assert.ok(Math.abs(got - want) < 0.001, `${got}, want ${want}`)

test('new text stays for the time it takes to read, and no longer', () => {
  const p = make([{ view: 'chat', do: [['show', 'b'], ['show', 'a']] }, { view: 'queue' }])
  near(at(p, 'show', 'a').start - at(p, 'show', 'b').end, readSeconds(8))
  near(p.steps[2].start - at(p, 'show', 'a').end, readSeconds(4))
  near(p.total - p.steps[2].start - p.steps[2].moves, readSeconds(6))
  assert.deepEqual(p.wrong, [])
})

test('what has no new text to read stays a second', () => {
  const p = make([{ view: 'chat', do: [['show', 'btn'], ['mark', 'a'], ['show', 'a']] }])
  near(at(p, 'mark', 'a').start - at(p, 'show', 'btn').end, 1)
  near(at(p, 'show', 'a').start - at(p, 'mark', 'a').end, 1)
})

test('a longer voice stretches each stay a little, never more', () => {
  const steps = [{ view: 'chat', say: 'x', do: [['show', 'b'], ['show', 'a']] }]
  const short = make(steps, [0, 1]).total
  const p = make(steps, [0, short - readSeconds(3) + 0.3])
  assert.ok(p.total > short)
  assert.ok(at(p, 'show', 'a').start - at(p, 'show', 'b').end <= readSeconds(8) + OVER + 0.001)
  assert.deepEqual(p.wrong, [])
})

test('a voice that goes on over a still picture is wrong, and is named', () => {
  const p = make([{ view: 'chat', say: 'x', do: [['show', 'a']] }], [0, 15])
  assert.equal(p.wrong.length, 1)
  assert.match(p.wrong[0], /^step 1: the voice goes on for [\d.]+ s after/)
  assert.match(make([{ view: 'chat' }], [9]).wrong[0], /^the title: the voice/)
})

test('too much new text at once is wrong', () => {
  const p = plan(film([{ view: 'chat', do: [['show', 'a']] }]), { words: { ...words, a: { chat: 20 } }, voice: [] })
  assert.match(p.wrong[0], /^step 1: "a" brings 20 new words at once/)
})

test('the pointer is on its way while the text is read, and presses when it has been', () => {
  const p = make([{ view: 'chat', do: [['show', 'b'], ['click', 'btn']] }])
  const click = at(p, 'click', 'btn')
  near(click.press - at(p, 'show', 'b').end, readSeconds(8))
  assert.ok(click.start < click.press && click.start >= at(p, 'show', 'b').end)
})

test('two voices never speak at once, and a step lasts as long as its voice', () => {
  const p = make([{ view: 'chat', say: 'x', do: [['show', 'a']] }, { say: 'y', do: [['show', 'b']] }], [0, 3, 3])
  assert.ok(p.steps[2].voice >= p.steps[1].voice + 3)
  assert.ok(p.total >= p.steps[2].voice + 3)
})

test('says what is wrong with a film in words the author can act on', () => {
  const ids = ['a', 'b', 'chat']
  const views = [{ id: 'chat', who: 'Alice', place: 'Chat', words: 3 }]
  assert.deepEqual(problems(film([{ view: 'chat', do: [['show', 'a']] }]), ids, views), [])
  assert.deepEqual(problems(film([{ view: 'nope', do: [['fly', 'a'], ['show', 'zz'], ['type', 'a']] }]), ids, views), [
    'step 1: there is no view "nope" (a <section class="view" id="nope">).',
    'step 1: "fly" is not an action. Use show, hide, swap, type, text, click or mark.',
    'step 1: show "zz": no element has that id.',
    'step 1: type "a" needs its text.',
  ])
  assert.deepEqual(problems({ steps: [] }, ids, views), ['film({title: {name, line}}) is missing.', 'film({steps: [...]}) is missing or empty.'])
})

test('a view says whose it is and where, and is never empty', () => {
  assert.deepEqual(problems(film([{ view: 'chat' }]), ['chat'], [{ id: 'chat', who: '', place: 'Chat', words: 0 }]), [
    'the view "chat" needs data-who (the person) and data-place (where they are).',
    'the view "chat" is empty when it opens: put on it what the person sees there.',
  ])
})

test('a film says why something is private or needs a yes, or that nothing is', () => {
  const views = [{ id: 'chat', who: 'Alice', place: 'Chat', words: 3 }]
  const steps = [{ view: 'chat', say: 'It costs a lot, so Bob has to agree.' }]
  const said = (why) => problems({ ...film(steps), why }, ['chat'], views)
  assert.deepEqual(said('It costs a lot, so Bob has to agree.'), [])
  assert.match(said(undefined)[0], /^why is missing/)
  assert.match(said('Because.')[0], /^why: no step says/)
})

test('a screen that comes back has nothing new to read', () => {
  const p = make([{ view: 'queue' }, { view: 'chat' }, { view: 'queue' }])
  near(p.steps[3].end - p.steps[3].start - p.steps[3].moves, readSeconds(0))
})
