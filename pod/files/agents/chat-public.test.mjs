import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { test } from 'node:test'
import { gzipSync } from 'node:zlib'
import extension, { NEEDS, look, untar } from './chat-public.mjs'

function entry(name, body, type = '0') {
  const h = Buffer.alloc(512)
  h.write(name, 0)
  h.write(Buffer.byteLength(body).toString(8).padStart(11, '0') + '\0', 124)
  h.write(type, 156)
  const b = Buffer.alloc(Math.ceil(Buffer.byteLength(body) / 512) * 512)
  b.write(body)
  return Buffer.concat([h, b])
}
const long = 'docs/' + 'x'.repeat(120) + '.md'
const pax = (p) => {
  const rest = ` path=r-1/${p}\n`
  return `${rest.length + 3}${rest}`
}
const tar = Buffer.concat([
  entry('r-1/README.md', 'Hello\nIt runs Apps.\n'),
  entry('r-1/docs/guide.md', 'one\ntwo apps\n'),
  entry('x', pax(long), 'x'),
  entry('r-1/short', 'long name'),
  entry('r-1/logo.png', 'a\0b'),
  Buffer.alloc(1024),
])

function tools(get) {
  const t = {}
  const on = {}
  extension({ registerTool: (x) => (t[x.name] = x), on: (e, f) => (on[e] = f) }, get)
  return { t, on }
}
const asGitHub = (asked) => async (url, init) => {
  if (String(url).includes('/api/branding')) return { ok: false }
  asked.push([String(url), init])
  return { ok: true, status: 200, body: [gzipSync(tar)] }
}
process.env.JAVO_URL ??= 'https://tapas.example.org'

test('reads the text files of a repository, long names too', () => {
  const files = untar(tar)
  assert.deepEqual([...files.keys()], ['README.md', 'docs/guide.md', long])
  assert.equal(files.get(long), 'long name')
})

test('lists, reads and searches', () => {
  const files = untar(tar)
  assert.equal(look(files, {}), 'README.md\ndocs/')
  assert.equal(look(files, { path: '/docs/guide.md', from: 2 }), 'two apps\n')
  assert.equal(look(files, { search: 'APPS' }), 'README.md:2: It runs Apps.\ndocs/guide.md:2: two apps')
  assert.match(look(files, { path: 'nope' }), /There is no nope/)
})

test('asks GitHub once, for a repository only, with no sign-in', async () => {
  const asked = []
  const { t } = tools(asGitHub(asked))
  const out = await t.public_repo.execute('c1', { repo: 'nebari-dev/tapas' })
  await t.public_repo.execute('c2', { repo: 'nebari-dev/tapas', search: 'apps' })
  assert.equal(out.content[0].text, 'README.md\ndocs/')
  assert.equal(asked.length, 1)
  assert.equal(asked[0][0], 'https://codeload.github.com/nebari-dev/tapas/tar.gz/HEAD')
  assert.equal(asked[0][1].headers, undefined)
  assert.equal(asked[0][1].redirect, 'error')
  for (const repo of ['a/b/../../c', '../x', 'a', 'a/b?x', 'http://h/x']) await assert.rejects(t.public_repo.execute('c', { repo }))
  assert.equal(asked.length, 1)
})

test('handing the question over ends the run', async () => {
  const { t, on } = tools(asGitHub([]))
  assert.deepEqual(Object.keys(t).sort(), ['answer_privately', 'public_repo', 'work_here'])
  assert.equal((await t.answer_privately.execute()).terminate, true)
  assert.equal((await t.work_here.execute()).terminate, true)
  // Every word has the gateway's own words for the channel.
  const go = readFileSync(new URL('../../../internal/gateway/slackbot/public.go', import.meta.url), 'utf8')
  for (const need of NEEDS) assert.ok(go.includes(`"${need}":`), need)
  const event = { systemPromptOptions: { sections: {} } }
  on.before_agent_start(event)
  assert.match(event.systemPromptOptions.sections.channel, /Everyone in the channel reads your answer/)
})

// In whatever words: a refusal in the channel is what these are against.
test('hands over what it cannot do or find, public or not, instead of saying so', () => {
  const { t, on } = tools(asGitHub([]))
  const event = { systemPromptOptions: { sections: {} } }
  on.before_agent_start(event)
  const rules = event.systemPromptOptions.sections.channel
  for (const [what, re] of [
    ["what is the organization's", /their organization/],
    ['live public things', /issues and pull requests/],
    ['to which of the two', /call work_here[^.]*nothing of theirs[^.]*answer_privately/i],
    ['no refusal', /never say that you cannot do, see or find/i],
    ['no sending them away', /never send them elsewhere/i],
  ]) {
    assert.match(rules, re, `the rules do not have ${what}`)
  }
  assert.doesNotMatch(rules, /if you do not know/i)
  assert.match(t.answer_privately.description, /cannot do or find/)
  assert.match(t.work_here.description, /internet/)
  assert.match(t.public_repo.description, /not its issues or pull requests/i)
})

test('only a message that did not mention the app may be left alone', async () => {
  const { t, on } = tools(asGitHub([]))
  const rules = (f) => {
    const event = { systemPromptOptions: { sections: {} } }
    f.before_agent_start(event)
    return event.systemPromptOptions.sections.channel
  }
  assert.equal(t.not_for_me, undefined)
  assert.doesNotMatch(rules(on), /not_for_me/)
  process.env.TAPAS_UNNAMED = '1'
  try {
    const { t, on } = tools(asGitHub([]))
    assert.deepEqual(Object.keys(t).sort(), ['answer_privately', 'not_for_me', 'public_repo', 'work_here'])
    assert.equal((await t.not_for_me.execute()).terminate, true)
    for (const said of [/not_for_me/, /someone else/, /thanks/, /small talk/, /in doubt/i]) assert.match(rules(on), said)
  } finally {
    delete process.env.TAPAS_UNNAMED
  }
})

test('says what it is doing with every call, for the note in the channel', () => {
  const { on } = tools(asGitHub([]))
  const payload = on.before_provider_request({ payload: { tools: [{ function: { name: 'public_repo', parameters: { type: 'object', properties: {}, required: ['repo'] } } }] } })
  assert.deepEqual(payload.tools[0].function.parameters.required, ['step_text', 'repo'])
})
