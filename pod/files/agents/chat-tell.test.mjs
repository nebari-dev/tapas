import assert from 'node:assert/strict'
import { mkdirSync, mkdtempSync, writeFileSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { test } from 'node:test'
import extension, { problems } from './chat-tell.mjs'

const tools = {}
extension({ registerTool: (t) => (tools[t.name] = t) })

test('neither tool ends the run', async () => {
  assert.deepEqual(Object.keys(tools), ['report_progress', 'send_files'])
  assert.equal((await tools.report_progress.execute('c1', { message: 'Looking' })).terminate, undefined)
})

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
