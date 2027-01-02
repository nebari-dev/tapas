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
const { default: extension, blockedReason, COMMAND, connectors } = await import('./chat-connectors.mjs')

// pi's extension API, as far as the extension uses it: an active set of
// tools, and the handlers and command it registers.
function fakePi(active) {
  const pi = {
    active: [...active],
    handlers: {},
    commands: {},
    getActiveTools: () => [...pi.active],
    getAllTools: () => TOOLS.map((name) => ({ name, description: '', exposure: 'deferred' })),
    setActiveTools: (names) => {
      pi.active = [...names]
    },
    // Runs every handler of an event, in the order they were added.
    on: (event, fn) => {
      const before = pi.handlers[event]
      pi.handlers[event] = (e) => before?.(e) ?? fn(e)
    },
    registerTool: (tool) => {
      pi.search = tool
    },
    registerCommand: (name, command) => {
      pi.commands[name] = command
    },
  }
  return pi
}

const TOOLS = ['read', 'bash', 'mcp__tapas__slack__search', 'mcp__tapas__slack__post', 'mcp__tapas__github__list_issues', 'mcp__other__slack__search']

test("takes an off connector's tools out of the active set, and puts them back when it is on again", () => {
  const pi = fakePi(TOOLS)
  const c = connectors(pi)
  c.set('slack')
  assert.deepEqual(pi.active, ['read', 'bash', 'mcp__tapas__github__list_issues', 'mcp__other__slack__search'])
  c.set('slack github')
  assert.deepEqual(pi.active, ['read', 'bash', 'mcp__other__slack__search'])
  c.set('github')
  assert.deepEqual([...pi.active].sort(), ['bash', 'mcp__other__slack__search', 'mcp__tapas__slack__post', 'mcp__tapas__slack__search', 'read'])
  c.set('')
  assert.deepEqual([...pi.active].sort(), [...TOOLS].sort())
})

test('leaves the active set alone when nothing changes', () => {
  const pi = fakePi(TOOLS)
  let sets = 0
  const set = pi.setActiveTools
  pi.setActiveTools = (names) => {
    sets++
    set(names)
  }
  const c = connectors(pi)
  c.apply()
  c.set('')
  c.set('notion')
  assert.equal(sets, 0)
  c.set('slack')
  c.apply()
  assert.equal(sets, 1)
})

test('takes out tools a server activated after the list was set', () => {
  const pi = fakePi(['read'])
  const c = connectors(pi)
  c.set('slack')
  pi.active.push('mcp__tapas__slack__search', 'mcp__tapas__github__list_issues')
  c.apply()
  assert.deepEqual(pi.active, ['read', 'mcp__tapas__github__list_issues'])
})

test('blocks a call to a connector that is off, and no other call', () => {
  const c = connectors(fakePi(TOOLS))
  c.set('slack bad-slug')
  assert.deepEqual(c.gate({ toolName: 'mcp__tapas__slack__post' }), { block: true, reason: blockedReason('slack') })
  assert.equal(c.gate({ toolName: 'mcp__tapas__github__list_issues' }), undefined)
  assert.equal(c.gate({ toolName: 'mcp__other__slack__search' }), undefined)
  assert.equal(c.gate({ toolName: 'bash' }), undefined)
  c.set('')
  assert.equal(c.gate({ toolName: 'mcp__tapas__slack__post' }), undefined)
})

test('registers the command the bridge sends, and its handlers', async () => {
  const pi = fakePi(TOOLS)
  extension(pi)
  await pi.commands[COMMAND].handler('github')
  assert.equal(pi.active.includes('mcp__tapas__github__list_issues'), false)
  assert.equal(pi.handlers.tool_call({ toolName: 'mcp__tapas__github__list_issues' }).block, true)
  pi.active.push('mcp__tapas__github__get_issue')
  pi.handlers.before_agent_start()
  assert.equal(pi.active.includes('mcp__tapas__github__get_issue'), false)
  pi.active.push('mcp__tapas__github__get_pr')
  pi.handlers.turn_start()
  assert.equal(pi.active.includes('mcp__tapas__github__get_pr'), false)
})

test("pi's tool_search finds no tool of a connector that is off", async () => {
  const pi = fakePi(['read'])
  extension(pi)
  pi.handlers.session_start()
  assert.equal(pi.search.name, 'tool_search')
  assert.deepEqual(pi.search.run(), TOOLS)
  await pi.commands[COMMAND].handler('slack')
  assert.deepEqual(pi.search.run(), ['read', 'bash', 'mcp__tapas__github__list_issues', 'mcp__other__slack__search'])
  const registered = TOOLS.map((name) => ({ name, description: '' }))
  const { descriptions } = pi.search.prepareLoadout({ registered, getExposure: () => 'deferred' })
  assert.match(descriptions.tool_search, /^Searches\.[^]*mcp__tapas__github__/)
  assert.doesNotMatch(descriptions.tool_search, /slack/)
})

test('does not put back a tool turned on again that was never loaded', () => {
  const pi = fakePi(['read', 'mcp__tapas__slack__post'])
  const c = connectors(pi)
  c.set('slack')
  c.set('')
  assert.deepEqual(pi.active, ['read', 'mcp__tapas__slack__post'])
})
