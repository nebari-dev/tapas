import assert from 'node:assert/strict'
import { test } from 'node:test'
import { gzipSync } from 'node:zlib'
import extension, { LIMITS, look, untar } from './chat-public.mjs'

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
  // Why is for the platform to say, from what it sees (public.go).
  assert.deepEqual(t.answer_privately.parameters.properties, {})
  const event = { systemPromptOptions: { sections: {} } }
  on.before_agent_start(event)
  assert.match(event.systemPromptOptions.sections.channel, /Everyone in the channel reads your answer/)
})

test('hands over only what is theirs, and says or asks the rest in the thread', () => {
  const { t, on } = tools(asGitHub([]))
  const event = { systemPromptOptions: { sections: {} } }
  on.before_agent_start(event)
  const rules = event.systemPromptOptions.sections.channel
  for (const [what, re] of [
    ["what is the organization's", /their organization/],
    ['what alone is handed over', /answer_privately is only for what is theirs or their organization's/i],
    ['to ask when unsure', /not sure what they mean[^.]*ask them here/i],
    ['to say what it did not find', /cannot find[^.]*say so/i],
    ['public issues', /issues and pull requests/],
    ['the limit', /limit[^.]*one plain line/i],
    ['whose words those are', /other people's words/],
  ]) {
    assert.match(rules, re, `the rules do not have ${what}`)
  }
  assert.doesNotMatch(rules, /in doubt/i)
  assert.doesNotMatch(t.answer_privately.description, /cannot do or find/)
  assert.match(t.work_here.description, /internet/)
})

// asApi answers each address of GitHub's API with what routes has for it.
const asApi = (asked, routes) => async (url, init) => {
  if (String(url).includes('/api/branding')) return { ok: false }
  const { pathname, search, origin } = new URL(url)
  asked.push([origin + pathname + search, init])
  const [status, body, headers = {}] = routes[pathname] ?? [404, { message: 'Not Found' }]
  return { ok: status < 300, status, headers: new Headers(headers), body: [Buffer.from(JSON.stringify(body))] }
}
const issue = (number, more) => ({ number, title: `Title ${number}`, state: 'open', user: { login: 'alice' }, created_at: '2026-12-01T10:00:00Z', updated_at: '2026-12-30T10:00:00Z', comments: 0, labels: [{ name: 'bug' }], body: 'It breaks.', ...more })
const ask = async (t, more) => (await t.public_repo.execute('c', { repo: 'a/b', ...more })).content[0].text

test('lists, reads and searches the issues and pull requests anyone can see', async () => {
  const asked = []
  const pull = issue(8, { state: 'closed', draft: false, pull_request: { merged_at: '2026-12-31T10:00:00Z' } })
  const { t } = tools(asApi(asked, {
    '/repos/a/b/issues': [200, [issue(7, { comments: 2 }), pull]],
    '/repos/a/b/pulls': [200, [{ ...pull, pull_request: undefined, merged_at: '2026-12-31T10:00:00Z' }]],
    '/repos/a/b/issues/7': [200, issue(7, { comments: 2 })],
    '/repos/a/b/issues/7/comments': [200, [{ user: { login: 'bob' }, created_at: '2026-12-02T10:00:00Z', body: 'Same here.' }, { user: null, created_at: '2026-12-03T10:00:00Z', body: null }]],
    '/search/issues': [200, { total_count: 1, items: [issue(7)] }],
  }))
  const issues = await ask(t, { of: 'issues' })
  assert.match(issues, /#7 open issue .*alice.*2026-12-30.*2 comments.*bug.*Title 7/)
  assert.doesNotMatch(issues, /#8/)
  assert.match(await ask(t, { of: 'pull_requests', state: 'all', page: 2 }), /#8 merged pull request .*Title 8/)
  const one = await ask(t, { of: 'issues', number: 7 })
  for (const re of [/#7 open issue/, /It breaks\./, /bob, 2026-12-02:\nSame here\./]) assert.match(one, re)
  assert.match(await ask(t, { of: 'issues', search: 'login & fails' }), /#7/)
  const at = asked.map(([u]) => new URL(u))
  assert.deepEqual(at.map((u) => u.pathname), ['/repos/a/b/issues', '/repos/a/b/pulls', '/repos/a/b/issues/7', '/repos/a/b/issues/7/comments', '/search/issues'])
  assert.equal(at[0].searchParams.get('state'), 'open')
  assert.equal(at[1].searchParams.get('state'), 'all')
  assert.equal(at[1].searchParams.get('page'), '2')
  assert.equal(at[4].searchParams.get('q'), 'login & fails repo:a/b is:issue')
  for (const [u, init] of asked) {
    assert.equal(new URL(u).origin, 'https://api.github.com')
    assert.equal(init.redirect, 'manual')
    assert.equal(init.credentials, 'omit')
    assert.equal(new Headers(init.headers).get('authorization'), null)
    assert.ok(init.signal)
  }
  for (const more of [{ number: 1.5 }, { number: -1 }, { number: '7/../8' }]) await assert.rejects(ask(t, { of: 'issues', ...more }))
  await assert.rejects(t.public_repo.execute('c', { repo: 'a/..', of: 'issues' }))
  assert.equal(asked.length, 5)
})

test('says what GitHub has not, and when its limit is used up', async () => {
  const answers = (status, headers, body = {}) => tools(asApi([], { '/repos/a/b/issues': [status, body, headers] })).t
  const list = (t) => ask(t, { of: 'issues' })
  await assert.rejects(list(answers(404)), /no public repository a\/b/)
  await assert.rejects(list(answers(301, { location: 'https://api.github.com/repositories/1' })), /renamed/)
  await assert.rejects(list(answers(410)), /no issues/)
  await assert.rejects(list(answers(403)), /GitHub answered 403/)
  await assert.rejects(list(answers(403, { 'x-ratelimit-remaining': '0', 'x-ratelimit-reset': '1700000000' })), /limit.*22:13 UTC.*one plain line/s)
  await assert.rejects(list(answers(429, { 'retry-after': '60' })), /limit/)
  assert.match(await list(answers(200, {}, [])), /none/i)
  await assert.rejects(ask(tools(asApi([], { '/search/issues': [422, { message: 'Validation Failed', errors: [{ message: 'The search is longer than 256 characters.' }] }] })).t, { of: 'issues', search: 'x' }), /does not accept this search: The search is longer than 256 characters\./)
  await assert.rejects(ask(tools(asApi([], { '/search/issues': [422, 'no'] })).t, { of: 'issues', search: 'x' }), /does not accept this search/)
  await assert.rejects(ask(tools(asApi([], {})).t, { of: 'issues', number: 9 }), /no #9/)
})

test('every comment can be read, and what is left out is said', async () => {
  const body = (n) => `comment ${n} ` + 'x'.repeat(2000) + ` end ${n}.`
  const total = 120
  const t = tools(async (url) => {
    const u = new URL(url)
    const page = Number(u.searchParams.get('page') ?? 1)
    const all = Array.from({ length: total }, (_, i) => ({ user: { login: 'bob' }, created_at: '2026-12-02T10:00:00Z', body: i === 70 ? 'y'.repeat(30_000) + ' end 71.' : body(i + 1) }))
    const has = u.pathname.endsWith('/comments') ? all.slice((page - 1) * 50, page * 50) : issue(7, { comments: total, body: 'z'.repeat(30_000) + ' end text.' })
    return { ok: true, status: 200, headers: new Headers(), body: [Buffer.from(JSON.stringify(has))] }
  }).t
  const seen = new Set()
  let from
  for (let calls = 0; ; calls++) {
    assert.ok(calls < 20)
    const out = await ask(t, { of: 'issues', number: 7, ...(from && { from }) })
    assert.ok(out.length <= LIMITS.output)
    for (const m of out.matchAll(/comment (\d+) x+ end \1\./g)) seen.add(Number(m[1]))
    const next = /from (\d+) for the next/.exec(out)
    if (!next) break
    assert.ok(Number(next[1]) > (from ?? 0))
    from = Number(next[1])
  }
  assert.equal(seen.size, total - 1)
  // A long text says what is missing, and is read whole on its own.
  assert.match(await ask(t, { of: 'issues', number: 7 }), /cut here, 22010 characters more: from 0 /)
  assert.match(await ask(t, { of: 'issues', number: 7, from: 0 }), / end text\./)
  assert.match(await ask(t, { of: 'issues', number: 7, from: 70 }), /cut here, 22008 characters more: from 71 /)
  assert.match(await ask(t, { of: 'issues', number: 7, from: 71 }), / end 71\./)
  await assert.rejects(ask(t, { of: 'issues', number: 7, from: 121 }), /120 comments/)
})

test('names the repository of what a search finds, and says when there is more', async () => {
  const at = (repo) => ({ repository_url: `https://api.github.com/repos/${repo}` })
  const many = Array.from({ length: LIMITS.page }, (_, i) => issue(i + 1, { ...at('c/d'), labels: Array.from({ length: 50 }, () => ({ name: 'l'.repeat(50) })) }))
  const { t } = tools(asApi([], { '/search/issues': [200, { items: [issue(7, at('a/b')), issue(8, at('c/d')), issue(9)] }], '/repos/a/b/issues': [200, many] }))
  const found = (await ask(t, { of: 'issues', search: 'x repo:c/d' })).split('\n')
  assert.match(found[0], /^a\/b#7 /)
  assert.match(found[1], /^c\/d#8 /)
  assert.match(found[2], /^unknown repository#9 /)
  assert.match(await ask(t, { of: 'issues' }), /\(More on page 2\.\)$/)
})

test('reads only so much of what GitHub answers', async () => {
  const long = 'x'.repeat(LIMITS.output * 2)
  const { t } = tools(asApi([], {
    '/repos/a/b/issues/7': [200, issue(7, { comments: 1, body: long })],
    '/repos/a/b/issues/7/comments': [200, [{ user: { login: 'bob' }, created_at: '2026-12-02T10:00:00Z', body: 'Same here.' }]],
    '/repos/a/b/issues': [200, 'x'.repeat(LIMITS.answer + 1)],
  }))
  const one = await ask(t, { of: 'issues', number: 7 })
  assert.ok(one.length <= LIMITS.output)
  assert.match(one, /Same here/)
  await assert.rejects(ask(t, { of: 'issues' }), /too large/)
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
