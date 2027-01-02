import { act, cleanup, fireEvent, screen, waitFor, within } from '@testing-library/react'
import { focusManager } from '@tanstack/react-query'
import userEvent from '@testing-library/user-event'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import type { AgentStatus, ChatStatus } from '../../api'
import { go, location, mockApi, renderApp, type Reply } from '../../test/api'
import { passUntil } from '../../test/clock'
import { allReady, me, plan, stepsAt, templates, ws } from '../../test/fixtures'
import { FakeXHR } from '../../test/xhr'
import { ownAddress } from '../../components/LinkSafety'
import { failureOf } from './ChatSession'
import { setChatConnector } from './connectors'
import { setDefaultChatModel } from './model'
import { titleOf } from './shell'
import { DEFAULTS } from './suggestions'

afterEach(() => vi.useRealTimers())

const CONV = '11111111-2222-4333-8444-555555555555'
const ID = /^\/chat\/[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/

const agent: AgentStatus = { mode: 'platform', template: 'pi', templateName: 'pi', available: true }
const chatApp = (phase: string) =>
  ws('pi-chat', 'pi chat', phase, phase === 'Running' ? allReady() : stepsAt(1, 'Starting'), { template: 'chat', kind: 'chat', url: '/u/alice/pi-chat/' })

/** The hidden chat template, with the starter project pi works in. */
const chatTemplate = { ...templates[0], name: 'chat', displayName: 'pi chat', kind: 'chat', hidden: true, sample: { title: 'Starter project', file: '', command: '' } }

/** Answers every message POST, to whatever conversation id the browser picked, and records the texts sent. */
function answerMessages(text: (n: number) => string, history?: (id: string) => object) {
  const sent: unknown[] = []
  const fetchMock = globalThis.fetch as unknown as (input: Request) => Promise<Response>
  globalThis.fetch = (async (input: RequestInfo | URL, init?: RequestInit) => {
    const req = input instanceof Request ? input : new Request(new URL(String(input), window.location.origin), init)
    const path = new URL(req.url).pathname
    if (req.method === 'POST' && /\/api\/chat\/conversations\/[^/]+\/messages$/.test(path)) {
      sent.push(await req.json())
      const r = reply(text(sent.length))
      return new Response(r.body as string, { headers: r.headers })
    }
    const conv = /^\/api\/chat\/conversations\/([^/]+)$/.exec(path)
    if (req.method === 'GET' && conv && history) return Response.json(history(conv[1]))
    return fetchMock(req)
  }) as typeof fetch
  return sent
}

/** Answers every message POST, to whatever conversation id the browser picked, with answer; records the bodies sent. */
function holdMessages(answer: () => Promise<Response>) {
  const sent: unknown[] = []
  const fetchMock = globalThis.fetch as unknown as (input: Request) => Promise<Response>
  globalThis.fetch = (async (input: RequestInfo | URL, init?: RequestInit) => {
    const req = input instanceof Request ? input : new Request(new URL(String(input), window.location.origin), init)
    if (req.method === 'POST' && /\/api\/chat\/conversations\/[^/]+\/messages$/.test(new URL(req.url).pathname)) {
      sent.push(await req.json())
      return answer()
    }
    return fetchMock(req)
  }) as typeof fetch
  return sent
}

/** Server-sent events of a reply, as the gateway passes them on. */
function sse(...chunks: object[]): Reply {
  const body = chunks.map((c) => `data: ${JSON.stringify(c)}\n\n`).join('') + 'data: [DONE]\n\n'
  return { body, headers: { 'Content-Type': 'text/event-stream', 'X-Vercel-Ai-Ui-Message-Stream': 'v1' } }
}

const reply = (text: string) =>
  sse(
    { type: 'start', messageId: 'm1' },
    { type: 'start-step' },
    { type: 'text-start', id: 't1' },
    { type: 'text-delta', id: 't1', delta: text },
    { type: 'text-end', id: 't1' },
    { type: 'finish-step' },
    { type: 'finish', finishReason: 'stop' },
  )

type Answer = Reply | ((c: { path: string; body: unknown }) => Reply)

function api(status: ChatStatus | (() => Reply), more: Record<string, Answer | Answer[]> = {}, who: AgentStatus = agent) {
  return mockApi({
    'GET /api/me': { body: me },
    'GET /api/chat/status': typeof status === 'function' ? status : { body: status },
    'GET /api/ai/agent': { body: who },
    'GET /api/workspaces': { body: { items: [] } },
    'GET /api/templates': { body: { items: [...templates, chatTemplate] } },
    'GET /api/storage': { body: { notices: [] } },
    'GET /api/shared': { body: { items: [] } },
    'GET /api/connectors': { body: { items: [] } },
    'GET /api/jobs': { body: { items: [] } },
    'GET /api/files': { body: { path: '', entries: [] } },
    ...more,
  })
}

/** The conversation's messages, apart from the header that repeats the first one as its title. */
async function log() {
  return within(await screen.findByRole('log', { name: 'Conversation' }))
}

async function composer() {
  return (await screen.findByRole('textbox', { name: 'Message the chat' })) as HTMLTextAreaElement
}

/** The labels of the suggestions under the composer, once they are picked. */
async function suggestions() {
  const list = screen.getByRole('list', { name: 'Suggestions' })
  return (await within(list).findAllByRole('button')).map((b) => b.textContent)
}

const github = {
  id: 'c1',
  slug: 'github',
  catalogId: 'github',
  name: 'GitHub',
  connected: true,
  status: 'active',
  connectUrl: '/settings/connections',
  tools: [{ name: 'github__list_pull_requests', mode: 'read' }],
}

describe('The suggestions under a new chat', () => {
  afterEach(() => setChatConnector('github', true))

  it('lead with what a connected account can do, then what the person already has', async () => {
    api({ enabled: true, template: 'chat', app: { name: 'pi-chat', phase: 'Running' } }, {
      'GET /api/connectors': { body: { items: [github, { ...github, id: 'c2', slug: 'slack', catalogId: 'slack', name: 'Slack', connected: false, status: undefined }] } },
      'GET /api/workspaces': { body: { items: [chatApp('Running'), ws('board', 'Board', 'Running', allReady())] } },
    })
    renderApp('/chat')
    await screen.findByRole('heading', { level: 1, name: 'How can I help?' })
    expect(await suggestions()).toEqual(['Review my open pull requests', "Summarize a repo's week", 'Improve one of my apps', DEFAULTS[0].label])
  })

  it('do not count the chat app as one of the person\'s apps', async () => {
    api({ enabled: true, template: 'chat', app: { name: 'pi-chat', phase: 'Running' } }, { 'GET /api/workspaces': { body: { items: [chatApp('Running')] } } })
    renderApp('/chat')
    await screen.findByRole('heading', { level: 1, name: 'How can I help?' })
    expect(await suggestions()).toEqual(DEFAULTS.map((s) => s.label))
  })

  it('drop a connector\'s when it is turned off in the composer', async () => {
    api({ enabled: true, template: 'chat', app: { name: 'pi-chat', phase: 'Running' } }, { 'GET /api/connectors': { body: { items: [github] } } })
    renderApp('/chat')
    await screen.findByRole('heading', { level: 1, name: 'How can I help?' })
    expect((await suggestions())[0]).toBe('Review my open pull requests')
    act(() => setChatConnector('github', false))
    expect(await suggestions()).toEqual(DEFAULTS.map((s) => s.label))
  })

  it('fall back to the defaults when what they draw on cannot be read', async () => {
    api({ enabled: true, template: 'chat' }, {
      'GET /api/connectors': { status: 409, body: { title: 'Connectors are off' } },
      'GET /api/jobs': { status: 500, body: { title: 'down' } },
      'GET /api/files': { status: 503, body: { title: 'opening', reason: 'HomeOpening' } },
    })
    renderApp('/chat')
    await screen.findByRole('heading', { level: 1, name: 'How can I help?' })
    expect(await suggestions()).toEqual(DEFAULTS.map((s) => s.label))
  })

  it('suggest exploring the home folder when it holds something and there are no apps or workflows', async () => {
    api({ enabled: true, template: 'chat' }, { 'GET /api/files': { body: { path: '', entries: [{ name: 'sales.csv', kind: 'file' }] } } })
    renderApp('/chat')
    await screen.findByRole('heading', { level: 1, name: 'How can I help?' })
    expect((await suggestions())[0]).toBe('Explore my files')
  })
})

describe('The chat at /chat', () => {
  it('asks how it can help, with the composer in the middle and suggestions under it, and starts no app', async () => {
    const calls = api({ enabled: true, template: 'chat' })
    renderApp('/chat')
    // The first render in this file is the slowest, and under a full parallel run it can pass the default 1s.
    const hello = await screen.findByRole('heading', { level: 1, name: 'How can I help?' }, { timeout: 3000 })
    // The product's mark sits above the heading, one drawing per theme, and does not move.
    const marks = [...(hello.closest('.chat-intro')?.querySelectorAll<HTMLImageElement>('.chat-mark img.brand-mark') ?? [])]
    expect(marks.map((m) => m.className)).toEqual(['brand-mark brand-logo-light', 'brand-mark brand-logo-dark'])
    expect(marks.every((m) => m.getAttribute('src'))).toBe(true)
    expect(document.querySelector('.chat-mark canvas')).toBeNull()
    expect((await composer()).getAttribute('placeholder')).toBe('Ask or build anything, or type / for commands')
    expect((await suggestions())).toEqual(DEFAULTS.map((s) => s.label))
    expect(screen.queryByRole('button', { name: /^Build with/ })).toBeNull()
    expect(screen.getByRole('link', { name: 'New chat' })).toBeTruthy()
    expect(calls.calls.filter((c) => c.method !== 'GET')).toEqual([])
  })

  it('fills the composer with a suggestion without sending it, and keeps the suggestions while typing', async () => {
    const calls = api({ enabled: true, template: 'chat', app: { name: 'pi-chat', phase: 'Running' } })
    renderApp('/chat')
    await userEvent.click(await screen.findByRole('button', { name: DEFAULTS[0].label }))
    expect((await composer()).value).toBe(DEFAULTS[0].prompt)
    await userEvent.type(await composer(), ' now')
    expect(screen.getByRole('list', { name: 'Suggestions' })).toBeTruthy()
    expect(calls.calls.filter((c) => c.method !== 'GET')).toEqual([])
  })

  it('creates the chat app once as the person starts typing, before anything is sent', async () => {
    let app: { name: string; phase: string } | undefined
    const calls = api(
      { enabled: true, template: 'chat' },
      {
        'GET /api/chat/status': () => ({ body: { enabled: true, template: 'chat', ...(app ? { app } : {}) } }),
        'POST /api/workspaces': () => {
          app = { name: 'pi-chat', phase: 'Starting' }
          return { status: 201, body: chatApp('Starting') }
        },
      },
    )
    renderApp('/chat')
    await userEvent.type(await composer(), 'Chart sales')
    await waitFor(() => expect(calls.count('POST', '/api/workspaces')).toBe(1))
    await userEvent.type(await composer(), ' by month')
    await new Promise((r) => setTimeout(r, 20))
    expect(calls.count('POST', '/api/workspaces')).toBe(1)
    expect(calls.calls.filter((c) => c.method === 'POST' && c.path.startsWith('/api/chat/'))).toEqual([])
  })

  it('starts a stopped chat app on focus in the composer', async () => {
    let phase = 'Stopped'
    const calls = api(
      { enabled: true, template: 'chat' },
      {
        'GET /api/chat/status': () => ({ body: { enabled: true, template: 'chat', app: { name: 'pi-chat', phase } } }),
        'POST /api/workspaces/pi-chat/start': () => {
          phase = 'Starting'
          return { body: chatApp('Starting') }
        },
      },
    )
    renderApp('/chat')
    await userEvent.click(await composer())
    await waitFor(() => expect(calls.count('POST', '/api/workspaces/pi-chat/start')).toBe(1))
    expect(calls.count('POST', '/api/workspaces')).toBe(0)
  })

  it('shows the model pi uses, with where to change it, and the connected accounts', async () => {
    api(
      { enabled: true, template: 'chat' },
      {
        'GET /api/connectors': {
          body: {
            items: [
              { id: 'c1', slug: 'github', name: 'GitHub', catalogId: 'github', connectUrl: '', connected: true },
              { id: 'c2', slug: 'slack', name: 'Slack', catalogId: 'slack', connectUrl: '', connected: false },
            ],
          },
        },
      },
      { ...agent, model: 'claude-sonnet-5' },
    )
    renderApp('/chat')
    await userEvent.click(await screen.findByRole('button', { name: 'Model: Sonnet 5' }))
    expect((await screen.findByRole('menuitem', { name: 'Change the model in Settings' })).getAttribute('href')).toBe('/settings/model')
    await userEvent.keyboard('{Escape}')
    const connectors = await screen.findByRole('button', { name: 'Connectors: 1 of 1 on' })
    expect(connectors.textContent).toBe('1')
    await userEvent.click(connectors)
    expect((await screen.findByRole('menuitemcheckbox', { name: 'GitHub' })).getAttribute('aria-checked')).toBe('true')
    expect(screen.queryByRole('menuitemcheckbox', { name: 'Slack' })).toBeNull()
    expect(screen.getByRole('menuitem', { name: 'Manage connectors' }).getAttribute('href')).toBe('/settings/connections')
  })

  it('has no memory menu in the composer, with memory on', async () => {
    const calls = api({ enabled: true, template: 'chat', app: { name: 'pi-chat', phase: 'Running' } }, { 'GET /api/memories': { body: [] } }, { ...agent, model: 'claude-sonnet-5' })
    renderApp('/chat')
    await screen.findByRole('button', { name: 'Model: Sonnet 5' })
    await waitFor(() => expect(calls.calls.some((c) => c.path === '/api/memories')).toBe(true))
    expect(screen.queryByRole('button', { name: /^Memory/ })).toBeNull()
  })

  it('fills the composer from ?prompt= without sending it, and drops it from the address', async () => {
    const calls = api({ enabled: true, template: 'chat', app: { name: 'pi-chat', phase: 'Running' } })
    renderApp('/chat?prompt=Build%20me%20a%20review%20board')
    const box = await composer()
    expect(box.value).toBe('Build me a review board')
    await waitFor(() => expect(document.activeElement).toBe(box))
    await waitFor(() => expect(location()).toBe('/chat'))
    expect(calls.calls.filter((c) => c.method !== 'GET')).toEqual([])
  })

  it('puts the cursor in a new chat’s composer with a mouse, and not on a touch screen', async () => {
    api({ enabled: true, template: 'chat', app: { name: 'pi-chat', phase: 'Running' } })
    vi.stubGlobal('matchMedia', (q: string) => ({ matches: false, media: q, addEventListener() {}, removeEventListener() {} }))
    renderApp('/chat')
    const touch = await composer()
    await new Promise((r) => setTimeout(r, 20))
    expect(document.activeElement).not.toBe(touch)
    cleanup()
    vi.stubGlobal('matchMedia', (q: string) => ({ matches: q === '(pointer: fine)', media: q, addEventListener() {}, removeEventListener() {} }))
    renderApp('/chat')
    const mouse = await composer()
    await waitFor(() => expect(document.activeElement).toBe(mouse))
    vi.unstubAllGlobals()
  })

  it('goes to the Apps page when chat is off or not the person’s', async () => {
    api({ enabled: false })
    renderApp('/chat')
    await waitFor(() => expect(location()).toBe('/apps'))
    expect(await screen.findByRole('heading', { level: 1, name: 'Apps' })).toBeTruthy()
  })

  it('tells a person with no model to add one in Settings, with no composer', async () => {
    api({ enabled: true, template: 'chat' }, {}, { ...agent, mode: 'login' })
    renderApp('/chat')
    const note = await screen.findByText('The chat needs a model before it can answer.')
    expect(within(note.closest('.banner') as HTMLElement).getByRole('link', { name: 'Settings' }).getAttribute('href')).toBe('/settings/model')
    expect(screen.queryByRole('textbox', { name: 'Message the chat' })).toBeNull()
  })

  it('creates the chat app on the first message, shows it starting, then streams the reply', async () => {
    let sent: unknown
    let app: { name: string; phase: string } | undefined
    const calls = api(
      { enabled: true, template: 'chat' },
      {
        'GET /api/chat/status': () => ({ body: { enabled: true, template: 'chat', ...(app ? { app } : {}) } }),
        'POST /api/workspaces': () => {
          app = { name: 'pi-chat', phase: 'Starting' }
          return { status: 201, body: chatApp('Starting') }
        },
        'GET /api/workspaces/pi-chat': { body: chatApp('Running') },
        'GET /api/workspaces/pi-chat/events': { body: { items: [] } },
        [`POST /api/chat/conversations/${CONV}/messages`]: reply('unused'),
      },
    )
    // The browser picks the id; answer whatever it is.
    const fetchMock = globalThis.fetch as unknown as (input: RequestInfo | URL, init?: RequestInit) => Promise<Response>
    globalThis.fetch = (async (input: RequestInfo | URL, init?: RequestInit) => {
      const req = input instanceof Request ? input : new Request(new URL(String(input), window.location.origin), init)
      if (req.method === 'POST' && /\/api\/chat\/conversations\/[^/]+\/messages$/.test(new URL(req.url).pathname)) {
        sent = await req.json()
        const r = reply('Here is the **plan**.')
        return new Response(r.body as string, { headers: r.headers })
      }
      return fetchMock(req)
    }) as typeof fetch

    renderApp('/chat')
    const box = await composer()
    await userEvent.type(box, 'Chart sales.csv by month{Enter}')
    await waitFor(() => expect(location()).toMatch(ID))
    expect(await (await log()).findByText('Chart sales.csv by month')).toBeTruthy()
    expect(calls.calls.find((c) => c.method === 'POST' && c.path === '/api/workspaces')?.body).toEqual({ displayName: 'Chat', template: 'chat', sample: true })
    expect(calls.count('POST', '/api/workspaces')).toBe(1)
    expect(await screen.findByText('plan')).toBeTruthy()
    expect(sent).toEqual({ text: 'Chart sales.csv by month' })
    // The finished reply is announced once, and the browser tab shows the title.
    await waitFor(() => expect(screen.getByText(/^The chat replied: Here is the/)).toBeTruthy())
    expect(document.title).toMatch(/^Chart sales\.csv by month · /)
    // Suggestions are only under a new chat's composer.
    expect(screen.queryByRole('list', { name: 'Suggestions' })).toBeNull()
  })

  it('lists a new conversation in the sidebar at once, and reads the list again when the reply ends', async () => {
    let saved: object[] = []
    const calls = api(
      { enabled: true, template: 'chat', app: { name: 'pi-chat', phase: 'Running' } },
      { 'GET /api/chat/conversations': () => ({ body: { items: saved } }) },
    )
    answerMessages(() => 'Here you go.')
    renderApp('/chat')
    await userEvent.type(await composer(), 'Chart sales by month{Enter}')
    // Pi has not saved it yet, and it is listed already.
    const all = await screen.findByRole('navigation', { name: 'All' })
    const link = await within(all).findByRole('link', { name: 'Chart sales by month' })
    expect(link.getAttribute('href')).toMatch(ID)
    const id = link.getAttribute('href')!.slice('/chat/'.length)
    saved = [{ id, title: 'Chart sales by month', createdAt: '2026-12-03T10:00:00Z', updatedAt: '2026-12-03T10:00:01Z' }]
    const before = calls.count('GET', '/api/chat/conversations')
    expect(await (await log()).findByText('Here you go.')).toBeTruthy()
    await waitFor(() => expect(calls.count('GET', '/api/chat/conversations')).toBeGreaterThan(before))
    expect(within(all).getAllByRole('link', { name: 'Chart sales by month' })).toHaveLength(1)
  })

  it('keeps a new conversation listed above earlier ones while the reply streams', async () => {
    const earlier = { id: CONV, title: 'Earlier chat', createdAt: '2026-12-02T10:00:00Z', updatedAt: '2026-12-02T10:00:01Z' }
    const calls = api(
      { enabled: true, template: 'chat', app: { name: 'pi-chat', phase: 'Running' } },
      { 'GET /api/chat/conversations': () => ({ body: { items: [earlier] } }) },
    )
    // The reply never ends, so pi never saves the conversation.
    const fetchMock = globalThis.fetch as unknown as (input: Request) => Promise<Response>
    globalThis.fetch = (async (input: RequestInfo | URL, init?: RequestInit) => {
      const req = input instanceof Request ? input : new Request(new URL(String(input), window.location.origin), init)
      if (req.method === 'POST' && /\/api\/chat\/conversations\/[^/]+\/messages$/.test(new URL(req.url).pathname)) return new Promise<Response>(() => {})
      return fetchMock(req)
    }) as typeof fetch
    renderApp('/chat')
    const all = await screen.findByRole('navigation', { name: 'All' })
    await within(all).findByRole('link', { name: 'Earlier chat' })
    const before = calls.count('GET', '/api/chat/conversations')
    await userEvent.type(await composer(), 'Chart sales by month{Enter}')
    // The sidebar reads the list again as the address moves to the new conversation.
    await waitFor(() => expect(calls.count('GET', '/api/chat/conversations')).toBeGreaterThan(before))
    await waitFor(() => expect(within(all).getAllByRole('link').map((a) => a.textContent)).toEqual(['Chart sales by month', 'Earlier chat']))
  })

  it('starts a stopped chat app before the first message, once', async () => {
    let phase = 'Stopped'
    const calls = api(
      { enabled: true, template: 'chat' },
      {
        'GET /api/chat/status': () => ({ body: { enabled: true, template: 'chat', app: { name: 'pi-chat', phase } } }),
        'POST /api/workspaces/pi-chat/start': () => {
          phase = 'Starting'
          return { body: chatApp('Starting') }
        },
        'GET /api/workspaces/pi-chat': [{ body: chatApp('Starting') }, { body: chatApp('Running') }],
        'GET /api/workspaces/pi-chat/events': { body: { items: [] } },
      },
    )
    renderApp('/chat')
    await userEvent.type(await composer(), 'Hello{Enter}')
    expect(await screen.findByText('Starting your chat app. This takes a minute the first time.')).toBeTruthy()
    // The sidebar says so too: its list waits for the app.
    expect(within(screen.getByRole('navigation', { name: 'All' })).getByText('Starting your chat app…')).toBeTruthy()
    expect(await screen.findByRole('list', { name: 'Startup steps' })).toBeTruthy()
    expect(calls.count('POST', '/api/workspaces/pi-chat/start')).toBe(1)
    expect(calls.count('POST', '/api/workspaces')).toBe(0)
  })

  it('shows the reply working as soon as a message is sent, before the chat app answers', async () => {
    const calls = api({ enabled: true, template: 'chat', app: { name: 'pi-chat', phase: 'Running' } })
    // The chat app has not answered yet.
    const sent = holdMessages(() => new Promise<Response>(() => {}))
    renderApp('/chat')
    await userEvent.type(await composer(), 'Hello{Enter}')
    const working = await (await log()).findByRole('button', { name: 'Working…' })
    expect(working.closest('[data-working]')).toBeTruthy()
    await waitFor(() => expect(sent.length).toBe(1), { timeout: 3000 })
    // The status read just now said the app runs: the message does not wait on another.
    expect(calls.count('GET', '/api/chat/status')).toBe(1)
  })

  it('shows the reply working once it started, until pi says something', async () => {
    const started = new ReadableStream<Uint8Array>({
      start(c) {
        c.enqueue(new TextEncoder().encode(`data: ${JSON.stringify({ type: 'start', messageId: 'm1' })}\n\ndata: ${JSON.stringify({ type: 'start-step' })}\n\n`))
      },
    })
    api({ enabled: true, template: 'chat', app: { name: 'pi-chat', phase: 'Running' } })
    holdMessages(async () => new Response(started, { headers: { 'Content-Type': 'text/event-stream', 'X-Vercel-Ai-Ui-Message-Stream': 'v1' } }))
    renderApp('/chat')
    await userEvent.type(await composer(), 'Hello{Enter}')
    await waitFor(async () => expect((await log()).getAllByRole('button', { name: 'Working…' })).toHaveLength(1), { timeout: 3000 })
  })

  it('keeps the sent message and the working reply on screen, without a gap, until pi writes', async () => {
    api({ enabled: true, template: 'chat', app: { name: 'pi-chat', phase: 'Running' } })
    const enc = new TextEncoder()
    let push: (o: object) => void = () => {}
    const body = new ReadableStream<Uint8Array>({ start: (c) => void (push = (o) => c.enqueue(enc.encode(`data: ${JSON.stringify(o)}\n\n`))) })
    holdMessages(async () => new Response(body, { headers: { 'Content-Type': 'text/event-stream', 'X-Vercel-Ai-Ui-Message-Stream': 'v1' } }))
    // What is on screen after each change: the sent message, and the working block (the same element, or a new one).
    const seen: string[] = []
    let block: Element | null = null
    const watch = new MutationObserver(() => {
      const asked = [...document.querySelectorAll('.chat-log p')].some((p) => p.textContent === 'Hello')
      const now = document.querySelector('.chat-log [data-working]')
      const state = `${asked ? 'asked' : '-'} ${now ? (block && now !== block ? 'new block' : 'working') : '-'}`
      block = now
      if (seen.at(-1) !== state) seen.push(state)
    })
    watch.observe(document.body, { subtree: true, childList: true, attributes: true })
    renderApp('/chat')
    await userEvent.type(await composer(), 'Hello{Enter}')
    await (await log()).findByRole('button', { name: 'Working…' })
    // The chat app answers: the reply starts, still with nothing said.
    push({ type: 'start', messageId: 'm1' })
    push({ type: 'start-step' })
    push({ type: 'text-start', id: 't1' })
    push({ type: 'text-delta', id: 't1', delta: 'Hi there' })
    expect(await screen.findByText('Hi there')).toBeTruthy()
    watch.disconnect()
    expect(seen).toEqual(['- -', 'asked working', 'asked -'])
  })

  it('stops a streaming reply, then takes a new message', async () => {
    let close: () => void = () => {}
    const body = new ReadableStream<Uint8Array>({
      start(c) {
        const enc = new TextEncoder()
        c.enqueue(enc.encode(`data: ${JSON.stringify({ type: 'start', messageId: 'm1' })}\n\ndata: ${JSON.stringify({ type: 'text-start', id: 't1' })}\n\ndata: ${JSON.stringify({ type: 'text-delta', id: 't1', delta: 'Working on it' })}\n\n`))
        close = () => {
          c.enqueue(enc.encode(`data: ${JSON.stringify({ type: 'text-end', id: 't1' })}\n\ndata: ${JSON.stringify({ type: 'finish', finishReason: 'stop' })}\n\ndata: [DONE]\n\n`))
          c.close()
        }
      },
    })
    const calls = api(
      { enabled: true, template: 'chat', app: { name: 'pi-chat', phase: 'Running' } },
      {
        [`GET /api/chat/conversations/${CONV}`]: { body: { id: CONV, messages: [{ id: 'u1', role: 'user', parts: [{ type: 'text', text: 'Earlier question' }] }] } },
        [`POST /api/chat/conversations/${CONV}/messages`]: { body, headers: { 'Content-Type': 'text/event-stream' } },
        [`POST /api/chat/conversations/${CONV}/stop`]: () => {
          close()
          return { status: 204 }
        },
      },
    )
    renderApp(`/chat/${CONV}`)
    expect(await (await log()).findByText('Earlier question')).toBeTruthy()
    const box = await composer()
    await userEvent.type(box, 'Go')
    await waitFor(() => expect((screen.getByRole('button', { name: 'Send' }) as HTMLButtonElement).disabled).toBe(false), { timeout: 3000 })
    await userEvent.type(box, '{Enter}')
    expect(await screen.findByText('Working on it', {}, { timeout: 3000 })).toBeTruthy()
    // The text box keeps focus while pi replies, and the next message can be typed; Enter does not send it yet.
    expect(box.disabled).toBe(false)
    expect(document.activeElement).toBe(box)
    await userEvent.type(box, 'Next{Enter}')
    expect(box.value).toBe('Next')
    expect(calls.count('POST', `/api/chat/conversations/${CONV}/messages`)).toBe(1)
    await userEvent.click(screen.getByRole('button', { name: 'Stop the reply' }))
    await waitFor(() => expect(calls.count('POST', `/api/chat/conversations/${CONV}/stop`)).toBe(1), { timeout: 3000 })
    await waitFor(() => expect((screen.getByRole('button', { name: 'Send' }) as HTMLButtonElement).disabled).toBe(false), { timeout: 3000 })
  })

  describe('Report a gap under a reply', () => {
    const PROMPT = "Tell us what went wrong. You can review it before it's sent."
    const open = async () => {
      api(
        { enabled: true, template: 'chat', app: { name: 'pi-chat', phase: 'Running' } },
        {
          'GET /api/gaps/status': { body: { enabled: true } },
          [`GET /api/chat/conversations/${CONV}`]: {
            body: { id: CONV, messages: [{ id: 'a1', role: 'assistant', parts: [{ type: 'text', text: 'It failed.', state: 'done' }] }] },
          },
        },
      )
      renderApp(`/chat/${CONV}`)
      await screen.findByText('It failed.')
    }
    const box = () => screen.getByRole('textbox') as HTMLTextAreaElement

    it('asks what went wrong in plain words, with no code in the chat box, and can be canceled', async () => {
      await open()
      await userEvent.type(box(), 'A draft')
      await userEvent.click(await screen.findByRole('button', { name: 'Report a gap about this reply' }))
      expect(box().placeholder).toBe(PROMPT)
      expect(document.activeElement).toBe(box())
      // What was being written stays.
      expect(box().value).toBe('A draft')
      expect(screen.getByText('Report a gap about a reply')).toBeTruthy()
      await userEvent.click(screen.getByRole('button', { name: 'Cancel the report' }))
      expect(screen.queryByText('Report a gap about a reply')).toBeNull()
      expect(box().placeholder).not.toBe(PROMPT)
      expect(box().value).toBe('A draft')
    })

    it('sends what is written as the report about that reply, then goes back to a normal message', async () => {
      await open()
      const sent = answerMessages(() => 'Drafted.')
      await userEvent.click(await screen.findByRole('button', { name: 'Report a gap about this reply' }))
      await userEvent.type(box(), 'The export is empty{Enter}')
      await waitFor(() => expect(sent).toHaveLength(1))
      expect(sent[0]).toMatchObject({
        text: expect.stringMatching(/^Report a gap: The export is empty\n\nIt is about your reply that starts "It failed." \(a1\)\.\n\nAttach this chat/),
      })
      expect(box().value).toBe('')
      expect(box().placeholder).not.toBe(PROMPT)
    })
  })

  it('loads a conversation again on reload, with its reasoning and tool calls', async () => {
    api(
      { enabled: true, template: 'chat', app: { name: 'pi-chat', phase: 'Running' } },
      {
        [`GET /api/chat/conversations/${CONV}`]: {
          body: {
            id: CONV,
            messages: [
              { id: 'u1', role: 'user', parts: [{ type: 'text', text: 'What is in this folder?' }] },
              {
                id: 'a1',
                role: 'assistant',
                parts: [
                  { type: 'step-start' },
                  { type: 'reasoning', text: 'List the files first.', state: 'done' },
                  { type: 'dynamic-tool', toolName: 'bash', toolCallId: 't1', state: 'output-available', input: { command: 'ls' }, output: { content: [{ type: 'text', text: 'app.py' }] } },
                  { type: 'text', text: 'One file: app.py.', state: 'done' },
                ],
              },
              { id: 's1', role: 'system', parts: [{ type: 'text', text: 'never shown' }] },
            ],
          },
        },
      },
    )
    renderApp(`/chat/${CONV}`)
    expect(await screen.findByText('One file: app.py.')).toBeTruthy()
    expect((await log()).getByText('What is in this folder?')).toBeTruthy()
    // A reply has no Copy under it.
    expect(screen.queryByRole('button', { name: 'Copy' })).toBeNull()
    expect(screen.queryByText('never shown')).toBeNull()
    // The reasoning and the tool call are one closed block, which says what was done.
    const work = screen.getByRole('button', { name: 'Thought and ran a command' })
    expect(work.getAttribute('aria-expanded')).toBe('false')
    expect(screen.queryByRole('button', { name: /Ran ls/ })).toBeNull()
    await userEvent.click(work)
    expect(screen.getByRole('button', { name: /Thought\s*, done/ })).toBeTruthy()
    await userEvent.click(screen.getByRole('button', { name: /Ran ls\s*, done/ }))
    expect(await screen.findByText('Command')).toBeTruthy()
  })

  it('groups a reloaded reply\u2019s steps in one block before its text, with a file viewer for a file it wrote', async () => {
    api(
      { enabled: true, template: 'chat', app: { name: 'pi-chat', phase: 'Running' } },
      {
        [`GET /api/chat/conversations/${CONV}`]: {
          body: {
            id: CONV,
            messages: [
              { id: 'u1', role: 'user', parts: [{ type: 'text', text: 'Make an app' }] },
              {
                id: 'a1',
                role: 'assistant',
                parts: [
                  { type: 'step-start' },
                  { type: 'reasoning', text: 'Write the file.', state: 'done' },
                  { type: 'dynamic-tool', toolName: 'write', toolCallId: 't1', state: 'output-available', input: { path: '/home/user/app.py', content: 'print("hi")' }, output: { content: [{ type: 'text', text: 'ok' }] } },
                  { type: 'step-start' },
                  { type: 'reasoning', text: 'Check it.', state: 'done' },
                  { type: 'dynamic-tool', toolName: 'read', toolCallId: 't2', state: 'output-available', input: { path: '/home/user/app.py' }, output: { content: [{ type: 'text', text: 'print("hi")' }] } },
                  { type: 'text', text: 'Done: app.py.', state: 'done' },
                ],
              },
            ],
          },
        },
      },
    )
    renderApp(`/chat/${CONV}`)
    const text = await screen.findByText('Done: app.py.')
    const works = (await log()).getAllByRole('button', { name: /^Thought, wrote a file and read a file$/ })
    expect(works).toHaveLength(1)
    expect(works[0].compareDocumentPosition(text) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
    await userEvent.click(works[0])
    // Both times pi reasoned are one line.
    expect(screen.getAllByRole('button', { name: /Thought\s*, done/ })).toHaveLength(1)
    await userEvent.click(screen.getByRole('button', { name: /Wrote app\.py/ }))
    expect((await screen.findByRole('region', { name: 'Contents of app.py' })).textContent).toContain('print("hi")')
  })

  it('keeps what pi said between steps in the block, in order, and the answer under it', async () => {
    api(
      { enabled: true, template: 'chat', app: { name: 'pi-chat', phase: 'Running' } },
      {
        [`GET /api/chat/conversations/${CONV}`]: {
          body: {
            id: CONV,
            messages: [
              { id: 'u1', role: 'user', parts: [{ type: 'text', text: 'Make an app' }] },
              {
                id: 'a1',
                role: 'assistant',
                parts: [
                  { type: 'step-start' },
                  { type: 'text', text: 'On it.', state: 'done' },
                  { type: 'reasoning', text: 'Look first.', state: 'done' },
                  { type: 'text', text: 'I will write the file now.', state: 'done' },
                  { type: 'dynamic-tool', toolName: 'write', toolCallId: 't1', state: 'output-available', input: { path: 'app.py', content: 'print("hi")' }, output: { content: [{ type: 'text', text: 'ok' }] } },
                  { type: 'text', text: 'Done: app.py.', state: 'done' },
                ],
              },
            ],
          },
        },
      },
    )
    renderApp(`/chat/${CONV}`)
    // The conversation's shape stands in for it while it loads.
    expect(await screen.findByText('Loading the conversation…')).toBeTruthy()
    const answer = await screen.findByText('Done: app.py.')
    expect(screen.queryByText('Loading the conversation…')).toBeNull()
    const work = (await log()).getByRole('button', { name: 'Thought and wrote a file' })
    const after = (a: Node, b: Node) => Boolean(a.compareDocumentPosition(b) & Node.DOCUMENT_POSITION_FOLLOWING)
    // Text before the first step stays over the block; the answer is under it.
    expect(after(screen.getByText('On it.'), work)).toBe(true)
    expect(after(work, answer)).toBe(true)
    expect(answer.closest('.work-steps')).toBeNull()
    // What pi said between steps is closed with them.
    expect(screen.queryByText('I will write the file now.')).toBeNull()
    await userEvent.click(work)
    const said = await screen.findByText('I will write the file now.')
    expect(said.closest('.work-steps')).toBeTruthy()
    expect(after(screen.getByRole('button', { name: /Thought\s*, done/ }), said)).toBe(true)
    expect(after(said, screen.getByRole('button', { name: /Wrote app\.py/ }))).toBe(true)
  })

  it('folds steps of one kind in a row into one line, which opens to the files as cards', async () => {
    const write = (n: number, path: string, content: string, over: object = {}) => ({ type: 'dynamic-tool', toolName: 'write', toolCallId: `w${n}`, state: 'output-available', input: { path, content }, output: { content: [{ type: 'text', text: 'ok' }] }, ...over })
    api(
      { enabled: true, template: 'chat', app: { name: 'pi-chat', phase: 'Running' } },
      {
        [`GET /api/chat/conversations/${CONV}`]: {
          body: {
            id: CONV,
            messages: [
              { id: 'u1', role: 'user', parts: [{ type: 'text', text: 'Make an app' }] },
              {
                id: 'a1',
                role: 'assistant',
                parts: [
                  { type: 'step-start' },
                  write(1, 'app.py', 'import os\nprint(os.name)\n'),
                  { type: 'step-start' },
                  write(2, 'util.ts', 'export const x = 1\n'),
                  write(3, 'README.md', '# App\n', { state: 'output-error', output: undefined, errorText: 'The disk is full.' }),
                  { type: 'dynamic-tool', toolName: 'bash', toolCallId: 'b1', state: 'output-available', input: { command: 'ls' }, output: { content: [{ type: 'text', text: 'app.py' }] } },
                  { type: 'text', text: 'Made the app.', state: 'done' },
                ],
              },
            ],
          },
        },
      },
    )
    renderApp(`/chat/${CONV}`)
    await screen.findByText('Made the app.')
    await userEvent.click(screen.getByRole('button', { name: 'Wrote 3 files and ran a command' }))
    // One line for the three writes; the lone command keeps its own.
    const group = screen.getByRole('button', { name: /Wrote 3 files\s*, done, 1 failed/ })
    expect(screen.getByRole('button', { name: /Ran ls\s*, done/ })).toBeTruthy()
    expect(screen.queryByRole('button', { name: /Wrote app\.py/ })).toBeNull()
    await userEvent.click(group)
    // The first file is open, the others are their headers; each says what it is.
    expect((await screen.findByRole('region', { name: 'Contents of app.py' })).textContent).toContain('print(os.name)')
    expect(screen.getByRole('button', { name: /app\.py\s*Python · 2 lines/ }).getAttribute('aria-expanded')).toBe('true')
    const second = screen.getByRole('button', { name: /util\.ts\s*TypeScript · 1 line/ })
    expect(second.getAttribute('aria-expanded')).toBe('false')
    expect(screen.getByRole('button', { name: /README\.md\s*Markdown · 1 line\s*Failed/ })).toBeTruthy()
    expect(screen.getByText('The disk is full.')).toBeTruthy()
    await userEvent.click(second)
    expect((await screen.findByRole('region', { name: 'Contents of util.ts' })).textContent).toContain('export const x = 1')
    expect(screen.getByRole('button', { name: 'Copy util.ts' })).toBeTruthy()
  })

  it('shows a change held for approval at the end of the reply, under its text, with the steps closed', async () => {
    api(
      { enabled: true, template: 'chat', app: { name: 'pi-chat', phase: 'Running' } },
      {
        'GET /api/connectors': { body: { items: [] } },
        'GET /api/plans/p4': {
          body: plan({
            id: 'p4',
            source: 'mcp:pi',
            requestedBy: { app: 'pi-chat', appName: 'pi chat', appKind: 'chat' },
            planned: { action: 'connector-call', target: 'notion__notion-create-pages', targetName: 'Notion', params: { arguments: '{"title":"Notes"}' }, summary: 'Notion: notion-create-pages', destructive: false, changes: [{ field: 'title', from: '', to: 'Notes' }] },
          }),
        },
        [`GET /api/chat/conversations/${CONV}`]: {
          body: {
            id: CONV,
            messages: [
              { id: 'u1', role: 'user', parts: [{ type: 'text', text: 'Save my notes' }] },
              {
                id: 'a1',
                role: 'assistant',
                parts: [
                  { type: 'step-start' },
                  { type: 'dynamic-tool', toolName: 'mcp__tapas__notion__notion-create-pages', toolCallId: 't1', state: 'output-available', input: { title: 'Notes' }, output: { content: [{ type: 'text', text: 'Held.' }] }, toolMetadata: { tapas: { kind: 'approval', planId: 'p4' } } },
                  { type: 'text', text: 'It goes in once you approve it.', state: 'done' },
                ],
              },
            ],
          },
        },
      },
    )
    renderApp(`/chat/${CONV}`)
    const text = await screen.findByText('It goes in once you approve it.')
    const card = await screen.findByRole('article', { name: /Create pages in Notion/ })
    expect(text.compareDocumentPosition(card) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
    expect(within(card).getByRole('button', { name: 'Create pages' })).toBeTruthy()
    // The steps are closed; the card does not fold away with them.
    expect(screen.getByRole('button', { name: 'Used a tool' }).getAttribute('aria-expanded')).toBe('false')
  })

  it('shows a live reply\u2019s steps in one open block while it works, keeps it open once done, and closes it on the next message', async () => {
    const enc = new TextEncoder()
    let go!: ReadableStreamDefaultController<Uint8Array>
    const send = (...chunks: object[]) => chunks.forEach((c) => go.enqueue(enc.encode(`data: ${JSON.stringify(c)}\n\n`)))
    api({ enabled: true, template: 'chat', app: { name: 'pi-chat', phase: 'Running' } })
    const fetchMock = globalThis.fetch as unknown as (input: Request) => Promise<Response>
    globalThis.fetch = (async (input: RequestInfo | URL, init?: RequestInit) => {
      const req = input instanceof Request ? input : new Request(new URL(String(input), window.location.origin), init)
      if (req.method === 'POST' && /\/messages$/.test(new URL(req.url).pathname))
        return new Response(new ReadableStream<Uint8Array>({ start: (c) => void (go = c) }), { headers: { 'Content-Type': 'text/event-stream', 'X-Vercel-Ai-Ui-Message-Stream': 'v1' } })
      return fetchMock(req)
    }) as typeof fetch

    renderApp('/chat')
    await userEvent.type(await composer(), 'Make an app{Enter}')
    await waitFor(() => expect(go).toBeTruthy())
    send({ type: 'start', messageId: 'm1' }, { type: 'start-step' }, { type: 'reasoning-start', id: 'r1' }, { type: 'reasoning-delta', id: 'r1', delta: 'Write the file first.' })
    // Working: the block is open, and the step running now is the box alone: "Thinking" once, with no line over it.
    const work = await screen.findByRole('button', { name: 'Working…' })
    expect(work.getAttribute('aria-expanded')).toBe('true')
    await waitFor(() => expect(document.querySelector('.work-live-title')?.textContent).toBe('Thinking, running'))
    // What pi thinks is not written out as it thinks it.
    expect(document.querySelector('.work-live-stream')?.textContent).not.toContain('Write the file first.')
    expect(screen.queryByRole('button', { name: /Thinking/ })).toBeNull()
    send(
      { type: 'reasoning-end', id: 'r1' },
      { type: 'tool-input-start', toolCallId: 'c1', toolName: 'write', dynamic: true },
      { type: 'tool-input-delta', toolCallId: 'c1', inputTextDelta: '{"path":"app.py","content":"print(1)' },
    )
    await waitFor(() => expect(document.querySelector('.work-live-title')?.textContent).toBe('Writing app.py, running'))
    expect(screen.queryByRole('button', { name: /Writing app\.py/ })).toBeNull()
    expect(screen.getByRole('button', { name: /Thought\s*, done/ }).getAttribute('aria-expanded')).toBe('false')
    expect(document.querySelectorAll('.work-live')).toHaveLength(1)
    await waitFor(() => expect(document.querySelector('.work-live-stream')?.textContent).toContain('print(1)'))
    expect(screen.getAllByRole('button', { name: 'Working…' })).toHaveLength(1)
    send(
      { type: 'tool-input-available', toolCallId: 'c1', toolName: 'write', input: { path: 'app.py', content: 'print(1)' }, dynamic: true },
      { type: 'tool-output-available', toolCallId: 'c1', output: { content: [{ type: 'text', text: 'ok' }] }, dynamic: true },
      { type: 'finish-step' },
      { type: 'start-step' },
      { type: 'text-start', id: 't1' },
      { type: 'text-delta', id: 't1', delta: 'Made app.py.' },
    )
    // Text is drawn in the block while pi works, where it is written: a step may still follow it.
    await waitFor(() => expect(screen.getByText('Made app.py.').closest('.work-steps')).toBeTruthy())
    // Once pi has said something the block has no header: the ring is beside what pi said, open.
    expect(screen.queryByRole('button', { name: 'Working…' })).toBeNull()
    expect(screen.getByText('Made app.py.').closest('.work-said')?.querySelector('.reply-mark')?.getAttribute('data-state')).toBe('thinking')
    expect(document.querySelectorAll('.reply-mark')).toHaveLength(1)
    send({ type: 'text-end', id: 't1' }, { type: 'finish-step' }, { type: 'finish', finishReason: 'stop' })
    go.enqueue(enc.encode('data: [DONE]\n\n'))
    go.close()
    // Done: the text after the last step is the answer, under the block.
    await waitFor(() => expect(screen.getByText('Made app.py.').closest('.work-steps')).toBeNull())
    const done = await screen.findByRole('button', { name: /^Worked for \d+s$/ })
    // The ring is beside the answer, closed.
    expect(screen.getByText('Made app.py.').closest('.reply-line')?.querySelector('.reply-mark')?.getAttribute('data-state')).toBe('done')
    expect(done.querySelector('.reply-mark')).toBeNull()
    // Written on screen, the block stays open, so nothing the person reads moves when the reply ends.
    expect(done.getAttribute('aria-expanded')).toBe('true')
    await waitFor(() => expect(document.querySelector('.work-live')).toBeNull())
    // The next message closes it.
    await userEvent.type(await composer(), 'Thanks{Enter}')
    await waitFor(() => expect(done.getAttribute('aria-expanded')).toBe('false'))
  })

  it('stops at a call held open for approval, shows its card there, and starts a new block once the person decided', async () => {
    const enc = new TextEncoder()
    let go!: ReadableStreamDefaultController<Uint8Array>
    const send = (...chunks: object[]) => chunks.forEach((c) => go.enqueue(enc.encode(`data: ${JSON.stringify(c)}\n\n`)))
    const change = {
      id: 'p4',
      source: 'mcp:pi',
      requestedBy: { app: 'pi-chat', appName: 'pi chat', appKind: 'chat' },
      planned: { action: 'connector-call', target: 'notion__notion-create-pages', targetName: 'Notion', params: { arguments: '{"title":"Notes"}' }, summary: 'Notion: notion-create-pages', destructive: false, changes: [{ field: 'title', from: '', to: 'Notes' }] },
    }
    const calls = api(
      { enabled: true, template: 'chat', app: { name: 'pi-chat', phase: 'Running' } },
      {
        'GET /api/connectors': { body: { items: [] } },
        'GET /api/plans/p4': { body: plan(change) },
        'POST /api/plans/p4/approve': { body: plan({ ...change, state: 'applied' }) },
      },
    )
    const fetchMock = globalThis.fetch as unknown as (input: Request) => Promise<Response>
    let sent = 0
    globalThis.fetch = (async (input: RequestInfo | URL, init?: RequestInit) => {
      const req = input instanceof Request ? input : new Request(new URL(String(input), window.location.origin), init)
      if (req.method === 'POST' && /\/messages$/.test(new URL(req.url).pathname)) {
        sent++
        return new Response(new ReadableStream<Uint8Array>({ start: (c) => void (go = c) }), { headers: { 'Content-Type': 'text/event-stream', 'X-Vercel-Ai-Ui-Message-Stream': 'v1' } })
      }
      return fetchMock(req)
    }) as typeof fetch

    renderApp('/chat')
    await userEvent.type(await composer(), 'Save my notes{Enter}')
    await waitFor(() => expect(go).toBeTruthy())
    const held = { tapas: { kind: 'approval', planId: 'p4', held: true } }
    send(
      { type: 'start', messageId: 'm1' },
      { type: 'start-step' },
      { type: 'tool-input-available', toolCallId: 'c1', toolName: 'mcp__tapas__notion__notion-create-pages', input: { title: 'Notes' }, dynamic: true },
      // Tapas keeps the call open and says which change it waits on.
      { type: 'tool-output-available', toolCallId: 'c1', output: { content: [{ type: 'text', text: '{"planId":"p4","state":"awaiting_approval"}' }] }, preliminary: true, dynamic: true, toolMetadata: held },
    )
    // Pi waits: the block says so, and the card is under it.
    const waiting = await screen.findByRole('button', { name: 'Waiting for you…' })
    expect(waiting.getAttribute('aria-expanded')).toBe('true')
    expect(screen.queryByRole('button', { name: 'Working…' })).toBeNull()
    const card = await screen.findByRole('article', { name: /Create pages in Notion/ })
    expect(waiting.compareDocumentPosition(card) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
    await userEvent.click(within(card).getByRole('button', { name: 'Create pages' }))
    await waitFor(() => expect(calls.count('POST', '/api/plans/p4/approve')).toBe(1))
    // The call returns with what the approved call answered, and pi goes on.
    send(
      { type: 'tool-output-available', toolCallId: 'c1', output: { content: [{ type: 'text', text: 'Made the page.' }] }, dynamic: true, toolMetadata: held },
      { type: 'finish-step' },
      { type: 'start-step' },
      { type: 'tool-input-available', toolCallId: 'c2', toolName: 'bash', input: { command: 'ls' }, dynamic: true },
    )
    // What pi does next is a new block, under the card; the first one closes to how long it took.
    const first = await screen.findByRole('button', { name: /^Worked for \d+s$/ })
    await waitFor(() => expect(first.getAttribute('aria-expanded')).toBe('false'))
    const next = await screen.findByRole('button', { name: 'Working…' })
    expect(first.compareDocumentPosition(card) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
    expect(card.compareDocumentPosition(next) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
    send(
      { type: 'tool-output-available', toolCallId: 'c2', output: { content: [{ type: 'text', text: 'notes.md' }] }, dynamic: true },
      { type: 'finish-step' },
      { type: 'start-step' },
      { type: 'text-start', id: 't1' },
      { type: 'text-delta', id: 't1', delta: 'Saved your notes.' },
      { type: 'text-end', id: 't1' },
      { type: 'finish-step' },
      { type: 'finish', finishReason: 'stop' },
    )
    go.enqueue(enc.encode('data: [DONE]\n\n'))
    go.close()
    const answer = await screen.findByText('Saved your notes.')
    await waitFor(() => expect(answer.closest('.work-steps')).toBeNull())
    expect(card.compareDocumentPosition(answer) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
    // Pi had the call's result: the chat sent it nothing more.
    expect(sent).toBe(1)
  })

  it('says a conversation that does not exist is gone, with a way to start again', async () => {
    api(
      { enabled: true, template: 'chat', app: { name: 'pi-chat', phase: 'Running' } },
      { [`GET /api/chat/conversations/${CONV}`]: { status: 404, body: { title: 'There is no such conversation.' } } },
    )
    renderApp(`/chat/${CONV}`)
    const gone = await screen.findByRole('alert')
    expect(within(gone).getByText('There is no such conversation.')).toBeTruthy()
    expect(within(gone).getByRole('link', { name: 'Start a new chat' }).getAttribute('href')).toBe('/chat')
  })

  it('does not create a chat app to reload a conversation when the person has none', async () => {
    const calls = api({ enabled: true, template: 'chat' })
    renderApp(`/chat/${CONV}`)
    const gone = await screen.findByRole('alert')
    expect(within(gone).getByText('There is no such conversation.')).toBeTruthy()
    expect(within(gone).getByRole('link', { name: 'Start a new chat' }).getAttribute('href')).toBe('/chat')
    expect(calls.calls.filter((c) => c.method !== 'GET')).toEqual([])
  })

  it('keeps a message whose chat app failed to start, and sends it and the next when asked again', async () => {
    api(
      { enabled: true, template: 'chat', app: { name: 'pi-chat', phase: 'Stopped' } },
      {
        // The first refusal is the start on focus, which shows nowhere; the second is the first message's.
        'POST /api/workspaces/pi-chat/start': [{ status: 503, body: { title: 'No machine has room.' } }, { status: 503, body: { title: 'No machine has room.' } }, { body: chatApp('Running') }],
        'GET /api/workspaces/pi-chat': { body: chatApp('Running') },
        'GET /api/workspaces/pi-chat/events': { body: { items: [] } },
      },
    )
    const sent = answerMessages((n) => `Done ${n}.`)
    renderApp('/chat')
    await userEvent.type(await composer(), 'First try{Enter}')
    expect(await screen.findByText('No machine has room.')).toBeTruthy()
    expect((await log()).getByText('First try')).toBeTruthy()
    await userEvent.type(await composer(), 'Second try{Enter}')
    expect(await (await log()).findByText('Done 2.', {}, { timeout: 3000 })).toBeTruthy()
    expect(sent).toEqual([{ text: 'First try' }, { text: 'Second try' }])
    expect((await log()).getByText('First try')).toBeTruthy()
  })

  it('does not send the first message again on coming back to its conversation', async () => {
    let conv = ''
    api({ enabled: true, template: 'chat', app: { name: 'pi-chat', phase: 'Running' } })
    const sent = answerMessages(
      () => 'Deleted.',
      (id) => ({ id, messages: [{ id: 'u1', role: 'user', parts: [{ type: 'text', text: 'Delete old files' }] }, { id: 'a1', role: 'assistant', parts: [{ type: 'text', text: 'Deleted.', state: 'done' }] }] }),
    )
    renderApp('/chat')
    await userEvent.type(await composer(), 'Delete old files{Enter}')
    expect(await (await log()).findByText('Deleted.')).toBeTruthy()
    conv = location()
    await userEvent.click(screen.getByRole('link', { name: 'New chat' }))
    await waitFor(() => expect(location()).toBe('/chat'))
    act(() => go(-1))
    await waitFor(() => expect(location()).toBe(conv))
    expect(await (await log()).findByText('Deleted.')).toBeTruthy()
    expect(sent).toEqual([{ text: 'Delete old files' }])
  })

  it('does not send the first message again after opening another conversation and coming back', async () => {
    const OTHER = '22222222-2222-4333-8444-555555555555'
    api({ enabled: true, template: 'chat', app: { name: 'pi-chat', phase: 'Running' } })
    const sent = answerMessages(
      () => 'Deleted.',
      (id) => ({
        id,
        messages:
          id === OTHER
            ? [{ id: 'u1', role: 'user', parts: [{ type: 'text', text: 'Chart sales by month' }] }]
            : [{ id: 'u1', role: 'user', parts: [{ type: 'text', text: 'Delete old files' }] }, { id: 'a1', role: 'assistant', parts: [{ type: 'text', text: 'Deleted.', state: 'done' }] }],
      }),
    )
    renderApp('/chat')
    await userEvent.type(await composer(), 'Delete old files{Enter}')
    expect(await (await log()).findByText('Deleted.')).toBeTruthy()
    const first = location()
    // Straight to another conversation, as Conversations does, then back.
    act(() => go(`/chat/${OTHER}`))
    expect(await (await log()).findByText('Chart sales by month')).toBeTruthy()
    act(() => go(first))
    expect(await (await log()).findByText('Deleted.')).toBeTruthy()
    await new Promise((r) => setTimeout(r, 100))
    expect(sent).toEqual([{ text: 'Delete old files' }])
  })

  it('shows what was sent since, on reopening a conversation', async () => {
    const saved: object[] = [asked, answered]
    let reads = 0
    api(running)
    answerMessages(
      () => 'Fried dough.',
      (id) => {
        reads++
        return { id, messages: [...saved] }
      },
    )
    renderApp(`/chat/${CONV}`)
    await (await log()).findByText('Small plates.')
    await userEvent.type(await composer(), 'And churros?{Enter}')
    expect(await (await log()).findByText('Fried dough.')).toBeTruthy()
    // Pi saves the exchange; the page leaves, then comes back.
    saved.push({ ...asked, id: 'u2', parts: [{ type: 'text', text: 'And churros?' }] }, { ...answered, id: 'a2', parts: [{ type: 'text', text: 'Fried dough.', state: 'done' }] })
    await userEvent.click(screen.getByRole('link', { name: 'New chat' }))
    await waitFor(() => expect(location()).toBe('/chat'))
    act(() => go(-1))
    await waitFor(() => expect(location()).toBe(`/chat/${CONV}`))
    const l = await log()
    expect(await l.findByText('Fried dough.')).toBeTruthy()
    expect(l.getByText('And churros?')).toBeTruthy()
    expect(reads).toBe(2)
  })

  it('stays in the conversation when a check of chat’s status fails', { timeout: 10_000 }, async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true })
    let down = false
    api(
      () => (down ? { status: 503, body: { title: 'The gateway is busy.' } } : { body: { enabled: true, template: 'chat', app: { name: 'pi-chat', phase: 'Running' } } }),
      {
        [`GET /api/chat/conversations/${CONV}`]: conv([asked, answered]),
        // The app stopped: the gateway refuses the message, and the page asks for chat's status again.
        [`POST /api/chat/conversations/${CONV}/messages`]: () => {
          down = true
          return { status: 409, body: { title: 'Your chat app is not running. Start it, then try again.', reason: 'ChatNotRunning' } }
        },
      },
    )
    renderApp(`/chat/${CONV}`)
    await (await log()).findByText('Small plates.')
    await userEvent.type(await composer(), 'And churros?{Enter}')
    // A 503 is tried three times, about three seconds, before it shows.
    await passUntil(() => screen.getByText('The gateway is busy.'))
    // A move to Apps would follow the failure by a render or two.
    await act(() => vi.advanceTimersByTimeAsync(300))
    expect(location()).toBe(`/chat/${CONV}`)
  })

})

describe('links in a reply', () => {
  it('opens a link into Tapas at once, and asks before any other', async () => {
    const opened = vi.spyOn(window, 'open').mockReturnValue(null)
    const app = `${window.location.origin}/u/${me.id}/sales/`
    const theirs = `${window.location.origin}/u/bob-bbbbbbbb/report/`
    api(
      { enabled: true, template: 'chat', app: { name: 'pi-chat', phase: 'Running' } },
      {
        [`GET /api/chat/conversations/${CONV}`]: {
          body: {
            id: CONV,
            messages: [
              { id: 'u1', role: 'user', parts: [{ type: 'text', text: 'Build it' }] },
              { id: 'a1', role: 'assistant', parts: [{ type: 'text', text: `Open [Sales](${app}) or [Bob's report](${theirs}), or read [the docs](https://example.com/docs).`, state: 'done' }] },
            ],
          },
        },
      },
    )
    renderApp(`/chat/${CONV}`)
    await userEvent.click(await (await log()).findByRole('button', { name: 'Sales' }))
    await waitFor(() => expect(opened).toHaveBeenCalledWith(app, '_blank', 'noreferrer'))
    expect(screen.queryByRole('alertdialog')).toBeNull()

    opened.mockClear()
    await userEvent.click((await log()).getByRole('button', { name: 'the docs' }))
    const ask = await screen.findByRole('alertdialog', { name: 'Open this link?' })
    expect(within(ask).getByText('https://example.com/docs')).toBeTruthy()
    expect(opened).not.toHaveBeenCalled()
    await userEvent.click(within(ask).getByRole('button', { name: 'Open link' }))
    expect(opened).toHaveBeenCalledWith('https://example.com/docs', '_blank', 'noreferrer')
    expect(screen.queryByRole('alertdialog')).toBeNull()

    // Another person's app on this host asks too.
    opened.mockClear()
    await userEvent.click((await log()).getByRole('button', { name: "Bob's report" }))
    expect(within(await screen.findByRole('alertdialog', { name: 'Open this link?' })).getByText(theirs)).toBeTruthy()
    expect(opened).not.toHaveBeenCalled()
    opened.mockRestore()
  })

  it('counts only this address, and the person’s own apps, as Tapas', () => {
    expect(ownAddress('/u/u-1/sales/', 'u-1')).toBe(true)
    expect(ownAddress(`${window.location.origin}/u/u-1/sales/`, 'u-1')).toBe(true)
    expect(ownAddress('/apps/sales', 'u-1')).toBe(true)
    expect(ownAddress('/u/bob-bbbbbbbb/report/', 'u-1')).toBe(false)
    expect(ownAddress('/u/u-1/sales/', undefined)).toBe(false)
    expect(ownAddress('https://example.com/u/u-1/sales/', 'u-1')).toBe(false)
    expect(ownAddress('javascript:alert(1)', 'u-1')).toBe(false)
    // The gateway routes on the decoded path, so an escaped /u/ is an app's address too.
    expect(ownAddress('/%75/bob-bbbbbbbb/report/', 'u-1')).toBe(false)
    expect(ownAddress('/%75/u-1/sales/', 'u-1')).toBe(true)
    expect(ownAddress('/u/u-1%2F..%2Fbob-bbbbbbbb/report/', 'u-1')).toBe(false)
    expect(ownAddress('/u/u-1/../bob-bbbbbbbb/report/', 'u-1')).toBe(false)
    expect(ownAddress('/%E0%A4%A/', 'u-1')).toBe(false)
  })

  it('asks before opening a link in pi\u2019s reasoning', async () => {
    const opened = vi.spyOn(window, 'open').mockReturnValue(null)
    api(running, {
      [`GET /api/chat/conversations/${CONV}`]: conv([
        asked,
        { id: 'a1', role: 'assistant', parts: [{ type: 'reasoning', text: 'See [the docs](https://example.com/docs).', state: 'done' }, { type: 'text', text: 'Small plates.', state: 'done' }] },
      ]),
    })
    renderApp(`/chat/${CONV}`)
    await (await log()).findByText('Small plates.')
    await userEvent.click(screen.getByRole('button', { name: 'Thought' }))
    await userEvent.click(screen.getByRole('button', { name: /Thought\s*, done/ }))
    await userEvent.click(await (await log()).findByRole('button', { name: 'the docs' }))
    expect(await screen.findByRole('alertdialog', { name: 'Open this link?' })).toBeTruthy()
    expect(opened).not.toHaveBeenCalled()
    opened.mockRestore()
  })
})

const conv = (messages: object[], replying = false) => ({ body: { id: CONV, messages, ...(replying ? { replying: true } : {}) } })
const asked = { id: 'u1', role: 'user', parts: [{ type: 'text', text: 'Tell me about tapas' }] }
const answered = { id: 'a1', role: 'assistant', parts: [{ type: 'text', text: 'Small plates.', state: 'done' }] }
const running = { enabled: true, template: 'chat', app: { name: 'pi-chat', phase: 'Running' } } as const

describe('a conversation that goes wrong, or is reloaded mid-reply', () => {
  it('follows a reply that was streaming when the page reloaded', async () => {
    const calls = api(running, {
      [`GET /api/chat/conversations/${CONV}`]: conv([asked], true),
      [`GET /api/chat/conversations/${CONV}/stream`]: reply('Tapas are small plates.'),
    })
    renderApp(`/chat/${CONV}`)
    const l = await log()
    expect(await l.findByText('Tapas are small plates.')).toBeTruthy()
    expect(l.getAllByText('Tell me about tapas')).toHaveLength(1)
    expect(calls.count('POST', `/api/chat/conversations/${CONV}/messages`)).toBe(0)
  })

  it('shows the saved reply when it ended before it could be followed', async () => {
    api(running, {
      [`GET /api/chat/conversations/${CONV}`]: [conv([asked], true), conv([asked, answered])],
      [`GET /api/chat/conversations/${CONV}/stream`]: { status: 204 },
    })
    renderApp(`/chat/${CONV}`)
    expect(await (await log()).findByText('Small plates.')).toBeTruthy()
  })

  it('starts a chat app that stopped while the page was open, then sends the message', async () => {
    let phase = 'Running'
    const calls = api(
      { enabled: true, template: 'chat' },
      {
        'GET /api/chat/status': () => ({ body: { enabled: true, template: 'chat', app: { name: 'pi-chat', phase } } }),
        [`GET /api/chat/conversations/${CONV}`]: conv([asked, answered]),
        [`POST /api/chat/conversations/${CONV}/messages`]: [
          () => {
            phase = 'Stopped'
            return { status: 409, body: { title: 'Your chat app is not running. Start it, then try again.', reason: 'ChatNotRunning' } }
          },
          reply('Back again.'),
        ],
        'POST /api/workspaces/pi-chat/start': () => {
          phase = 'Running'
          return { body: chatApp('Starting') }
        },
        'GET /api/workspaces/pi-chat': () => ({ body: chatApp(phase) }),
        'GET /api/workspaces/pi-chat/events': { body: { items: [] } },
      },
    )
    renderApp(`/chat/${CONV}`)
    await (await log()).findByText('Small plates.')
    await userEvent.type(await composer(), 'And churros?{Enter}')
    const l = await log()
    expect(await l.findByText('Back again.', {}, { timeout: 3000 })).toBeTruthy()
    expect(calls.count('POST', '/api/workspaces/pi-chat/start')).toBe(1)
    expect(calls.count('POST', `/api/chat/conversations/${CONV}/messages`)).toBe(2)
    expect(l.getAllByText('And churros?')).toHaveLength(1)
    expect(screen.queryByText(/not running/)).toBeNull()
  })

  it.each([
    ['too many replies at once', { status: 429, body: { title: 'Too many conversations are replying at once. Wait for one to finish, then try again.', reason: 'ChatTooMany' } }, /Too many conversations/],
    ['pi failed', { status: 502, body: { title: 'Your chat app did not answer. Try again in a moment.', reason: 'ChatUnavailable' } }, /did not answer/],
    ['a field is refused', { status: 422, body: { title: 'Unprocessable Entity', detail: 'Something in this form is not valid. Check it and try again.', errors: [{ location: 'body.images', message: 'Send at most 4 images, each one of the message\'s files and a PNG, JPEG, GIF or WebP image.' }] } }, /Send at most 4 images/],
    ['the model refused', sse({ type: 'start', messageId: 'm1' }, { type: 'error', errorText: 'The model refused: rate limit reached.' }), /rate limit reached/],
    ['pi stopped mid-reply', sse({ type: 'start', messageId: 'm1' }, { type: 'error', errorText: 'Pi stopped before the reply was finished.' }), /Pi stopped before/],
  ])('says so when %s, and tries again on ask', async (_, first, words) => {
    const calls = api(running, {
      [`GET /api/chat/conversations/${CONV}`]: conv([asked, answered]),
      [`POST /api/chat/conversations/${CONV}/messages`]: [first as Reply, reply('Second time lucky.')],
    })
    renderApp(`/chat/${CONV}`)
    await (await log()).findByText('Small plates.')
    await userEvent.type(await composer(), 'And churros?{Enter}')
    expect(await screen.findByText(words)).toBeTruthy()
    await userEvent.click(screen.getByRole('button', { name: 'Try again' }))
    const l = await log()
    expect(await l.findByText('Second time lucky.')).toBeTruthy()
    expect(l.getAllByText('And churros?')).toHaveLength(1)
    const sent = calls.calls.filter((c) => c.method === 'POST' && c.path.endsWith('/messages')).map((c) => c.body)
    expect(sent).toEqual([{ text: 'And churros?' }, { text: 'And churros?' }])
  })

  it('reconnects on its own after a dropped connection, with the saved reply', async () => {
    api(running, {
      [`GET /api/chat/conversations/${CONV}`]: [conv([asked, answered]), conv([asked, answered, { ...asked, id: 'u2', parts: [{ type: 'text', text: 'And churros?' }] }, { ...answered, id: 'a2', parts: [{ type: 'text', text: 'Fried dough.', state: 'done' }] }])],
      [`POST /api/chat/conversations/${CONV}/messages`]: () => {
        throw new TypeError('Failed to fetch')
      },
    })
    renderApp(`/chat/${CONV}`)
    await (await log()).findByText('Small plates.')
    await userEvent.type(await composer(), 'And churros?{Enter}')
    expect(await (await log()).findByText('Fried dough.')).toBeTruthy()
    expect(screen.queryByText('The connection to your chat app dropped.')).toBeNull()
  })

  it('says the connection dropped when reconnecting on its own fails too, and reconnects on ask', async () => {
    const drop = () => {
      throw new TypeError('Failed to fetch')
    }
    const calls = api(running, {
      [`GET /api/chat/conversations/${CONV}`]: [conv([asked, answered]), drop, conv([asked, answered, { ...asked, id: 'u2', parts: [{ type: 'text', text: 'And churros?' }] }, { ...answered, id: 'a2', parts: [{ type: 'text', text: 'Fried dough.', state: 'done' }] }])],
      [`POST /api/chat/conversations/${CONV}/messages`]: drop,
    })
    renderApp(`/chat/${CONV}`)
    await (await log()).findByText('Small plates.')
    await userEvent.type(await composer(), 'And churros?{Enter}')
    expect(await screen.findByText('The connection to your chat app dropped.')).toBeTruthy()
    expect(calls.count('GET', `/api/chat/conversations/${CONV}`)).toBe(2)
    await userEvent.click(screen.getByRole('button', { name: 'Reconnect' }))
    expect(await (await log()).findByText('Fried dough.')).toBeTruthy()
    expect(screen.queryByText('The connection to your chat app dropped.')).toBeNull()
  })

  it('reconnects on its own to a reply that is still streaming, and follows it', async () => {
    const calls = api(running, {
      [`GET /api/chat/conversations/${CONV}`]: [conv([asked, answered]), conv([asked, answered, { ...asked, id: 'u2', parts: [{ type: 'text', text: 'And churros?' }] }], true)],
      [`POST /api/chat/conversations/${CONV}/messages`]: () => {
        throw new TypeError('Failed to fetch')
      },
      [`GET /api/chat/conversations/${CONV}/stream`]: reply('Fried dough.'),
    })
    renderApp(`/chat/${CONV}`)
    await (await log()).findByText('Small plates.')
    await userEvent.type(await composer(), 'And churros?{Enter}')
    expect(await (await log()).findByText('Fried dough.')).toBeTruthy()
    expect(calls.count('GET', `/api/chat/conversations/${CONV}/stream`)).toBe(1)
  })

  it('stops saying it reconnects once the connection is back, while the reply still streams', async () => {
    api(running, {
      [`GET /api/chat/conversations/${CONV}`]: [conv([asked, answered]), conv([asked, answered, { ...asked, id: 'u2', parts: [{ type: 'text', text: 'And churros?' }] }], true)],
      [`POST /api/chat/conversations/${CONV}/messages`]: () => {
        throw new TypeError('Failed to fetch')
      },
    })
    const enc = new TextEncoder()
    let answer!: (r: Response) => void
    let go!: ReadableStreamDefaultController<Uint8Array>
    const send = (...chunks: object[]) => chunks.forEach((c) => go.enqueue(enc.encode(`data: ${JSON.stringify(c)}\n\n`)))
    const fetchMock = globalThis.fetch as unknown as (input: Request) => Promise<Response>
    globalThis.fetch = (async (input: RequestInfo | URL, init?: RequestInit) => {
      const req = input instanceof Request ? input : new Request(new URL(String(input), window.location.origin), init)
      if (new URL(req.url).pathname.endsWith('/stream')) return new Promise<Response>((resolve) => void (answer = resolve))
      return fetchMock(req)
    }) as typeof fetch

    renderApp(`/chat/${CONV}`)
    await (await log()).findByText('Small plates.')
    await userEvent.type(await composer(), 'And churros?{Enter}')
    // The reply's stream has not answered yet.
    expect(await screen.findByText('Reconnecting to your chat app.')).toBeTruthy()
    await waitFor(() => expect(answer).toBeTruthy())
    expect(screen.getByText('Reconnecting to your chat app.')).toBeTruthy()
    answer(new Response(new ReadableStream<Uint8Array>({ start: (c) => void (go = c) }), { headers: { 'Content-Type': 'text/event-stream', 'X-Vercel-Ai-Ui-Message-Stream': 'v1' } }))
    // Connected, before the reply says anything, and while it is written.
    await waitFor(() => expect(screen.queryByText('Reconnecting to your chat app.')).toBeNull())
    send({ type: 'start', messageId: 'm1' }, { type: 'text-start', id: 't1' }, { type: 'text-delta', id: 't1', delta: 'Fried dough.' })
    expect(await (await log()).findByText('Fried dough.')).toBeTruthy()
    expect(screen.queryByText('Reconnecting to your chat app.')).toBeNull()
    expect(screen.getByRole('button', { name: /^Stop/ })).toBeTruthy()
    send({ type: 'text-end', id: 't1' }, { type: 'finish', finishReason: 'stop' })
    go.close()
    await waitFor(() => expect(screen.queryByRole('button', { name: /^Stop/ })).toBeNull())
    expect(screen.queryByText('Reconnecting to your chat app.')).toBeNull()
  })

  it('says a conversation could not load, and loads it on ask', async () => {
    api(running, {
      [`GET /api/chat/conversations/${CONV}`]: [{ status: 502, body: { title: 'Your chat app did not answer. Try again in a moment.', reason: 'ChatUnavailable' } }, conv([asked, answered])],
    })
    renderApp(`/chat/${CONV}`)
    expect(await screen.findByText(/did not answer/)).toBeTruthy()
    await userEvent.click(screen.getByRole('button', { name: 'Try again' }))
    expect(await (await log()).findByText('Small plates.')).toBeTruthy()
    expect(screen.queryByText(/did not answer/)).toBeNull()
    await userEvent.type(await composer(), 'More')
    await waitFor(() => expect((screen.getByRole('button', { name: 'Send' }) as HTMLButtonElement).disabled).toBe(false))
  })

  it('creates the chat app again when it was deleted while the page was open, then sends the message', async () => {
    let app: { name: string; phase: string } | undefined = { name: 'pi-chat', phase: 'Running' }
    const calls = api(
      { enabled: true, template: 'chat' },
      {
        'GET /api/chat/status': () => ({ body: { enabled: true, template: 'chat', ...(app ? { app } : {}) } }),
        [`GET /api/chat/conversations/${CONV}`]: conv([asked, answered]),
        [`POST /api/chat/conversations/${CONV}/messages`]: [
          () => {
            app = undefined
            return { status: 404, body: { title: 'You have no chat app.', reason: 'ChatNoApp' } }
          },
          reply('Made again.'),
        ],
        'POST /api/workspaces': () => {
          app = { name: 'pi-chat', phase: 'Running' }
          return { status: 201, body: chatApp('Starting') }
        },
        'GET /api/workspaces/pi-chat': () => ({ body: chatApp(app?.phase ?? 'Starting') }),
        'GET /api/workspaces/pi-chat/events': { body: { items: [] } },
      },
    )
    renderApp(`/chat/${CONV}`)
    await (await log()).findByText('Small plates.')
    await userEvent.type(await composer(), 'And churros?{Enter}')
    expect(await (await log()).findByText('Made again.', {}, { timeout: 3000 })).toBeTruthy()
    expect(calls.count('POST', '/api/workspaces')).toBe(1)
    expect(calls.count('POST', `/api/chat/conversations/${CONV}/messages`)).toBe(2)
  })

  it('follows the reply another tab is streaming', async () => {
    api(running, {
      [`GET /api/chat/conversations/${CONV}`]: conv([asked, answered]),
      [`POST /api/chat/conversations/${CONV}/messages`]: { status: 409, body: { title: 'A reply is still streaming. Wait for it to finish, or stop it.', reason: 'ChatBusy' } },
      [`GET /api/chat/conversations/${CONV}/stream`]: reply('From the other tab.'),
    })
    renderApp(`/chat/${CONV}`)
    await (await log()).findByText('Small plates.')
    await userEvent.type(await composer(), 'And churros?{Enter}')
    expect(await screen.findByText(/still streaming/)).toBeTruthy()
    await userEvent.click(screen.getByRole('button', { name: 'Follow the reply' }))
    expect(await (await log()).findByText('From the other tab.')).toBeTruthy()
  })

  it('starts a chat app that failed to start again on ask', async () => {
    const calls = api(
      { enabled: true, template: 'chat', app: { name: 'pi-chat', phase: 'Stopped' } },
      {
        'POST /api/workspaces/pi-chat/start': { body: chatApp('Starting') },
        'GET /api/workspaces/pi-chat': { body: chatApp('Failed') },
        'GET /api/workspaces/pi-chat/events': { body: { items: [] } },
      },
    )
    renderApp(`/chat/${CONV}`)
    expect(await screen.findByText(/did not start/)).toBeTruthy()
    await userEvent.click(screen.getByRole('button', { name: 'Try again' }))
    await waitFor(() => expect(calls.count('POST', '/api/workspaces/pi-chat/start')).toBe(2))
  })

  it('tells a person over their spending limit what they spent, their limit and when it resets, in place of the error', async () => {
    const overLimit = { enabled: true, over: true, spent: '10.25', limit: '10', source: 'default', resetsAt: '2027-01-01T00:00:00Z' }
    const calls = api(running, {
      [`GET /api/chat/conversations/${CONV}`]: conv([asked, answered]),
      [`POST /api/chat/conversations/${CONV}/messages`]: [
        sse({ type: 'start', messageId: 'm1' }, { type: 'error', errorText: '429 You have reached your spending limit.' }),
        reply('Second time lucky.'),
      ],
      'GET /api/ai/limit': [{ body: overLimit }, { body: { ...overLimit, over: false, limit: '20' } }],
    })
    renderApp(`/chat/${CONV}`)
    await (await log()).findByText('Small plates.')
    await userEvent.type(await composer(), 'And churros?{Enter}')
    const notice = await screen.findByText(/reached your AI spending limit/)
    const words = notice.closest('.banner')?.textContent
    expect(words).toContain('Spent: $10.25.')
    expect(words).toContain('Limit: $10.00.')
    expect(words).toContain('Resets:')
    expect(screen.queryByText(/429 You have reached/)).toBeNull()
    expect(calls.count('GET', '/api/ai/limit')).toBe(1)
    // An admin raised the limit: trying again works, and the notice goes.
    await userEvent.click(screen.getByRole('button', { name: 'Try again' }))
    expect(await (await log()).findByText('Second time lucky.')).toBeTruthy()
    expect(screen.queryByText(/reached your AI spending limit/)).toBeNull()
  })

  it('shows the reply\'s own error to a person under their limit, and asks the limit again at each failure', async () => {
    const under = { enabled: true, over: false, spent: '1.00', limit: '10', source: 'default', resetsAt: '2027-01-01T00:00:00Z' }
    const refused = sse({ type: 'start', messageId: 'm1' }, { type: 'error', errorText: 'The model refused: rate limit reached.' })
    const calls = api(running, {
      [`GET /api/chat/conversations/${CONV}`]: conv([asked, answered]),
      [`POST /api/chat/conversations/${CONV}/messages`]: [refused, refused],
      'GET /api/ai/limit': { body: under },
    })
    renderApp(`/chat/${CONV}`)
    await (await log()).findByText('Small plates.')
    await userEvent.type(await composer(), 'And churros?{Enter}')
    expect(await screen.findByText(/rate limit reached/)).toBeTruthy()
    expect(screen.queryByText(/reached your AI spending limit/)).toBeNull()
    await userEvent.click(screen.getByRole('button', { name: 'Try again' }))
    await vi.waitFor(() => expect(calls.count('GET', '/api/ai/limit')).toBe(2))
    expect(await screen.findByText(/rate limit reached/)).toBeTruthy()
  })

  it('asks the limit once where limits are off', async () => {
    const refused = sse({ type: 'start', messageId: 'm1' }, { type: 'error', errorText: 'The model refused: rate limit reached.' })
    const calls = api(running, {
      [`GET /api/chat/conversations/${CONV}`]: conv([asked, answered]),
      [`POST /api/chat/conversations/${CONV}/messages`]: [refused, refused, reply('Third time lucky.')],
      'GET /api/ai/limit': { body: { enabled: false } },
    })
    renderApp(`/chat/${CONV}`)
    await (await log()).findByText('Small plates.')
    await userEvent.type(await composer(), 'And churros?{Enter}')
    await screen.findByText(/rate limit reached/)
    await userEvent.click(screen.getByRole('button', { name: 'Try again' }))
    await vi.waitFor(() => expect(calls.count('POST', `/api/chat/conversations/${CONV}/messages`)).toBe(2))
    await screen.findByText(/rate limit reached/)
    expect(calls.count('GET', '/api/ai/limit')).toBe(1)
  })

  it('puts a provider\'s refusal in plain words, with the raw error behind Show details', async () => {
    const raw = '402: {"message":"Prompt tokens limit exceeded: 79393 > 72382. To increase, visit https://openrouter.ai/keys/0123","code":402}'
    api(running, {
      [`GET /api/chat/conversations/${CONV}`]: conv([asked, answered]),
      [`POST /api/chat/conversations/${CONV}/messages`]: sse({ type: 'start', messageId: 'm1' }, { type: 'error', errorText: raw }),
      'GET /api/ai/limit': { body: { enabled: false } },
    })
    renderApp(`/chat/${CONV}`)
    await (await log()).findByText('Small plates.')
    await userEvent.type(await composer(), 'And churros?{Enter}')
    const banner = (await screen.findByText(/too long for what is left/)).closest<HTMLElement>('.banner')!
    expect(within(banner).getByRole('link', { name: 'Start a new chat' }).getAttribute('href')).toBe('/chat')
    expect(within(banner).getByRole('button', { name: 'Try again' })).toBeTruthy()
    expect(screen.queryByText(raw)).toBeNull()
    await userEvent.click(within(banner).getByRole('button', { name: 'Show details' }))
    expect(within(banner).getByText(raw)).toBeTruthy()
  })

  it('names the action for each failure', () => {
    expect(failureOf(new TypeError('Failed to fetch'), undefined).action).toBe('reconnect')
    expect(failureOf(new Error('{"title":"A reply is still streaming."}'), 'ChatBusy')).toMatchObject({ action: 'follow', text: 'A reply is still streaming.' })
    expect(failureOf(new Error('The model refused.'), undefined)).toMatchObject({ action: 'retry', text: 'The model refused.' })
  })
})

describe('past conversations', () => {
  const items = [
    { id: CONV, title: 'Tell me about tapas', createdAt: '2026-12-01T10:00:00Z', updatedAt: '2026-12-01T10:05:00Z' },
    { id: '22222222-2222-4333-8444-555555555555', title: 'Chart sales by month', createdAt: '2026-11-30T10:00:00Z', updatedAt: '2026-11-30T10:05:00Z' },
  ]

  it('deleting the open conversation leaves it for a new chat', async () => {
    let listed = items
    const calls = api(running, {
      'GET /api/chat/conversations': () => ({ body: { items: listed } }),
      [`GET /api/chat/conversations/${CONV}`]: conv([asked, answered]),
      [`DELETE /api/chat/conversations/${CONV}`]: () => {
        listed = items.slice(1)
        return { status: 204 }
      },
    })
    renderApp(`/chat/${CONV}`)
    await (await log()).findByText('Small plates.')
    const all = await screen.findByRole('navigation', { name: 'All' })
    await userEvent.click(await within(all).findByRole('button', { name: 'Delete Tell me about tapas' }))
    await userEvent.click(within(screen.getByRole('alertdialog')).getByRole('button', { name: 'Delete' }))
    await waitFor(() => expect(location()).toBe('/chat'))
    expect(await screen.findByRole('heading', { level: 1, name: 'How can I help?' })).toBeTruthy()
    expect(calls.count('DELETE', `/api/chat/conversations/${CONV}`)).toBe(1)
  })

  it("titles the header as the sidebar does, and by the first message until the list has the conversation", async () => {
    const named = { id: CONV, title: 'Tapas night', createdAt: '2026-12-01T09:00:00Z', updatedAt: '2026-12-01T09:00:00Z' }
    api(running, {
      'GET /api/chat/conversations': { body: { items: [named] } },
      [`GET /api/chat/conversations/${CONV}`]: conv([asked, answered]),
    })
    renderApp(`/chat/${CONV}`)
    await (await log()).findByText('Small plates.')
    expect(await screen.findByRole('heading', { level: 1, name: 'Tapas night' })).toBeTruthy()
    await waitFor(() => expect(document.title.startsWith('Tapas night · ')).toBe(true))
    cleanup()

    api(running, {
      'GET /api/chat/conversations': { body: { items: [] } },
      [`GET /api/chat/conversations/${CONV}`]: conv([asked, answered]),
    })
    renderApp(`/chat/${CONV}`)
    await (await log()).findByText('Small plates.')
    expect(await screen.findByRole('heading', { level: 1, name: 'Tell me about tapas' })).toBeTruthy()
  })

  it('lists them newest first and reopens one', async () => {
    api(running, {
      'GET /api/chat/conversations': { body: { items } },
      [`GET /api/chat/conversations/${CONV}`]: conv([asked, answered]),
      'GET /api/chat/conversations/22222222-2222-4333-8444-555555555555': conv([{ ...asked, parts: [{ type: 'text', text: 'Chart sales by month' }] }]),
    })
    renderApp(`/chat/${CONV}`)
    await (await log()).findByText('Small plates.')
    await userEvent.click(screen.getByRole('button', { name: 'All conversations' }))
    const sheet = await screen.findByRole('dialog', { name: 'Conversations' })
    const links = await within(sheet).findAllByRole('link')
    expect(links.map((a) => a.textContent)).toEqual([expect.stringContaining('Tell me about tapas'), expect.stringContaining('Chart sales by month')])
    expect(links[0].getAttribute('aria-current')).toBe('page')
    await userEvent.click(links[1])
    await waitFor(() => expect(location()).toBe('/chat/22222222-2222-4333-8444-555555555555'))
    expect(screen.queryByRole('dialog')).toBeNull()
    expect(await (await log()).findByText('Chart sales by month')).toBeTruthy()
  })

  it('says they are kept while the chat app is stopped, and starts it on ask', async () => {
    let phase = 'Stopped'
    // Holds the status check after Start is clicked, so the sheet can be seen in between.
    let held: Promise<unknown> | undefined
    let release = () => {}
    const calls = api(
      { enabled: true, template: 'chat' },
      {
        'GET /api/chat/status': () => ({ body: { enabled: true, template: 'chat', app: { name: 'pi-chat', phase } }, hold: held }),
        'GET /api/chat/conversations': () =>
          phase === 'Running' ? { body: { items } } : { status: 409, body: { title: 'Your chat app is not running.', reason: 'ChatNotRunning' } },
        'POST /api/workspaces/pi-chat/start': () => {
          phase = 'Running'
          return { body: chatApp('Starting') }
        },
        'GET /api/workspaces/pi-chat': () => ({ body: chatApp(phase) }),
        'GET /api/workspaces/pi-chat/events': { body: { items: [] } },
      },
    )
    renderApp('/chat')
    await userEvent.click(await screen.findByRole('button', { name: 'All conversations' }))
    const sheet = await screen.findByRole('dialog', { name: 'Conversations' })
    expect(await within(sheet).findByText(/conversations are kept/)).toBeTruthy()
    held = new Promise((r) => (release = () => r(undefined)))
    await userEvent.click(within(sheet).getByRole('button', { name: 'Start your chat app' }))
    // While its status is checked, the sheet says it is starting: there is no second Start.
    expect(await within(sheet).findByText(/Starting your chat app/)).toBeTruthy()
    expect(within(sheet).queryByRole('button', { name: 'Start your chat app' })).toBeNull()
    release()
    expect(await within(sheet).findByText('Chart sales by month', {}, { timeout: 3000 })).toBeTruthy()
    expect(calls.count('POST', '/api/workspaces/pi-chat/start')).toBe(1)
  })
})

describe('titleOf', () => {
  it('is the first line, cut to 80 characters', () => {
    expect(titleOf('  Chart sales\nby month')).toBe('Chart sales')
    expect(titleOf('x'.repeat(100))).toHaveLength(80)
  })
})

describe('turning connectors off', () => {
  const connectors = {
    'GET /api/connectors': {
      body: {
        items: [
          { id: 'c1', slug: 'github', name: 'GitHub', catalogId: 'github', connectUrl: '', connected: true },
          { id: 'c2', slug: 'slack', name: 'Slack', catalogId: 'slack', connectUrl: '', connected: true },
        ],
      },
    },
  }
  afterEach(() => {
    setChatConnector('github', true)
    setChatConnector('slack', true)
  })

  it('sends the connectors turned off in the composer with each message, until they are on again', async () => {
    api(running, connectors)
    const sent = answerMessages(
      (n) => `Reply ${n}.`,
      (id) => ({ id, messages: [asked, answered] }),
    )
    renderApp(`/chat/${CONV}`)
    await (await log()).findByText('Small plates.')
    await userEvent.type(await composer(), 'One{Enter}')
    expect(await (await log()).findByText('Reply 1.')).toBeTruthy()
    await userEvent.click(await screen.findByRole('button', { name: 'Connectors: 2 of 2 on' }))
    await userEvent.click(await screen.findByRole('menuitemcheckbox', { name: 'Slack' }))
    // The menu stays open, to turn off more than one.
    expect(screen.getByRole('menuitemcheckbox', { name: 'Slack' }).getAttribute('aria-checked')).toBe('false')
    expect(screen.getByRole('menuitemcheckbox', { name: 'GitHub' }).getAttribute('aria-checked')).toBe('true')
    await userEvent.keyboard('{Escape}')
    expect(await screen.findByRole('button', { name: 'Connectors: 1 of 2 on' })).toBeTruthy()
    await userEvent.type(await composer(), 'Two{Enter}')
    expect(await (await log()).findByText('Reply 2.')).toBeTruthy()
    await userEvent.click(screen.getByRole('button', { name: 'Connectors: 1 of 2 on' }))
    await userEvent.click(await screen.findByRole('menuitemcheckbox', { name: 'Slack' }))
    await userEvent.keyboard('{Escape}')
    await userEvent.type(await composer(), 'Three{Enter}')
    expect(await (await log()).findByText('Reply 3.')).toBeTruthy()
    expect(sent).toEqual([{ text: 'One' }, { text: 'Two', connectorsOff: ['slack'] }, { text: 'Three' }])
  })

  it('lists an account that needs connecting again as off, and does not let it be chosen', async () => {
    api(running, {
      'GET /api/connectors': {
        body: {
          items: [
            { id: 'c1', slug: 'github', name: 'GitHub', catalogId: 'github', connectUrl: '', connected: true, status: 'needs_reauth' },
            { id: 'c2', slug: 'slack', name: 'Slack', catalogId: 'slack', connectUrl: '', connected: true, status: 'active' },
          ],
        },
      },
    })
    renderApp('/chat')
    await userEvent.click(await screen.findByRole('button', { name: 'Connectors: 1 of 2 on' }))
    const github = await screen.findByRole('menuitemcheckbox', { name: 'GitHub' })
    expect(github.getAttribute('aria-checked')).toBe('false')
    expect(github.getAttribute('aria-disabled')).toBe('true')
    expect(screen.getByRole('menuitemcheckbox', { name: 'Slack' }).getAttribute('aria-checked')).toBe('true')
  })

  it('lists a shared account the person chose by its name, and one that is gone as off', async () => {
    const base = { catalogId: '', connectUrl: '', connected: false, state: 'not_connected' }
    api(running, {
      'GET /api/connectors': {
        body: {
          items: [
            { ...base, id: 'c1', slug: 'github', name: 'GitHub', shared: [{ id: 's-1', name: 'Sales', account: '', state: 'connected' }], using: 's-1' },
            { ...base, id: 'c2', slug: 'slack', name: 'Slack', shared: [], using: 's-9' },
            { ...base, id: 'c3', slug: 'wiki', name: 'Wiki', shared: [{ id: 's-2', name: 'Team', account: '', state: 'connected' }], using: '' },
          ],
        },
      },
    })
    renderApp('/chat')
    await userEvent.click(await screen.findByRole('button', { name: 'Connectors: 1 of 2 on' }))
    expect((await screen.findByRole('menuitemcheckbox', { name: /^GitHub/ })).textContent).toContain('Shared: Sales')
    expect(screen.getByRole('menuitemcheckbox', { name: /^Slack/ }).getAttribute('aria-disabled')).toBe('true')
    expect(screen.queryByRole('menuitemcheckbox', { name: /^Wiki/ })).toBeNull()
  })

  it('keeps the choice across visits', async () => {
    setChatConnector('github', false)
    expect(JSON.parse(localStorage.getItem('tapas-chat-connectors-off') ?? '')).toEqual(['github'])
    api(running, connectors)
    renderApp('/chat')
    expect(await screen.findByRole('button', { name: 'Connectors: 1 of 2 on' })).toBeTruthy()
  })
})

describe('picking the model', () => {
  const two: AgentStatus = { ...agent, model: 'admin/default', models: ['admin/default', 'fast/model'] }
  afterEach(() => setDefaultChatModel(''))

  /** A conversation whose replies were written by these models, in order. */
  const answeredBy = (...models: string[]) => (id: string) => ({
    id,
    messages: models.flatMap((model, i) => [
      { ...asked, id: `u${i}` },
      { id: `a${i}`, role: 'assistant', parts: [{ type: 'text', text: `Saved ${i}.`, state: 'done' }], metadata: { model } },
    ]),
  })
  const pick = async (from: string, to: string) => {
    await userEvent.click(await screen.findByRole('button', { name: `Model: ${from}` }))
    await userEvent.click(await screen.findByRole('menuitemradio', { name: to }))
    await screen.findByRole('button', { name: `Model: ${to}` })
  }

  it('keeps a pick to its chat: a new chat starts on the default', async () => {
    api(running, {}, two)
    const sent = answerMessages((n) => `Reply ${n}.`, answeredBy('admin/default'))
    renderApp('/chat/aaaaaaaa-0000-4000-8000-000000000001')
    await (await log()).findByText('Saved 0.')
    await pick('default', 'model')
    await userEvent.type(await composer(), 'One{Enter}')
    await (await log()).findByText('Reply 1.')
    act(() => go('/chat'))
    await screen.findByRole('heading', { level: 1, name: 'How can I help?' })
    expect(await screen.findByRole('button', { name: 'Model: default' })).toBeTruthy()
    await userEvent.type(await composer(), 'Two{Enter}')
    await (await log()).findByText('Reply 2.')
    expect(sent).toEqual([
      { text: 'One', model: 'fast/model' },
      { text: 'Two', model: 'admin/default' },
    ])
    expect(localStorage.getItem('tapas-chat-model') ?? '').toBe('')
  })

  it('keeps a pick made before the first message, for that chat only', async () => {
    api(running, {}, two)
    const sent = answerMessages((n) => `Reply ${n}.`)
    renderApp('/chat')
    await pick('default', 'model')
    await userEvent.type(await composer(), 'One{Enter}')
    await (await log()).findByText('Reply 1.')
    expect(screen.getByRole('button', { name: 'Model: model' })).toBeTruthy()
    expect(sent).toEqual([{ text: 'One', model: 'fast/model' }])
    act(() => go('/chat'))
    await screen.findByRole('heading', { level: 1, name: 'How can I help?' })
    expect(await screen.findByRole('button', { name: 'Model: default' })).toBeTruthy()
  })

  it('opens a saved chat on the model that last answered in it, whatever the default is', async () => {
    setDefaultChatModel('admin/default')
    api(running, {}, two)
    const sent = answerMessages((n) => `Reply ${n}.`, answeredBy('admin/default', 'fast/model'))
    renderApp('/chat/aaaaaaaa-0000-4000-8000-000000000002')
    await (await log()).findByText('Saved 1.')
    await userEvent.type(await composer(), 'More{Enter}')
    await (await log()).findByText('Reply 1.')
    expect(await screen.findByRole('button', { name: 'Model: model' })).toBeTruthy()
    expect(sent).toEqual([{ text: 'More', model: 'fast/model' }])
  })

  it('sends a message that waited for the chat app to the model of the saved chat', async () => {
    let phase = 'Stopped'
    api(() => ({ body: { enabled: true, template: 'chat', app: { name: 'pi-chat', phase } } }), {
      'POST /api/workspaces/pi-chat/start': { status: 503, body: { title: 'The cluster is busy.' } },
    }, two)
    const sent = answerMessages((n) => `Reply ${n}.`, answeredBy('fast/model'))
    renderApp('/chat/aaaaaaaa-0000-4000-8000-000000000004')
    await screen.findByText(/The cluster is busy/)
    phase = 'Running'
    await userEvent.type(await composer(), 'More{Enter}')
    await (await log()).findByText('Reply 1.')
    expect(sent).toEqual([{ text: 'More', model: 'fast/model' }])
  })

  it('starts a new chat on the default set in Settings, and /model changes that chat only', async () => {
    setDefaultChatModel('fast/model')
    api(running, {}, two)
    renderApp('/chat')
    expect(await screen.findByRole('button', { name: 'Model: model' })).toBeTruthy()
    await userEvent.type(await composer(), '/model admin/default{Enter}')
    expect(await screen.findByRole('button', { name: 'Model: default' })).toBeTruthy()
    expect(localStorage.getItem('tapas-chat-model')).toBe('fast/model')
  })

  it('links the picker to the default in Settings', async () => {
    api(running, {}, two)
    renderApp('/chat')
    await userEvent.click(await screen.findByRole('button', { name: 'Model: default' }))
    const link = await screen.findByRole('menuitem', { name: 'Change your default in Settings' })
    expect(link.getAttribute('href')).toBe('/settings/model')
  })

  it('goes back to the default when the model that last answered is no longer allowed', async () => {
    setDefaultChatModel('fast/model')
    api(running, {}, two)
    answerMessages(() => 'unused', answeredBy('gone/model'))
    renderApp('/chat/aaaaaaaa-0000-4000-8000-000000000003')
    await (await log()).findByText('Saved 0.')
    expect(screen.getByRole('button', { name: 'Model: model' })).toBeTruthy()
  })

  it('answers the next message with the model picked in the composer, mid-conversation too', async () => {
    api(running, {}, two)
    const sent = answerMessages(
      (n) => `Reply ${n}.`,
      (id) => ({ id, messages: [asked, answered] }),
    )
    renderApp(`/chat/${CONV}`)
    await (await log()).findByText('Small plates.')
    await userEvent.type(await composer(), 'One{Enter}')
    expect(await (await log()).findByText('Reply 1.')).toBeTruthy()
    const chip = await screen.findByRole('button', { name: 'Model: default' })
    // The provider's mark comes before the model, on the chip and on each choice.
    expect(chip.querySelector('.logo')).not.toBeNull()
    await userEvent.click(chip)
    expect((await screen.findByRole('menuitemradio', { name: 'default' })).getAttribute('aria-checked')).toBe('true')
    for (const choice of screen.getAllByRole('menuitemradio')) expect(choice.querySelector('.logo')).not.toBeNull()
    expect(screen.queryByRole('menuitem', { name: 'Change the model in Settings' })).toBeNull()
    await userEvent.click(screen.getByRole('menuitemradio', { name: 'model' }))
    expect(await screen.findByRole('button', { name: 'Model: model' })).toBeTruthy()
    await userEvent.type(await composer(), 'Two{Enter}')
    expect(await (await log()).findByText('Reply 2.')).toBeTruthy()
    expect(sent).toEqual([
      { text: 'One', model: 'admin/default' },
      { text: 'Two', model: 'fast/model' },
    ])
  })

  it('lists the models by display name, under who makes them', async () => {
    api(running, {}, { ...agent, model: 'anthropic/claude-sonnet-5.5', models: ['anthropic/claude-sonnet-5.5', 'openai/gpt-6.1-sol', 'anthropic/claude-opus-5.5'] })
    renderApp('/chat')
    await userEvent.click(await screen.findByRole('button', { name: 'Model: Sonnet 5.5' }))
    const names = (group: HTMLElement) => within(group).getAllByRole('menuitemradio').map((o) => o.textContent)
    expect(names(await screen.findByRole('group', { name: 'Anthropic' }))).toEqual(['Sonnet 5.5', 'Opus 5.5'])
    expect(names(screen.getByRole('group', { name: 'OpenAI' }))).toEqual(['GPT-6.1 Sol'])
  })

  it('goes back to the platform default when the person\'s own is no longer allowed, and sends no model when there is one to use', async () => {
    setDefaultChatModel('gone/model')
    api(running, {}, two)
    renderApp('/chat')
    expect(await screen.findByRole('button', { name: 'Model: default' })).toBeTruthy()
    cleanup()

    setDefaultChatModel('fast/model')
    api(running, {}, { ...agent, model: 'admin/default', models: ['admin/default'] })
    const sent = answerMessages(
      () => 'Fine.',
      (id) => ({ id, messages: [asked, answered] }),
    )
    renderApp(`/chat/${CONV}`)
    await (await log()).findByText('Small plates.')
    await userEvent.click(await screen.findByRole('button', { name: 'Model: default' }))
    expect(await screen.findByRole('menuitem', { name: 'Change the model in Settings' })).toBeTruthy()
    expect(screen.queryByRole('menuitemradio')).toBeNull()
    await userEvent.keyboard('{Escape}')
    await userEvent.type(await composer(), 'Hello{Enter}')
    expect(await (await log()).findByText('Fine.')).toBeTruthy()
    expect(sent).toEqual([{ text: 'Hello' }])
  })

  it('says which model answered where it changes in a conversation, and nowhere else', async () => {
    const by = (id: string, text: string, model: string) => ({ id, role: 'assistant', parts: [{ type: 'text', text, state: 'done' }], metadata: { model } })
    const ask = (id: string) => ({ ...asked, id })
    api(running, {}, two)
    answerMessages(
      () => 'unused',
      (id) => ({
        id,
        messages: [ask('u1'), by('a1', 'First.', 'admin/default'), ask('u2'), by('a2', 'Second.', 'admin/default'), ask('u3'), by('a3', 'Third.', 'anthropic/claude-sonnet-5.5')],
      }),
    )
    renderApp(`/chat/${CONV}`)
    const l = await log()
    await l.findByText('Third.')
    const notes = l.getAllByText(/^Answered by/)
    expect(notes.map((n) => n.textContent)).toEqual(['Answered by Sonnet 5.5'])
    expect(within(notes[0]).getByTitle('anthropic/claude-sonnet-5.5')).toBeTruthy()
    expect(notes[0].querySelector('.logo')).not.toBeNull()
    expect(notes[0].parentElement?.textContent).toContain('Third.')
  })
})

describe('files in the composer', () => {
  beforeEach(() => FakeXHR.install())
  afterEach(() => FakeXHR.restore())

  const UPLOADS = `PUT /api/chat/conversations/${CONV}/uploads`
  const saved = (name: string) => ({ status: 201, body: { path: `chat-uploads/${CONV}/${name}`, name, size: 8 } })
  const csv = () => new File(['a,b\n1,2\n'], 'sales.csv', { type: 'text/csv' })
  const fileInput = () => document.querySelector<HTMLInputElement>('input[type=file]')!
  const sendButton = () => screen.getByRole('button', { name: 'Send' }) as HTMLButtonElement

  it('uploads a file from the computer, waits for it to send, and sends it by its path', async () => {
    let done!: () => void
    const calls = api(running, { [`GET /api/chat/conversations/${CONV}`]: conv([asked, answered]), [UPLOADS]: { ...saved('sales.csv'), hold: new Promise<void>((r) => (done = r)) } })
    const sent = answerMessages(() => 'Charted.')
    renderApp(`/chat/${CONV}`)
    await (await log()).findByText('Small plates.')
    await userEvent.click(screen.getByRole('button', { name: 'Add files' }))
    expect(await screen.findByRole('menuitem', { name: 'Upload from your computer' })).toBeTruthy()
    expect(screen.getByRole('menuitem', { name: 'Choose from your home folder' })).toBeTruthy()
    await userEvent.keyboard('{Escape}')
    await userEvent.upload(fileInput(), csv())
    const files = within(screen.getByRole('list', { name: 'Files to send' }))
    expect(await files.findByText('Uploading 50%')).toBeTruthy()
    await userEvent.type(await composer(), 'Chart this')
    expect(sendButton().disabled).toBe(true)
    expect(screen.getByText('Send waits until your files finish uploading.').getAttribute('role')).toBe('status')
    // Enter sends nothing while the file uploads.
    await userEvent.keyboard('{Enter}')
    expect(sent).toEqual([])
    act(() => done())
    expect(await files.findByText('Uploaded')).toBeTruthy()
    expect(calls.calls.find((c) => c.method === 'PUT')?.path).toBe(`/api/chat/conversations/${CONV}/uploads?name=sales.csv`)
    await waitFor(() => expect(sendButton().disabled).toBe(false))
    await userEvent.keyboard('{Enter}')
    const l = await log()
    expect(await l.findByText('Charted.')).toBeTruthy()
    expect(sent).toEqual([{ text: 'Chart this', files: [`chat-uploads/${CONV}/sales.csv`] }])
    // The sent message shows its file, and the composer is empty again.
    expect(within(l.getByRole('list', { name: 'Files sent' })).getByRole('link', { name: 'sales.csv' }).getAttribute('href')).toBe(`/api/files/raw?path=${encodeURIComponent(`chat-uploads/${CONV}/sales.csv`)}`)
    expect(screen.queryByRole('list', { name: 'Files to send' })).toBeNull()
  })

  it('takes files dropped on the composer or pasted into it', async () => {
    api(running, { [`GET /api/chat/conversations/${CONV}`]: conv([asked, answered]), [UPLOADS]: [saved('sales.csv'), saved('shot.png')] })
    renderApp(`/chat/${CONV}`)
    await (await log()).findByText('Small plates.')
    const box = await composer()
    fireEvent.drop(box.closest('form')!, { dataTransfer: { files: [csv()], types: ['Files'] } })
    const shot = new File(['png'], 'shot.png', { type: 'image/png' })
    fireEvent.paste(box, { clipboardData: { items: [{ kind: 'file', getAsFile: () => shot }] } })
    const files = within(await screen.findByRole('list', { name: 'Files to send' }))
    expect(await files.findByText('sales.csv')).toBeTruthy()
    expect(await files.findByText('shot.png')).toBeTruthy()
    await waitFor(() => expect(files.getAllByText('Uploaded')).toHaveLength(2))
  })

  it('says why an upload failed, keeps Send waiting, and uploads it again on ask', async () => {
    const tooLarge = { status: 413, body: { title: 'This file is larger than 25 MiB, the most one file may be.' } }
    api(running, { [`GET /api/chat/conversations/${CONV}`]: conv([asked, answered]), [UPLOADS]: [tooLarge, saved('sales.csv')] })
    renderApp(`/chat/${CONV}`)
    await (await log()).findByText('Small plates.')
    await userEvent.upload(fileInput(), csv())
    expect(await screen.findByText('sales.csv did not upload. This file is larger than 25 MiB, the most one file may be. Try it again, or remove it, to send.')).toBeTruthy()
    await userEvent.type(await composer(), 'Chart this')
    expect(sendButton().disabled).toBe(true)
    await userEvent.click(screen.getByRole('button', { name: 'Upload sales.csv again' }))
    expect(await screen.findByText('Uploaded')).toBeTruthy()
    expect(sendButton().disabled).toBe(false)
  })

  it('takes a file back, and adds no more than ten to a message', async () => {
    api(running, { [`GET /api/chat/conversations/${CONV}`]: conv([asked, answered]), [UPLOADS]: (c) => saved(new URLSearchParams(c.path.split('?')[1]).get('name')!) })
    renderApp(`/chat/${CONV}`)
    await (await log()).findByText('Small plates.')
    const many = Array.from({ length: 11 }, (_, i) => new File(['x'], `f${i}.txt`))
    await userEvent.upload(fileInput(), many)
    const files = within(screen.getByRole('list', { name: 'Files to send' }))
    expect(files.getAllByRole('listitem')).toHaveLength(10)
    expect(screen.getByText('Send at most 10 files with one message.')).toBeTruthy()
    await userEvent.click(files.getByRole('button', { name: 'Remove f0.txt' }))
    expect(files.getAllByRole('listitem')).toHaveLength(9)
  })

  it('uploads a new chat’s files to the conversation its first message opens', async () => {
    let uploadedTo = ''
    api({ ...running }, { 'GET /api/workspaces/pi-chat': { body: chatApp('Running') } })
    const sent = answerMessages(() => 'Read it.')
    const fetchMock = globalThis.fetch as unknown as (input: Request) => Promise<Response>
    globalThis.fetch = (async (input: RequestInfo | URL, init?: RequestInit) => {
      const req = input instanceof Request ? input : new Request(new URL(String(input), window.location.origin), init)
      const m = /^\/api\/chat\/conversations\/([^/]+)\/uploads$/.exec(new URL(req.url).pathname)
      if (req.method === 'PUT' && m) {
        uploadedTo = m[1]
        return Response.json({ path: `chat-uploads/${m[1]}/sales.csv`, name: 'sales.csv', size: 8 }, { status: 201 })
      }
      return fetchMock(req)
    }) as typeof fetch
    renderApp('/chat')
    await composer()
    await userEvent.upload(fileInput(), csv())
    expect(await screen.findByText('Uploaded')).toBeTruthy()
    await userEvent.type(await composer(), 'Read this{Enter}')
    await waitFor(() => expect(location()).toBe(`/chat/${uploadedTo}`))
    expect(await (await log()).findByText('Read it.')).toBeTruthy()
    expect(sent).toEqual([{ text: 'Read this', files: [`chat-uploads/${uploadedTo}/sales.csv`] }])
  })

  it('leaves a conversation’s files behind when another is opened', async () => {
    const other = '22222222-2222-4333-8444-555555555555'
    const items = [
      { id: CONV, title: 'Tell me about tapas', createdAt: '2026-12-01T10:00:00Z', updatedAt: '2026-12-01T10:05:00Z' },
      { id: other, title: 'Chart sales by month', createdAt: '2026-11-30T10:00:00Z', updatedAt: '2026-11-30T10:05:00Z' },
    ]
    api(running, {
      'GET /api/chat/conversations': { body: { items } },
      [`GET /api/chat/conversations/${CONV}`]: conv([asked, answered]),
      [`GET /api/chat/conversations/${other}`]: conv([{ ...asked, parts: [{ type: 'text', text: 'Chart sales by month' }] }]),
      [UPLOADS]: saved('sales.csv'),
    })
    renderApp(`/chat/${CONV}`)
    await (await log()).findByText('Small plates.')
    await userEvent.upload(fileInput(), csv())
    expect(await screen.findByText('Uploaded')).toBeTruthy()
    await userEvent.click(screen.getByRole('button', { name: 'All conversations' }))
    const sheet = await screen.findByRole('dialog', { name: 'Conversations' })
    await userEvent.click((await within(sheet).findAllByRole('link'))[1])
    await waitFor(() => expect(location()).toBe(`/chat/${other}`))
    expect(await (await log()).findByText('Chart sales by month')).toBeTruthy()
    // The file is in the first conversation's folder and goes when that one is deleted: it is not sent from here.
    expect(screen.queryByRole('list', { name: 'Files to send' })).toBeNull()
  })

  it('shows a reloaded message’s files, not the list pi read', async () => {
    const path = `chat-uploads/${CONV}/Q3 sales.csv`
    const withFile = { id: 'u1', role: 'user', parts: [{ type: 'text', text: 'Chart this' }, { type: 'file', filename: 'Q3 sales.csv', mediaType: 'text/csv', url: `/api/files/raw?path=${encodeURIComponent(path)}` }] }
    api(running, { [`GET /api/chat/conversations/${CONV}`]: conv([withFile, answered]) })
    renderApp(`/chat/${CONV}`)
    const l = await log()
    await l.findByText('Small plates.')
    const files = within(l.getByRole('list', { name: 'Files sent' }))
    expect(files.getByRole('link', { name: 'Q3 sales.csv' })).toBeTruthy()
    expect(files.getByText('Uploaded')).toBeTruthy()
  })
})

describe('images for the model', () => {
  beforeEach(() => FakeXHR.install())
  afterEach(() => FakeXHR.restore())

  const UPLOADS = `PUT /api/chat/conversations/${CONV}/uploads`
  const saved = (name: string) => ({ status: 201, body: { path: `chat-uploads/${CONV}/${name}`, name, size: 8 } })
  const png = (name: string, bytes = 3) => new File([new Uint8Array(bytes)], name, { type: 'image/png' })
  const fileInput = () => document.querySelector<HTMLInputElement>('input[type=file]')!
  const sendButton = () => screen.getByRole('button', { name: 'Send' }) as HTMLButtonElement
  const vision: AgentStatus = { ...agent, model: 'vision/model', models: ['vision/model'], imageModels: ['vision/model'] }
  const textOnly: AgentStatus = { ...agent, model: 'text/model', models: ['text/model'] }

  async function sendWith(who: AgentStatus, files: File[], replies: object[]) {
    api(running, { [`GET /api/chat/conversations/${CONV}`]: conv([asked, answered]), [UPLOADS]: replies }, who)
    const sent = answerMessages(() => 'Seen.')
    renderApp(`/chat/${CONV}`)
    await (await log()).findByText('Small plates.')
    await userEvent.upload(fileInput(), files)
    const list = within(screen.getByRole('list', { name: 'Files to send' }))
    await waitFor(() => expect(list.getAllByText('Uploaded')).toHaveLength(files.length))
    await userEvent.type(await composer(), 'What is this?')
    return sent
  }

  it('shows an image to a model that takes images, and says nothing more', async () => {
    const sent = await sendWith(vision, [png('shot.png'), new File(['a'], 'notes.md')], [saved('shot.png'), saved('notes.md')])
    expect(screen.queryByText(/cannot see images/)).toBeNull()
    await waitFor(() => expect(sendButton().disabled).toBe(false))
    await userEvent.keyboard('{Enter}')
    const l = await log()
    await l.findByText('Seen.')
    const shot = `chat-uploads/${CONV}/shot.png`
    expect(sent).toEqual([{ text: 'What is this?', files: [shot, `chat-uploads/${CONV}/notes.md`], images: [shot] }])
    // The sent image shows as a picture, from the home folder.
    const files = within(l.getByRole('list', { name: 'Files sent' }))
    expect(files.getByRole('img', { name: 'Preview of shot.png' }).getAttribute('src')).toBe(`/api/files/raw?path=${encodeURIComponent(shot)}`)
  })

  it('says a text-only model cannot see an image, and sends it by path', async () => {
    const sent = await sendWith(textOnly, [png('shot.png')], [saved('shot.png')])
    expect(screen.getByText('text/model cannot see images. The chat can still open them as files.').getAttribute('role')).toBe('status')
    await waitFor(() => expect(sendButton().disabled).toBe(false))
    await userEvent.keyboard('{Enter}')
    await (await log()).findByText('Seen.')
    expect(sent).toEqual([{ text: 'What is this?', files: [`chat-uploads/${CONV}/shot.png`] }])
  })

  it('shows the model at most 4 images, each of at most 5 MiB, and says which go by path', async () => {
    const names = ['a.png', 'b.png', 'c.png', 'd.png', 'e.png']
    const sent = await sendWith(vision, [png('big.png', 5 * 1024 * 1024 + 1), ...names.map((n) => png(n))], [saved('big.png'), ...names.map(saved)])
    expect(screen.getByText('big.png is larger than 5 MiB, the most the model can see. The model sees the first 4 images; the chat can still open the others as files.')).toBeTruthy()
    await waitFor(() => expect(sendButton().disabled).toBe(false))
    await userEvent.keyboard('{Enter}')
    await (await log()).findByText('Seen.')
    const at = (n: string) => `chat-uploads/${CONV}/${n}`
    expect(sent).toEqual([{ text: 'What is this?', files: ['big.png', ...names].map(at), images: ['a.png', 'b.png', 'c.png', 'd.png'].map(at) }])
  })

  it('shows a reloaded message’s images as pictures', async () => {
    const path = `chat-uploads/${CONV}/shot.png`
    const withImage = { id: 'u1', role: 'user', parts: [{ type: 'text', text: 'What is this?' }, { type: 'file', filename: 'shot.png', mediaType: 'image/png', url: `/api/files/raw?path=${encodeURIComponent(path)}` }] }
    api(running, { [`GET /api/chat/conversations/${CONV}`]: conv([withImage, answered]) })
    renderApp(`/chat/${CONV}`)
    const l = await log()
    await l.findByText('Small plates.')
    expect(within(l.getByRole('list', { name: 'Files sent' })).getByRole('img', { name: 'Preview of shot.png' })).toBeTruthy()
  })
})

describe('the text of documents', () => {
  beforeEach(() => FakeXHR.install())
  afterEach(() => FakeXHR.restore())

  const UPLOADS = `PUT /api/chat/conversations/${CONV}/uploads`
  const at = (name: string) => `chat-uploads/${CONV}/${name}`
  const fileInput = () => document.querySelector<HTMLInputElement>('input[type=file]')!
  const sendButton = () => screen.getByRole('button', { name: 'Send' }) as HTMLButtonElement

  async function attach(files: File[], replies: object[]) {
    api(running, { [`GET /api/chat/conversations/${CONV}`]: conv([asked, answered]), [UPLOADS]: replies })
    const sent = answerMessages(() => 'Read.')
    renderApp(`/chat/${CONV}`)
    await (await log()).findByText('Small plates.')
    await userEvent.upload(fileInput(), files)
    const list = within(screen.getByRole('list', { name: 'Files to send' }))
    await waitFor(() => expect(list.getAllByText('Uploaded')).toHaveLength(files.length))
    await userEvent.type(await composer(), 'Sum it up')
    return sent
  }

  it('sends the text read from a document with it, and shows only the document', async () => {
    const sent = await attach(
      [new File(['%PDF'], 'Q3.pdf'), new File(['a'], 'notes.md')],
      [
        { status: 201, body: { path: at('Q3.pdf'), name: 'Q3.pdf', size: 4, text: at('Q3.pdf.md') } },
        { status: 201, body: { path: at('notes.md'), name: 'notes.md', size: 1 } },
      ],
    )
    expect(screen.queryByText(/not read/)).toBeNull()
    await waitFor(() => expect(sendButton().disabled).toBe(false))
    await userEvent.keyboard('{Enter}')
    const l = await log()
    await l.findByText('Read.')
    expect(sent).toEqual([{ text: 'Sum it up', files: [at('Q3.pdf'), at('Q3.pdf.md'), at('notes.md')] }])
    const files = within(l.getByRole('list', { name: 'Files sent' }))
    expect(files.getByText('Q3.pdf')).toBeTruthy()
    expect(files.queryByText('Q3.pdf.md')).toBeNull()
  })

  it('says when the text of a document was not read, and sends the document alone', async () => {
    const sent = await attach(
      [new File(['%PDF'], 'scan.pdf')],
      [{ status: 201, body: { path: at('scan.pdf'), name: 'scan.pdf', size: 4, textError: 'No text was found: the file may be scanned, or hold only pictures.' } }],
    )
    const note = await screen.findByText('The text of scan.pdf was not read. No text was found: the file may be scanned, or hold only pictures.')
    expect(note.getAttribute('role')).toBe('status')
    await waitFor(() => expect(sendButton().disabled).toBe(false))
    await userEvent.keyboard('{Enter}')
    await (await log()).findByText('Read.')
    expect(sent).toEqual([{ text: 'Sum it up', files: [at('scan.pdf')] }])
  })

  it('says when only the start of the text was saved', async () => {
    await attach([new File(['PK'], 'big.xlsx')], [{ status: 201, body: { path: at('big.xlsx'), name: 'big.xlsx', size: 2, text: at('big.xlsx.md'), textTruncated: true } }])
    expect(await screen.findByText('Only the first 4 MiB of the text of big.xlsx was saved.')).toBeTruthy()
  })
})

describe('Slash commands in the composer', () => {
  const running: ChatStatus = { enabled: true, template: 'chat', app: { name: 'pi-chat', phase: 'Running' } }
  const piCommands = {
    'GET /api/chat/commands': {
      body: {
        items: [
          { name: 'frames', description: 'List the Frames you may read', source: 'prompt' },
          { name: 'frame', description: 'Read a Frame into this conversation', source: 'prompt' },
          { name: 'skill:review', description: 'Review code', source: 'skill' },
        ],
      },
    },
  }
  const options = () => within(screen.getByRole('listbox', { name: 'Commands' })).getAllByRole('option').map((o) => o.querySelector('.slash-name')?.textContent)

  afterEach(() => setDefaultChatModel(''))

  it("opens on / with the chat's commands and pi's, filters as the name is typed, and works from the keyboard", async () => {
    api(running, piCommands)
    renderApp('/chat')
    const box = await composer()
    await userEvent.type(box, '/')
    // No conversation is open, one model, no memory: /compact, /name, /model and /remember are left out.
    await waitFor(() => expect(options()).toEqual(['/new', '/clear', '/frames', '/frame <name>', '/skill:review']))
    expect(box.getAttribute('aria-controls')).toBe(screen.getByRole('listbox').id)
    const first = screen.getAllByRole('option')[0]
    expect(box.getAttribute('aria-activedescendant')).toBe(first.id)
    expect(first.getAttribute('aria-selected')).toBe('true')
    expect(screen.getByText(/5 commands\. Up and Down to choose/)).toBeTruthy()

    await userEvent.type(box, 'cl')
    expect(options()).toEqual(['/clear'])
    await userEvent.clear(box)
    await userEvent.type(box, '/fr')
    expect(options()).toEqual(['/frames', '/frame <name>'])
    await userEvent.keyboard('{ArrowDown}')
    expect(box.getAttribute('aria-activedescendant')).toBe(screen.getAllByRole('option')[1].id)
    // Picking a command that takes a name puts it in the composer, and the menu closes.
    await userEvent.keyboard('{Enter}')
    expect(box.value).toBe('/frame ')
    expect(screen.queryByRole('listbox')).toBeNull()

    await userEvent.clear(box)
    await userEvent.type(box, '/')
    await userEvent.keyboard('{Escape}')
    expect(screen.queryByRole('listbox')).toBeNull()
    expect(box.value).toBe('/')
  })

  it('never lists a javo- command, and lists the chat\'s own where they apply', async () => {
    api(running, {
      'GET /api/chat/commands': { body: { items: [{ name: 'javo-connectors-off', source: 'extension' }] } },
      'GET /api/memories': { body: [] },
      [`GET /api/chat/conversations/${CONV}`]: { body: { id: CONV, messages: [] } },
    }, { ...agent, model: 'anthropic/claude-sonnet', models: ['anthropic/claude-sonnet', 'openai/gpt-5'] })
    renderApp(`/chat/${CONV}`)
    await userEvent.type(await composer(), '/')
    await waitFor(() => expect(options()).toEqual(['/new', '/clear', '/compact [instructions]', '/model <model>', '/name <title>', '/remember <what to remember>']))
  })

  it('picks a model with /model, from a list of the models, and says so', async () => {
    api(running, {}, { ...agent, model: 'anthropic/claude-sonnet', models: ['anthropic/claude-sonnet', 'openai/gpt-5'] })
    renderApp('/chat')
    const box = await composer()
    await userEvent.type(box, '/model g')
    expect(within(screen.getByRole('listbox', { name: 'Models' })).getAllByRole('option').map((o) => o.textContent)).toEqual(['openai/gpt-5'])
    await userEvent.keyboard('{Enter}')
    expect(await screen.findByText('openai/gpt-5 answers from your next message.')).toBeTruthy()
    expect(box.value).toBe('')
    expect(screen.getByRole('button', { name: 'Model: GPT-5' })).toBeTruthy()
  })

  it('saves a memory with /remember, as a "remember:" message', async () => {
    api(running, { 'GET /api/memories': { body: [] } })
    const sent = answerMessages(() => 'Saved.')
    renderApp('/chat')
    await userEvent.type(await composer(), '/remember I use metric units')
    await userEvent.keyboard('{Enter}')
    await (await log()).findByText('Saved.')
    expect(sent).toEqual([{ text: 'remember: I use metric units' }])
  })

  it('sends /report once Report a gap is turned on, when the person comes back to the open page', async () => {
    let on = false
    const calls = api(running, { 'GET /api/gaps/status': () => ({ body: { enabled: on } }) })
    const sent = answerMessages(() => 'Drafted.')
    renderApp('/chat')
    const box = await composer()
    await userEvent.type(box, '/report The export fails{Enter}')
    expect(await screen.findByText('Reporting a gap is not turned on here.')).toBeTruthy()
    // An admin turns it on while the page is open; the person comes back to it.
    on = true
    const asked = calls.count('GET', '/api/gaps/status')
    act(() => {
      focusManager.setFocused(false)
      focusManager.setFocused(true)
    })
    await waitFor(() => expect(calls.count('GET', '/api/gaps/status')).toBeGreaterThan(asked))
    focusManager.setFocused(undefined)
    await userEvent.type(box, '{Enter}')
    await (await log()).findByText('Drafted.')
    expect(sent).toEqual([{ text: expect.stringMatching(/^Report a gap: The export fails\n\n.*File it only with report_gap/s) }])
  })

  it('keeps a command that needs more in the composer, and says what is missing', async () => {
    const calls = api(running, { [`GET /api/chat/conversations/${CONV}`]: { body: { id: CONV, messages: [] } } })
    renderApp(`/chat/${CONV}`)
    const box = await composer()
    await userEvent.type(box, '/name {Enter}')
    expect(await screen.findByText('Write a title after /name.')).toBeTruthy()
    expect(box.value).toBe('/name ')
    expect(calls.calls.filter((c) => c.method === 'POST')).toEqual([])
  })

  it('starts a new chat with /new', async () => {
    api(running, { [`GET /api/chat/conversations/${CONV}`]: { body: { id: CONV, messages: [] } } })
    renderApp(`/chat/${CONV}`)
    await userEvent.type(await composer(), '/new')
    await userEvent.keyboard('{Enter}')
    await waitFor(() => expect(location()).toBe('/chat'))
  })

  it('shows what /compact did, and the command as typed once the conversation is loaded again', async () => {
    api(running, { [`GET /api/chat/conversations/${CONV}`]: { body: { id: CONV, messages: [{ id: 'u1', role: 'user', parts: [{ type: 'text', text: 'hi' }] }] } } })
    const fetchMock = globalThis.fetch
    const sent: unknown[] = []
    globalThis.fetch = (async (input: RequestInfo | URL, init?: RequestInit) => {
      const req = input instanceof Request ? input : new Request(new URL(String(input), window.location.origin), init)
      if (req.method === 'POST' && new URL(req.url).pathname.endsWith('/messages')) {
        sent.push(await req.json())
        const r = sse({ type: 'start', messageId: 'c1' }, { type: 'data-command', data: { note: 'Compacted the conversation.' } }, { type: 'finish', finishReason: 'stop' })
        return new Response(r.body as string, { headers: r.headers })
      }
      return fetchMock(req)
    }) as typeof fetch
    renderApp(`/chat/${CONV}`)
    await (await log()).findByText('hi')
    await userEvent.type(await composer(), '/compact keep the plan')
    await userEvent.keyboard('{Enter}')
    const l = await log()
    expect(await l.findByText('Compacted the conversation.')).toBeTruthy()
    expect(l.getByText('/compact keep the plan')).toBeTruthy()
    expect(sent).toEqual([{ text: '/compact keep the plan' }])
    expect(screen.queryByRole('button', { name: 'Copy' })).toBeNull()
    cleanup()

    api(running, {
      [`GET /api/chat/conversations/${CONV}`]: {
        body: {
          id: CONV,
          messages: [
            { id: 'c1', role: 'user', parts: [{ type: 'text', text: '/compact keep the plan' }] },
            { id: 'c1-note', role: 'assistant', parts: [{ type: 'data-command', data: { note: 'Compacted the conversation.' } }] },
          ],
        },
      },
    })
    renderApp(`/chat/${CONV}`)
    const again = await log()
    expect(await again.findByText('Compacted the conversation.')).toBeTruthy()
    expect(again.getByText('/compact keep the plan')).toBeTruthy()
  })

  it('says so when a reply ends with no answer, and again once the conversation is loaded again', async () => {
    const note = 'The model ended its turn without writing an answer. Send your message again. If this chat is long, type /compact first to shorten it.'
    api(running, { [`GET /api/chat/conversations/${CONV}`]: { body: { id: CONV, messages: [{ id: 'u1', role: 'user', parts: [{ type: 'text', text: 'hi' }] }] } } })
    const fetchMock = globalThis.fetch
    globalThis.fetch = (async (input: RequestInfo | URL, init?: RequestInit) => {
      const req = input instanceof Request ? input : new Request(new URL(String(input), window.location.origin), init)
      if (req.method === 'POST' && new URL(req.url).pathname.endsWith('/messages')) {
        const r = sse(
          { type: 'start', messageId: 'r1' },
          { type: 'start-step' },
          { type: 'reasoning-start', id: 'r1-1-reasoning0' },
          { type: 'reasoning-delta', id: 'r1-1-reasoning0', delta: 'I should write the report.' },
          { type: 'reasoning-end', id: 'r1-1-reasoning0' },
          { type: 'finish-step' },
          { type: 'data-no-answer', data: { note } },
          { type: 'finish', finishReason: 'stop' },
        )
        return new Response(r.body as string, { headers: r.headers })
      }
      return fetchMock(req)
    }) as typeof fetch
    renderApp(`/chat/${CONV}`)
    await (await log()).findByText('hi')
    await userEvent.type(await composer(), 'Write the report.')
    await userEvent.keyboard('{Enter}')
    expect(await (await log()).findByText(note)).toBeTruthy()
    cleanup()

    api(running, {
      [`GET /api/chat/conversations/${CONV}`]: {
        body: {
          id: CONV,
          messages: [
            { id: 'u1', role: 'user', parts: [{ type: 'text', text: 'Write the report.' }] },
            { id: 'r1', role: 'assistant', parts: [{ type: 'step-start' }, { type: 'reasoning', text: 'I should write the report.', state: 'done' }, { type: 'data-no-answer', data: { note } }] },
          ],
        },
      },
    })
    renderApp(`/chat/${CONV}`)
    expect(await (await log()).findByText(note)).toBeTruthy()
  })
})
