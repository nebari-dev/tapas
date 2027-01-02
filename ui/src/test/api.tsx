import { QueryClientProvider } from '@tanstack/react-query'
import { render } from '@testing-library/react'
import { StrictMode, type ReactNode } from 'react'
import { MemoryRouter, useLocation, useNavigate, type NavigateFunction } from 'react-router'
import { vi } from 'vitest'
import { AppRoutes } from '../app/App'
import { makeQueryClient } from '../lib/queries'

export interface Reply {
  status?: number
  body?: unknown
  headers?: Record<string, string>
  /** The response waits for this promise, so a test can keep a request in flight. */
  hold?: Promise<unknown>
}

export interface Call {
  method: string
  path: string
  /** Parsed JSON, or the text of a body that is not JSON (an uploaded file). */
  body: unknown
  contentType: string | null
}

type Handler = Reply | ((call: Call) => Reply)

const WARM = 'POST /api/files/warm'
const PENDING = 'GET /api/plans'
const REQUESTS = 'GET /api/approval-requests'
const QUESTIONS = 'GET /api/questions'
const LIMIT = 'GET /api/ai/limit'
const WORKFLOWS = 'GET /api/workflows'
const GAPS = 'GET /api/gaps/status'
const APP_CONSENTS = 'GET /api/app-calls/consents'

let answering = 0

/** How many requests the mock is answering now, without those a test holds. */
export const requestsInFlight = () => answering

/**
 * Replaces fetch with a table keyed by "METHOD /path" (query string ignored
 * in the key). An array answers in order and repeats its last entry.
 * Unmatched requests answer 500 so a missing mock fails loudly.
 */
export function mockApi(routes: Record<string, Handler | Handler[]>) {
  const calls: Call[] = []
  const seen: Record<string, number> = {}
  const answer = async (input: RequestInfo | URL, init?: RequestInit) => {
    const req = input instanceof Request ? input : new Request(new URL(String(input), window.location.origin), init)
    const url = new URL(req.url)
    const text = req.method === 'GET' ? '' : await req.text()
    const contentType = req.headers.get('Content-Type')
    const isJSON = !contentType || contentType.includes('json')
    const call: Call = {
      method: req.method,
      path: url.pathname + url.search,
      body: text ? (isJSON ? JSON.parse(text) : text) : undefined,
      contentType,
    }
    const key = `${req.method} ${url.pathname}`
    // Pages warm the home folder on load; a test that does not mock it
    // neither sees the call nor has to answer it.
    if (key === WARM && !(key in routes)) return json({ status: 204 })
    // The sidebar counts pending plans on every page; a test that does not
    // mock the list sees none.
    if (key === PENDING && !(key in routes)) return json({ body: [] })
    // It counts requests from apps too; a test that does not mock them sees
    // the server's switch off, as before the feature.
    if (key === REQUESTS && !(key in routes)) return json({ status: 404, body: { title: 'Not Found' } })
    // It counts the questions waiting on the person too.
    if (key === QUESTIONS && !(key in routes)) return json({ body: { items: [] } })
    // Activity reads what workflows told the person; a test that does not mock it sees nothing.
    if (key === 'GET /api/notices' && !(key in routes)) return json({ body: { items: [] } })
    // Home asks for the person's layout; a test that does not mock it draws the standard one.
    if (key === 'GET /api/home' && !(key in routes)) return json({ body: { custom: false, rev: 0, embedApps: false } })
    // Chat asks for the spending limit when a reply fails; a test that does
    // not mock it runs where limits are off.
    if (key === LIMIT && !(key in routes)) return json({ body: { enabled: false } })
    // The Workflows page asks whether sharing is on; a test that does not
    // mock it runs where sharing is off.
    if (key === WORKFLOWS && !(key in routes)) return json({ status: 404, body: { title: 'Sharing workflows is not turned on on this install.' } })
    // The sidebar asks whether Report a gap is on; a test that does not
    // mock it runs where it is off.
    if (key === GAPS && !(key in routes)) return json({ body: { enabled: false } })
    // Connected accounts lists the apps the person let use them; a test
    // that does not mock it runs where app calls are off.
    if (key === APP_CONSENTS && !(key in routes)) return json({ status: 404, body: { title: 'Apps cannot use connected accounts on this install.' } })
    calls.push(call)
    const entry = routes[key]
    if (!entry) return json({ status: 500, body: { title: `unmocked ${key}` } })
    let h: Handler
    if (Array.isArray(entry)) {
      const i = seen[key] ?? 0
      seen[key] = i + 1
      h = entry[Math.min(i, entry.length - 1)]
    } else h = entry
    const reply = typeof h === 'function' ? h(call) : h
    if (reply.hold) {
      answering--
      await Promise.resolve(reply.hold).finally(() => answering++)
    }
    return json(reply)
  }
  const fetchMock = vi.fn((input: RequestInfo | URL, init?: RequestInit) => {
    answering++
    return answer(input, init).finally(() => answering--)
  })
  vi.stubGlobal('fetch', fetchMock)
  return { calls, count: (method: string, path: string) => calls.filter((c) => c.method === method && c.path.split('?')[0] === path).length }
}

function json(r: Reply): Response {
  const status = r.status ?? 200
  // Text, or text that keeps coming (a followed log), as plain text.
  if (typeof r.body === 'string' || r.body instanceof ReadableStream) {
    return new Response(r.body, { status, headers: { 'Content-Type': 'text/plain; charset=utf-8', ...r.headers } })
  }
  const body = status === 204 ? null : JSON.stringify(r.body ?? {})
  const type = status >= 400 ? 'application/problem+json' : 'application/json'
  return new Response(body, { status, headers: { 'Content-Type': type, ...r.headers } })
}

let navigateFn: NavigateFunction | undefined

function LocationProbe() {
  const loc = useLocation()
  navigateFn = useNavigate()
  return <output data-testid="location">{loc.pathname + loc.search}</output>
}

/** Renders the whole app at path; strict renders it in StrictMode, as main.tsx does, so effects run twice. */
export function renderApp(path: string, { strict = false }: { strict?: boolean } = {}) {
  const app = (
    <QueryClientProvider client={makeQueryClient()}>
      <MemoryRouter initialEntries={[path]}>
        <AppRoutes />
        <LocationProbe />
      </MemoryRouter>
    </QueryClientProvider>
  )
  return render(strict ? <StrictMode>{app}</StrictMode> : app)
}

/** Moves the rendered app as the browser would: a path, or -1 for Back. */
export function go(to: string | number) {
  if (!navigateFn) throw new Error('no app rendered')
  if (typeof to === 'number') void navigateFn(to)
  else void navigateFn(to)
}

export function location(): string {
  return document.querySelector('[data-testid="location"]')?.textContent ?? ''
}

/** Renders one component with the data and routing it needs, without the app shell. */
export function renderIn(ui: ReactNode) {
  return render(
    <QueryClientProvider client={makeQueryClient()}>
      <MemoryRouter>{ui}</MemoryRouter>
    </QueryClientProvider>,
  )
}
