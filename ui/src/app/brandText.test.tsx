import { act, waitFor } from '@testing-library/react'
import { expect, it } from 'vitest'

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
  const words = [document.body.textContent ?? '']
  for (const el of document.body.querySelectorAll('[title],[aria-label],[placeholder],[alt]')) {
    for (const a of ['title', 'aria-label', 'placeholder', 'alt']) words.push(el.getAttribute(a) ?? '')
  }
  return words.join(' ')
}

// The code base's name used as a word: Tapas in any case, or Javo capitalised.
// Identifiers stay, as people type or read them as they are: a path
// (/opt/javo/...), a file (javo-20261030T020000Z.db), the javo command.
const PRODUCT = /.{0,40}(?<![\w/.$-])(?:[Tt][Aa][Pp][Aa][Ss]|Javo)(?![\w/-]|\.\w).{0,40}/g

// The platform shows its own name (branding.name), never the name of the code
// it runs: no page, label or hint may say Tapas.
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

/** Waits until the page's requests are answered and it has rendered what they said. */
async function settled() {
  await act(async () => {
    for (let quiet = 0; quiet < 5; quiet = pending === 0 ? quiet + 1 : 0) await new Promise((r) => setTimeout(r, 0))
  })
}

it('no main page names the code base', { timeout: 120_000 }, async () => {
  window.history.replaceState(null, '', '/?admin=1')
  document.body.innerHTML = '<div id="root"></div>'
  await act(async () => {
    await import('../../mock/main')
  })
  const found: string[] = []
  for (const path of ROUTES) {
    await act(async () => {
      window.history.pushState(null, '', path)
      window.dispatchEvent(new PopStateEvent('popstate'))
    })
    await waitFor(() => expect(document.querySelector('h1')).not.toBeNull(), { timeout: 5000 })
    // Let the page's own requests answer.
    await settled()
    for (const m of shown().matchAll(PRODUCT)) found.push(`${path}: ${m[0]}`)
  }
  expect(found).toEqual([])
})
