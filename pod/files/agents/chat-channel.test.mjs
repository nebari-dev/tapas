import assert from 'node:assert/strict'
import { test } from 'node:test'
import extension from './chat-channel.mjs'

test('says who reads the answer, and hands over what is private', async () => {
  const tools = {}
  const on = {}
  extension({ registerTool: (t) => (tools[t.name] = t), on: (e, f) => (on[e] = f) }, async () => ({ ok: false }))
  assert.deepEqual(Object.keys(tools), ['answer_privately', 'send_files'])
  assert.equal((await tools.answer_privately.execute()).terminate, true)
  const event = { systemPromptOptions: { sections: {} } }
  on.before_agent_start(event)
  const said = event.systemPromptOptions.sections.channel
  assert.match(said, /Everyone in the channel reads your answer/)
  assert.match(said, /answer_privately is only for what is theirs or their organization's/i)
  assert.match(said, /not sure what they mean[^.]*ask them here/i)
  assert.doesNotMatch(said, /cannot be had from here/)
  assert.match(said, /`javo-api POST \/api\/workspaces '\{"displayName":"<Title>","template":"custom"/)
  assert.match(said, /A folder of its own is a must/)
  assert.match(said, /Once others can open an app you can no longer change it/)
})
