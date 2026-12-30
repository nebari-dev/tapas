import assert from 'node:assert/strict'
import { mkdirSync, mkdtempSync, readFileSync, writeFileSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { test } from 'node:test'
import extension, { postProblems, problems } from './chat-tell.mjs'

const tools = {}
extension({ registerTool: (t) => (tools[t.name] = t) })

test('files are the finished ones of the home, and nothing hidden', async () => {
  const home = mkdtempSync(join(tmpdir(), 'tell-'))
  mkdirSync(join(home, 'out/.keys'), { recursive: true })
  for (const f of ['out/a b.svg', 'out/.keys/k', '.env-like']) writeFileSync(join(home, f), 'x')
  writeFileSync(join(home, 'out/empty'), '')
  assert.deepEqual(problems(['out/a b.svg'], home), [])
  for (const [p, re] of [
    ['out/none.svg', /no such file/], ['out', /no such file/], ['out/empty', /empty/], ['out/.keys/k', /hidden/],
    ['.env-like', /hidden/], ['../x', /home folder/], ['/etc/hosts', /home folder/], ['out//a', /home folder/], [7, /home folder/],
  ]) {
    assert.match(problems([p], home).join(), re, String(p))
  }
  assert.match(problems([], home).join(), /1 to 5/)
  await assert.rejects(tools.send_files.execute('c1', { paths: ['no/such'] }), /Nothing was sent/)
})

test('a post for the channel has words, a place, and only files that can be sent', async () => {
  const home = mkdtempSync(join(tmpdir(), 'tell-'))
  writeFileSync(join(home, 'a.mp4'), 'x')
  assert.deepEqual(postProblems({ text: 'The video', place: 'channel', files: ['a.mp4'] }, home), [])
  assert.deepEqual(postProblems({ text: 'x'.repeat(3000), place: 'thread' }, home), [])
  assert.deepEqual(postProblems({ text: '😀'.repeat(3000), place: 'thread', files: [] }, home), [])
  for (const [post, re] of [
    [{ text: ' ', place: 'channel' }, /text: /], [{ place: 'channel' }, /text: /], [{ text: 'x'.repeat(3001), place: 'channel' }, /3000/],
    [{ text: 'x' }, /place: /], [{ text: 'x', place: 'general' }, /place: /], [{ text: 'x', place: 'channel', files: ['no'] }, /no such file/],
  ]) {
    assert.match(postProblems(post, home).join(), re)
  }
  await assert.rejects(tools.post_in_channel.execute('c1', { text: '', place: 'channel' }), /No post was prepared/)
  // What the gateway refuses (slackbot's hides_test.go) the agent is told first.
  const { hidden, padded, fine } = JSON.parse(readFileSync(new URL('../../../internal/gateway/slackbot/testdata/unseen.json', import.meta.url), 'utf8'))
  for (const [texts, re] of [[hidden, /do not show/], [padded, /blank space/], [fine, /^$/]]) {
    assert.notEqual(texts.length, 0)
    for (const text of texts) assert.match(postProblems({ text: `x\n${text}`, place: 'channel' }, home).join(), re, JSON.stringify(text))
  }
  // The agent must not say that it is posted: the person has yet to press.
  const { content } = await tools.post_in_channel.execute('c1', { text: 'Hello', place: 'channel' })
  assert.match(content[0].text, /not posted yet/i)
})
