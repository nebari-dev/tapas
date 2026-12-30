import assert from 'node:assert/strict'
import { registerHooks } from 'node:module'
import { test } from 'node:test'

// pi gives an extension its own package, which is not here. pi's tool_search
// loads any tool pi.getAllTools() gives that is not active: this one returns
// what it could find.
const PI = `export const createToolSearchExtension = () => (pi) =>
  pi.registerTool({ name: 'tool_search', description: 'Searches.', run: () => pi.getAllTools().map((t) => t.name), load: (name) => pi.setActiveTools([...pi.getActiveTools(), name]) })`
registerHooks({
  resolve: (name, context, next) =>
    name === '@earendil-works/pi-coding-agent' ? { url: 'data:text/javascript,' + encodeURIComponent(PI), shortCircuit: true } : next(name, context),
})
const { default: extension, listed, slugOf } = await import('./connector-list.mjs')

// A tool as pi gives it, described as the broker does
// (internal/connectors/broker, offered): the connector's name, then what it does.
const tool = (name, description = '') => ({ name, description })
const TOOLS = [
  tool('read', 'Read a file'),
  tool('mcp__tapas__propose_plan', 'Propose a change'),
  tool('mcp__tapas__gcalendar__list_events', 'Google Calendar: List events. Notes: none'),
  tool('mcp__tapas__crm__find_deal', 'Deals of Example Co: Find a deal'),
  tool('mcp__tapas__gcalendar__create_event', 'Google Calendar: Create an event'),
  tool('mcp__other__slack__search', 'Slack: Search'),
]

test("names a connector's tools by its slug, and no other tool", () => {
  assert.equal(slugOf('mcp__tapas__slack__search'), 'slack')
  assert.equal(slugOf('mcp__tapas__notion__notion-create-pages'), 'notion')
  assert.equal(slugOf('mcp__other__slack__search'), undefined)
  assert.equal(slugOf('mcp__tapas__whoami'), undefined)
  assert.equal(slugOf('mcp__tapas____search'), undefined)
  assert.equal(slugOf('bash'), undefined)
  assert.equal(slugOf(undefined), undefined)
})

test('lists each connected account in a line: its name, how its tools start and what they are', () => {
  const lines = listed(TOOLS).split('\n')
  assert.deepEqual(lines.slice(-2), [
    '- Google Calendar (mcp__tapas__gcalendar__): list_events, create_event',
    '- Deals of Example Co (mcp__tapas__crm__): find_deal',
  ])
  assert.match(lines[0], /tool_search/)
})

test('is empty with no connector', () => {
  assert.equal(listed(TOOLS.slice(0, 2)), '')
})

test('a connector with very many tools still takes one bounded line', () => {
  const many = Array.from({ length: 500 }, (_, i) => tool(`mcp__tapas__crm__do_thing_${i}`, 'CRM: x'))
  const line = listed(many).split('\n').at(-1)
  assert.ok(line.length < 1100, `${line.length} characters`)
  assert.match(line, /do_thing_0, .*, and \d+ more$/)
})

// Its session starts as soon as the extension listens for that.
function fakePi() {
  const pi = { active: ['read'], getAllTools: () => TOOLS, getActiveTools: () => pi.active, setActiveTools: (names) => (pi.active = names), registerTool: (t) => (pi.search = t), on: (_event, start) => start() }
  return pi
}

test("puts the list after what pi's tool_search says of itself, without the tools pi took away", () => {
  const pi = fakePi()
  extension(pi)
  const getExposure = (name) => (name.includes('crm') ? 'hidden' : 'deferred')
  const { descriptions } = pi.search.prepareLoadout({ registered: TOOLS, getExposure })
  assert.equal(descriptions.tool_search, `Searches.\n\n${listed(TOOLS.filter((t) => !t.name.includes('crm')))}`)
  assert.deepEqual(pi.search.prepareLoadout({ registered: TOOLS.slice(0, 2), getExposure }), {})
})

test('the search finds every tool, and what it loads is active in pi', () => {
  const pi = fakePi()
  extension(pi)
  assert.deepEqual(pi.search.run(), TOOLS.map((t) => t.name))
  pi.search.load('mcp__tapas__crm__find_deal')
  assert.deepEqual(pi.active, ['read', 'mcp__tapas__crm__find_deal'])
})
