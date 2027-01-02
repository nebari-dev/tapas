import { act } from '@testing-library/react'
import { afterEach, expect, it, vi } from 'vitest'

// The main pages, as the mock server (pnpm mock) answers them for a platform admin.
const ROUTES = [
  '/',
  '/apps',
  '/apps/new',
  '/apps/churn',
  '/templates',
  '/jobs',
  '/jobs/new',
  '/jobs/weekly-report',
  '/activity',
  '/knowledge',
  '/files',
  '/workflows/shared',
  '/settings/connections',
  '/settings/notifications',
  '/settings/model',
  '/settings/acting-for-you',
  '/settings/secrets',
  '/settings/deploy',
  '/settings/tokens',
  '/settings/feedback',
  '/settings/about',
  '/admin/models',
  '/admin/connectors',
  '/admin/policies',
  '/admin/agents',
  '/admin/limits',
  '/admin/usage',
  '/admin/apps',
  '/admin/audit',
  '/admin/feedback',
  '/admin/storage',
  '/admin/backups',
  '/no-such-page',
]

/** What a person reads on the page: its text, and the words in titles, labels, placeholders and alt text. */
function shown(): string {
  // Piece by piece: textContent would glue the end of one element to the
  // start of the next, which hides a name there ("30 daysTapas").
  const words: string[] = []
  const texts = document.createTreeWalker(document.body, NodeFilter.SHOW_TEXT)
  while (texts.nextNode()) words.push(texts.currentNode.nodeValue ?? '')
  for (const el of document.body.querySelectorAll('[title],[aria-label],[placeholder],[alt]')) {
    for (const a of ['title', 'aria-label', 'placeholder', 'alt']) words.push(el.getAttribute(a) ?? '')
  }
  return words.join('\n')
}

// The code base's name used as a word: Tapas in any case, or Javo capitalised.
// Identifiers stay, as people type or read them as they are: a path
// (/opt/javo/...), a file (javo-20261030T020000Z.db), the javo command.
const PRODUCT = /.{0,40}(?<![\w/.$-])(?:[Tt][Aa][Pp][Aa][Ss]|Javo)(?![\w/-]|\.\w).{0,40}/g

// The mock's requests not answered yet: window.fetch counts them, whichever
// function the mock puts there.
let pending = 0
let fetchImpl = window.fetch
Object.defineProperty(window, 'fetch', {
  configurable: true,
  get: () => {
    const f = fetchImpl
    return (...args: Parameters<typeof fetch>) => {
      pending++
      return f(...args).finally(() => pending--)
    }
  },
  set: (f: typeof fetch) => {
    fetchImpl = f
  },
})

// Some of a page's text comes on a timer: a request tried again after a wait
// (Activity, 3 s), a poll, the log's stream, a note that goes away. The test's
// clock passes this long on every page, a step at a time, as text may also
// come and go; nothing changes later than 4 s today.
const TIMED_MS = 5000
const STEP_MS = 1000
const realTimeout = globalThis.setTimeout

/**
 * Lets ms pass on the page's clock, then waits, in real time, until the code
 * it loads on demand (lazy) is there, its requests are answered and it has
 * rendered both.
 */
async function pass(ms: number) {
  await act(async () => {
    await vi.advanceTimersByTimeAsync(ms)
    for (let quiet = 0; quiet < 5; quiet = pending === 0 ? quiet + 1 : 0) {
      await vi.dynamicImportSettled()
      await new Promise((r) => realTimeout(r, 0))
    }
  })
}

afterEach(() => {
  vi.useRealTimers()
})

// The platform shows its own name (branding.name), never the name of the code
// it runs: no page, label or hint may say Tapas.
it('no main page names the code base', { timeout: 120_000 }, async () => {
  window.history.replaceState(null, '', '/?admin=1')
  document.body.innerHTML = '<div id="root"></div>'
  await act(async () => {
    await import('../../mock/main')
  })
  vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout', 'setInterval', 'clearInterval', 'Date'] })
  const found = new Set<string>()
  for (const path of ROUTES) {
    await act(async () => {
      window.history.pushState(null, '', path)
      window.dispatchEvent(new PopStateEvent('popstate'))
    })
    for (let at = 0; at <= TIMED_MS; at += STEP_MS) {
      await pass(at === 0 ? 0 : STEP_MS)
      for (const m of shown().matchAll(PRODUCT)) found.add(`${path}: ${m[0]}`)
    }
    // What was read is the page, not its loading state.
    expect(document.querySelector('h1'), path).not.toBeNull()
    expect(shown(), path).not.toMatch(/Loading/)
  }
  expect([...found]).toEqual([])
})
