import { act, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { mockApi, renderApp, type Call, type Reply } from '../../../test/api'
import { adminMe, me } from '../../../test/fixtures'

afterEach(() => {
  vi.unstubAllGlobals()
})

const EVENTS = 'GET /api/audit/events'

const session = {
  id: 'ev-1',
  at: '2026-12-10T09:30:15Z',
  app: 'tapas',
  action: 'app.create',
  result: 'allowed',
  actor: { kind: 'person', name: 'alice', subject: 'sub-alice' },
  via: { kind: 'session' },
  object: { kind: 'app', id: 'app-1', name: 'my-app', ownerName: 'carol', ownerSubject: 'sub-carol' },
}
const token = {
  id: 'ev-2',
  at: '2026-12-10T09:20:00Z',
  app: 'tapas',
  action: 'secret.delete',
  result: 'allowed',
  actor: { kind: 'person', name: 'bob' },
  via: { kind: 'token', tokenId: 'tok-77' },
  object: { kind: 'secret', id: 'sec-9' },
}
const system = {
  id: 'ev-3',
  at: '2026-12-10T09:10:00Z',
  app: 'tapas',
  action: 'job.run',
  result: 'allowed',
  actor: { kind: 'system', component: 'scheduler' },
  via: { kind: 'system' },
  object: { kind: 'job', id: 'job-3', name: 'nightly' },
}
const refused = {
  id: 'ev-4',
  at: '2026-12-10T09:00:00Z',
  app: 'tapas',
  action: 'connector.call',
  result: 'refused',
  actor: { kind: 'app', name: 'agent-app' },
  via: { kind: 'trusted' },
  object: { kind: 'connector', name: 'github' },
}
const file = {
  id: 'ev-5',
  at: '2026-12-10T08:00:00Z',
  app: 'tapas',
  action: 'file.read',
  result: 'allowed',
  actor: { kind: 'person', name: 'alice' },
  via: { kind: 'session' },
  object: { kind: 'file' },
}

const page = (items: unknown[], next?: string) => ({ body: { items, source: 'tapas', ...(next ? { next } : {}) } })

function api(routes: Record<string, Reply | Reply[] | ((c: Call) => Reply)> = {}, audit = true, who = adminMe) {
  return mockApi({
    'GET /api/me': { body: who },
    'GET /api/info': { body: { apiDocs: false, audit, tokenMaxDays: 0, version: 'dev' } },
    [EVENTS]: page([session, token, system]),
    ...routes,
  })
}

const eventCalls = (a: { calls: Call[] }) => a.calls.filter((c) => c.method === 'GET' && c.path.startsWith('/api/audit/events'))
const lastQuery = (a: { calls: Call[] }) => new URL(eventCalls(a).at(-1)!.path, 'http://x').searchParams
const ready = () => screen.findByRole('table', { name: 'Audit events' })
/** The first row that is about this action. */
const rowOf = (action: string) => within(screen.getByRole('table', { name: 'Audit events' })).getByText(action).closest('tr')!
const expand = async (action: string) => {
  const btn = within(rowOf(action)).getByRole('button', { name: /Show details/ })
  await userEvent.click(btn)
  return btn
}
/** Type into a text filter and press Enter. */
async function filter(label: string, text: string) {
  const box = screen.getByLabelText(label)
  await userEvent.clear(box)
  await userEvent.type(box, `${text}{Enter}`)
}

describe('Admin audit', () => {
  it('has no Audit tab in Admin for an admin while the page is off', async () => {
    api({}, false)
    renderApp('/admin/audit')
    // The page says it is off only once the server info is in, so by then the tabs have seen it too.
    expect(await screen.findByText(/audit page is off/i)).toBeTruthy()
    const tabs = screen.getByRole('navigation', { name: 'Admin sections' })
    expect(within(tabs).getByRole('link', { name: 'Connectors' })).toBeTruthy()
    expect(within(tabs).queryByRole('link', { name: 'Audit' })).toBeNull()
  })

  it('opened directly says the page off and asks for no events', async () => {
    const a = api({}, false)
    renderApp('/admin/audit')
    expect(await screen.findByText(/audit page is off/i)).toBeTruthy()
    expect(eventCalls(a)).toHaveLength(0)
  })

  it('shows loading, not the page off, while the server info is on its way', async () => {
    let release!: () => void
    const hold = new Promise<void>((r) => (release = r))
    const a = api({ 'GET /api/info': { hold, body: { apiDocs: false, audit: true, tokenMaxDays: 0, version: 'dev' } } })
    renderApp('/admin/audit')
    expect(await screen.findByText('Loading')).toBeTruthy()
    expect(screen.queryByText(/audit page is off/i)).toBeNull()
    release()
    await ready()
    expect(eventCalls(a)).toHaveLength(1)
  })

  it('has an Audit tab in Admin for an admin while the page is on', async () => {
    api()
    renderApp('/admin')
    const tabs = await screen.findByRole('navigation', { name: 'Admin sections' })
    const link = await within(tabs).findByRole('link', { name: 'Audit' })
    expect(link.getAttribute('href')).toBe('/admin/audit')
  })

  it('has no Audit tab for a member, even while the page is on', async () => {
    const member = api({}, true, me as never)
    renderApp('/admin')
    expect(await screen.findByText('This area is for platform admins.')).toBeTruthy()
    await waitFor(() => expect(member.count('GET', '/api/info')).toBe(1))
    expect(screen.queryByRole('navigation', { name: 'Admin sections' })).toBeNull()
    expect(screen.queryByRole('link', { name: 'Audit' })).toBeNull()
  })

  it('tells a person who is not an admin that Admin is for platform admins, and asks for no events', async () => {
    const a = api({}, true, me as never)
    renderApp('/admin/audit')
    expect(await screen.findByText('This area is for platform admins.')).toBeTruthy()
    expect(eventCalls(a)).toHaveLength(0)
  })

  it("shows the server's refusal", async () => {
    api({ [EVENTS]: { status: 403, body: { status: 403, title: 'Forbidden', detail: 'You may not read the audit log.' } } })
    renderApp('/admin/audit')
    expect((await screen.findByRole('alert')).textContent).toContain('You may not read the audit log.')
  })

  it('lists the newest events with who, action, object and result', async () => {
    const a = api({ [EVENTS]: page([session, refused]) })
    renderApp('/admin/audit')
    await ready()
    const r = rowOf('app.create')
    expect(within(r).getByText('alice')).toBeTruthy()
    expect(within(r).getByText('my-app')).toBeTruthy()
    expect(within(r).getByText('Allowed')).toBeTruthy()
    expect(within(rowOf('connector.call')).getByText('Refused')).toBeTruthy()
    expect([...lastQuery(a).keys()]).toEqual([])
  })

  it('expands a session event to who, how, the object with its owner, the result and the exact time', async () => {
    api()
    renderApp('/admin/audit')
    await ready()
    const btn = await expand('app.create')
    expect(btn.getAttribute('aria-expanded')).toBe('true')
    const d = within(screen.getByRole('region', { name: /Details of app.create/ }))
    expect(d.getByText('Browser session')).toBeTruthy()
    expect(d.getByText('sub-alice')).toBeTruthy()
    expect(d.getByText('carol')).toBeTruthy()
    expect(d.getByText('sub-carol')).toBeTruthy()
    expect(d.getByText('app my-app')).toBeTruthy()
    expect(d.getByText('app-1')).toBeTruthy()
    expect(d.getByText(/Allowed/)).toBeTruthy()
    expect(d.getByText('2026-12-10T09:30:15Z')).toBeTruthy()
    await userEvent.click(btn)
    expect(btn.getAttribute('aria-expanded')).toBe('false')
    expect(screen.queryByRole('region', { name: /Details of app.create/ })).toBeNull()
  })

  it('expands a token event with the token id', async () => {
    api()
    renderApp('/admin/audit')
    await ready()
    await expand('secret.delete')
    const d = within(screen.getByRole('region', { name: /Details of secret.delete/ }))
    expect(d.getByText(/API token/)).toBeTruthy()
    expect(d.getByText('tok-77')).toBeTruthy()
    // No subject was given: no empty label for it.
    expect(d.queryByText('Subject')).toBeNull()
    expect(d.queryByText('Owner')).toBeNull()
  })

  it('expands a system event with its component', async () => {
    api()
    renderApp('/admin/audit')
    await ready()
    await expand('job.run')
    const d = within(screen.getByRole('region', { name: /Details of job.run/ }))
    expect(d.getByText(/System component/)).toBeTruthy()
    expect(d.getByText('scheduler')).toBeTruthy()
  })

  it('expands a trusted agent event, refused', async () => {
    api({ [EVENTS]: page([refused]) })
    renderApp('/admin/audit')
    await ready()
    await expand('connector.call')
    const d = within(screen.getByRole('region', { name: /Details of connector.call/ }))
    expect(d.getByText(/Trusted agent/)).toBeTruthy()
    expect(d.getByText(/Refused/)).toBeTruthy()
  })

  it('shows the id of an object with no name, and the kind of one with neither', async () => {
    api({ [EVENTS]: page([token, file]) })
    renderApp('/admin/audit')
    await ready()
    expect(within(rowOf('secret.delete')).getByText('sec-9')).toBeTruthy()
    expect(within(rowOf('file.read')).getByText('file')).toBeTruthy()
  })

  it('renders text from the answer as text, not as markup', async () => {
    const evil = { ...session, object: { kind: 'app', name: '<img src=x onerror=alert(1)>' } }
    api({ [EVENTS]: page([evil]) })
    renderApp('/admin/audit')
    await ready()
    expect(screen.getByText('<img src=x onerror=alert(1)>')).toBeTruthy()
    expect(screen.getByRole('table', { name: 'Audit events' }).querySelector('img')).toBeNull()
  })

  it('shows loading while the first page is on its way', async () => {
    let release!: () => void
    const hold = new Promise<void>((r) => (release = r))
    api({ [EVENTS]: { hold, ...page([session]) } })
    renderApp('/admin/audit')
    expect(await screen.findByText('Loading events')).toBeTruthy()
    release()
    await ready()
  })

  it('says there are no events, in other words when filters are set', async () => {
    api({ [EVENTS]: page([]) })
    renderApp('/admin/audit')
    expect(await screen.findByText('No events yet')).toBeTruthy()
    await filter('Action', 'app.create')
    expect(await screen.findByText('No events match these filters')).toBeTruthy()
  })

  it('shows an error with a way to try again', async () => {
    api({ [EVENTS]: [{ status: 422, body: { status: 422, title: 'Unprocessable Entity', detail: 'The log cannot be read.' } }, page([session])] })
    renderApp('/admin/audit')
    expect((await screen.findByRole('alert')).textContent).toContain('The log cannot be read.')
    await userEvent.click(screen.getByRole('button', { name: 'Try again' }))
    await ready()
  })

  it.each([
    ['Action', 'app.create', 'action'],
    ['Object kind', 'app', 'objectKind'],
    ['Object ID', 'app-1', 'objectId'],
  ])('sends the %s filter on Enter', async (label, text, param) => {
    const a = api()
    renderApp('/admin/audit')
    await ready()
    const before = eventCalls(a).length
    await userEvent.type(screen.getByLabelText(label), text)
    // Nothing is asked per keystroke.
    expect(eventCalls(a)).toHaveLength(before)
    await userEvent.keyboard('{Enter}')
    await waitFor(() => expect(lastQuery(a).get(param)).toBe(text))
  })

  it('sends a text filter when the field is left', async () => {
    const a = api()
    renderApp('/admin/audit')
    await ready()
    await userEvent.type(screen.getByLabelText('Action'), 'job.run')
    await userEvent.tab()
    await waitFor(() => expect(lastQuery(a).get('action')).toBe('job.run'))
  })

  it('hints at the exact match with an example', async () => {
    api()
    renderApp('/admin/audit')
    await ready()
    const hint = screen.getByLabelText('Action').getAttribute('aria-describedby')!
    expect(document.getElementById(hint)?.textContent).toMatch(/exactly.*app\.create/)
  })

  it('sends the result filter', async () => {
    const a = api()
    renderApp('/admin/audit')
    await ready()
    await userEvent.click(screen.getByRole('radio', { name: 'Refused' }))
    await waitFor(() => expect(lastQuery(a).get('result')).toBe('refused'))
    await userEvent.click(screen.getByRole('radio', { name: 'All' }))
    await waitFor(() => expect(lastQuery(a).has('result')).toBe(false))
  })

  it('filters by a person picked from the directory, by identity name', async () => {
    const a = api({ 'GET /api/directory': { body: { people: [{ id: 'alice', displayName: 'Alice A', email: 'alice@x.org' }], groups: [{ value: 'team-a' }] } } })
    renderApp('/admin/audit')
    await ready()
    await userEvent.type(screen.getByRole('combobox', { name: 'Person' }), 'ali')
    await userEvent.click(await screen.findByRole('option', { name: /Alice A/ }))
    await waitFor(() => expect(lastQuery(a).get('person')).toBe('alice'))
    // Groups do not belong here.
    expect(screen.queryByText('team-a')).toBeNull()
  })

  it('filters by a name the directory does not return', async () => {
    const a = api({ 'GET /api/directory': { body: { people: [], groups: [] } } })
    renderApp('/admin/audit')
    await ready()
    await userEvent.type(screen.getByRole('combobox', { name: 'Person' }), 'gone-person{Enter}')
    await waitFor(() => expect(lastQuery(a).get('person')).toBe('gone-person'))
  })

  describe('the person filter', () => {
    const dir = { body: { people: [{ id: 'local', displayName: 'Local User', email: 'local@x.org' }], groups: [] } }
    const box = () => screen.getByRole('combobox', { name: 'Person' }) as HTMLInputElement
    const person = (a: { calls: Call[] }) => lastQuery(a).get('person')
    /** Type "loc" and pick the person with the mouse. */
    async function pick(a: { calls: Call[] }) {
      await userEvent.type(box(), 'loc')
      await userEvent.click(await screen.findByRole('option', { name: /Local User/ }))
      await waitFor(() => expect(person(a)).toBe('local'))
      // Downshift syncs the box in an effect after the pick; look after it ran.
      await act(async () => {})
    }
    async function setup() {
      const a = api({ 'GET /api/directory': dir })
      renderApp('/admin/audit')
      await ready()
      return a
    }

    it('shows the picked person in the box after a mouse pick', async () => {
      const a = await setup()
      await pick(a)
      expect(box().value).toBe('local')
    })

    it('shows the picked person in the box after a keyboard pick', async () => {
      const a = await setup()
      await userEvent.type(box(), 'loc')
      await screen.findByRole('option', { name: /Local User/ })
      await userEvent.keyboard('{ArrowDown}{Enter}')
      await waitFor(() => expect(person(a)).toBe('local'))
      expect(box().value).toBe('local')
    })

    it('puts the name back when the same person is picked again after typing something else', async () => {
      const a = await setup()
      await pick(a)
      await userEvent.clear(box())
      await userEvent.type(box(), 'loc')
      await userEvent.click(await screen.findByRole('option', { name: /Local User/ }))
      expect(box().value).toBe('local')
      expect(person(a)).toBe('local')
    })

    it('removes the filter when the box is emptied and the field left', async () => {
      const a = await setup()
      await pick(a)
      await userEvent.clear(box())
      await userEvent.tab()
      await waitFor(() => expect(lastQuery(a).has('person')).toBe(false))
      expect(box().value).toBe('')
    })

    it('removes the filter when the box is emptied and Enter is pressed', async () => {
      const a = await setup()
      await pick(a)
      await userEvent.clear(box())
      await userEvent.keyboard('{Enter}')
      await waitFor(() => expect(lastQuery(a).has('person')).toBe(false))
      expect(box().value).toBe('')
    })

    it('puts the applied person back on Escape', async () => {
      const a = await setup()
      await pick(a)
      await userEvent.clear(box())
      await userEvent.type(box(), 'zzz')
      await userEvent.keyboard('{Escape}')
      expect(box().value).toBe('local')
      expect(person(a)).toBe('local')
    })

    it('empties the box on Clear filters', async () => {
      const a = await setup()
      await pick(a)
      await userEvent.click(screen.getByRole('button', { name: 'Clear filters' }))
      await waitFor(() => expect(lastQuery(a).has('person')).toBe(false))
      expect(box().value).toBe('')
    })

    it('keeps a typed name the directory does not return, trimmed, in the box and the filter', async () => {
      const a = await setup()
      await userEvent.type(box(), 'gone-person {Enter}')
      await waitFor(() => expect(person(a)).toBe('gone-person'))
      expect(box().value).toBe('gone-person')
    })
  })

  describe('in a zone with a clock change', () => {
    // The UI's tsconfig has no node types; the test runs in node.
    const env = (globalThis as unknown as { process: { env: Record<string, string | undefined> } }).process.env
    const was = env.TZ
    afterEach(() => {
      if (was === undefined) delete env.TZ
      else env.TZ = was
    })

    // Europe/London: the clocks go forward at 01:00 UTC on 29 March 2026, so that day is 23 hours long.
    it('sends From and To as RFC 3339, To as the start of the next day by the calendar', async () => {
      env.TZ = 'Europe/London'
      // If this process keeps its zone the literals below mean nothing: say so instead of passing.
      expect(new Date(2026, 2, 30).getTimezoneOffset()).toBe(-60)
      const a = api()
      renderApp('/admin/audit')
      await ready()
      await userEvent.type(screen.getByLabelText('From'), '2026-03-29')
      await userEvent.type(screen.getByLabelText('To'), '2026-03-29')
      await waitFor(() => expect(lastQuery(a).get('to')).toBeTruthy())
      expect(lastQuery(a).get('from')).toBe('2026-03-29T00:00:00.000Z')
      // Adding 24 hours would give 2026-03-30T00:00:00.000Z, which is 01:00 on the 30th.
      expect(lastQuery(a).get('to')).toBe('2026-03-29T23:00:00.000Z')
    })
  })

  it('says From is later than To by the fields and does not ask', async () => {
    const a = api()
    renderApp('/admin/audit')
    await ready()
    await userEvent.type(screen.getByLabelText('From'), '2026-03-28')
    await userEvent.type(screen.getByLabelText('To'), '2026-03-20')
    expect(await screen.findByText(/later than To/i)).toBeTruthy()
    expect(screen.getByLabelText('From').getAttribute('aria-invalid')).toBe('true')
    expect(eventCalls(a).every((c) => !new URL(c.path, 'http://x').searchParams.get('to'))).toBe(true)
  })

  it('offers more while there is a next page and loads it with the cursor', async () => {
    const a = api({ [EVENTS]: (c) => (c.path.includes('cursor=c1') ? page([system]) : page([session], 'c1')) })
    renderApp('/admin/audit')
    await ready()
    await userEvent.click(screen.getByRole('button', { name: 'Show more' }))
    await waitFor(() => expect(screen.getByText('job.run')).toBeTruthy())
    expect(screen.getByText('app.create')).toBeTruthy()
    expect(lastQuery(a).get('cursor')).toBe('c1')
    expect(screen.queryByRole('button', { name: 'Show more' })).toBeNull()
  })

  it('still offers more after an empty page that has a next', async () => {
    api({ [EVENTS]: page([], 'c1') })
    renderApp('/admin/audit')
    expect(await screen.findByRole('button', { name: 'Show more' })).toBeTruthy()
    expect(screen.queryByText('No events yet')).toBeNull()
  })

  it('starts again from the newest when a filter changes, without the old events', async () => {
    let release!: () => void
    const hold = new Promise<void>((r) => (release = r))
    const a = api({
      [EVENTS]: (c) => {
        const q = new URL(c.path, 'http://x').searchParams
        if (q.get('action') === 'job.run') return { hold, ...page([system]) }
        return page([session], 'c1')
      },
    })
    renderApp('/admin/audit')
    await ready()
    await userEvent.click(screen.getByRole('button', { name: 'Show more' }))
    await waitFor(() => expect(lastQuery(a).get('cursor')).toBe('c1'))
    await filter('Action', 'job.run')
    // The old filter's events are not shown as if they matched.
    await waitFor(() => expect(screen.queryByText('app.create')).toBeNull())
    release()
    expect(await screen.findByText('job.run')).toBeTruthy()
    expect(lastQuery(a).get('cursor')).toBeNull()
    expect(lastQuery(a).get('action')).toBe('job.run')
  })

  it('keeps the loaded events when a further page fails, and lets the person try again', async () => {
    let n = 0
    api({
      [EVENTS]: (c) => {
        if (!c.path.includes('cursor=')) return page([session], 'c1')
        n++
        return n === 1 ? { status: 403, body: { status: 403, title: 'Forbidden', detail: 'Not now.' } } : page([system])
      },
    })
    renderApp('/admin/audit')
    await ready()
    await userEvent.click(screen.getByRole('button', { name: 'Show more' }))
    expect((await screen.findByRole('alert')).textContent).toContain('Not now.')
    expect(screen.getByText('app.create')).toBeTruthy()
    await userEvent.click(screen.getByRole('button', { name: 'Try again' }))
    expect(await screen.findByText('job.run')).toBeTruthy()
    expect(screen.queryByRole('alert')).toBeNull()
  })
})
