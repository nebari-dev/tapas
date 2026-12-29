import assert from 'node:assert/strict'
import { test } from 'node:test'
import extension, { SECTION, STYLE } from './chat-style.mjs'

// pi's extension API, as far as the extension uses it: the handlers it
// registers, by event.
function fakePi() {
  const pi = {
    handlers: {},
    on: (event, handler) => {
      pi.handlers[event] = handler
    },
  }
  return pi
}

// A before_agent_start event with the prompt options pi gives a handler to
// change in place (pi 1.4.0, NormalizedBuildSystemPromptOptions).
const event = (sections = {}) => ({ type: 'before_agent_start', messageType: 'user', prompt: 'hi', systemPromptOptions: { cwd: '/home/user', appendSystemPrompt: 'the person’s own', sections } })

test("adds the chat's instructions to pi's system prompt as a section of their own", () => {
  const pi = fakePi()
  extension(pi)
  const e = event()
  const returned = pi.handlers.before_agent_start(e)
  assert.equal(e.systemPromptOptions.sections[SECTION], STYLE)
  // Nothing is returned: a returned systemPrompt would replace pi's whole prompt.
  assert.equal(returned, undefined)
})

test("leaves the person's own instructions and the other sections as they are", () => {
  const pi = fakePi()
  extension(pi)
  const e = event({ tool_guidance: 'kept' })
  pi.handlers.before_agent_start(e)
  assert.equal(e.systemPromptOptions.appendSystemPrompt, 'the person’s own')
  assert.equal(e.systemPromptOptions.sections.tool_guidance, 'kept')
})

test('does nothing when pi gives no prompt options to change', () => {
  const pi = fakePi()
  extension(pi)
  assert.doesNotThrow(() => pi.handlers.before_agent_start({ type: 'before_agent_start' }))
})

// What the instructions must ask for, in whatever words: these are the
// behaviors the chat counts on, so a rewrite that drops one fails here.
test('asks for no narration, a short answer that leads with the result, and the truth about a failure', () => {
  for (const [what, re] of [
    ['that the person is in a chat, not a terminal', /chat[^.]*not in a terminal/i],
    ['no narration between steps', /say nothing between steps/i],
    ['the result first', /start with the result/i],
    ["the app's link as the API gave it", /link exactly as the API gave it/i],
    ["the app's link last, on a line of its own", /end with[^.]*link[^.]*on a line of its own/i],
    ['a limit on the length', /at most three sentences/i],
    ['no recap', /recap/i],
    ['that a Slack thread is this conversation', /thread with the platform's Slack app is one conversation/i],
    ["the platform's name kept to itself", /say "the platform" for what your tools and guide call Tapas/i],
    ['the truth about a failure', /do not say it worked when it did not/i],
  ]) {
    assert.match(STYLE, re, `the instructions do not ask for ${what}`)
  }
})

test('the section is a plain tag name, since pi wraps it in a tag of that name', () => {
  assert.match(SECTION, /^[a-z_]+$/)
})
