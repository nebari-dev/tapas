import { act, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { mockApi, renderApp, type Call, type Reply } from '../../../test/api'
import { adminMe, me } from '../../../test/fixtures'
import { choose } from '../../../test/select'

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

const page = (items: unknown[], next?: string, more: Record<string, unknown> = {}) => ({ body: { items, source: 'tapas', ...(next ? { next } : {}), ...more } })
/** A page read from every application's events. */
const platform = (items: unknown[], next?: string, more: Record<string, unknown> = {}) => page(items, next, { source: 'platform', ...more })

const ACCESS = 'GET /api/audit/access'
const access = (reason: string) => ({ body: { show: reason === 'admin' || reason === 'admitted', reason } })

function api(routes: Record<string, Reply | Reply[] | ((c: Call) => Reply)> = {}, audit = true, who = adminMe) {
  return mockApi({
    'GET /api/me': { body: who },
    'GET /api/info': { body: { apiDocs: false, audit, tokenMaxDays: 0, version: 'dev' } },
    [EVENTS]: page([session, token, system]),
    [ACCESS]: access(who === adminMe ? 'admin' : 'not_admitted'),
    ...routes,
  })
}

/** A person who is not a platform admin, whom the audit route gives this reason. */
const auditor = (reason: string, routes: Record<string, Reply | Reply[] | ((c: Call) => Reply)> = {}) => api({ [ACCESS]: access(reason), ...routes }, true, me as never)

const accessCalls = (a: { count: (m: string, p: string) => number }) => a.count('GET', '/api/audit/access')
const problem = (status: number, detail: string) => ({ status, body: { status, title: 'x', detail } })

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
/** Adds a filter from the Add filter menu: its field shows, and has the focus. */
async function addFilter(label: string) {
  await userEvent.click(screen.getByRole('button', { name: 'Add filter' }))
  await userEvent.click(await screen.findByRole('menuitem', { name: label }))
  await waitFor(() => expect(document.activeElement).toBe(screen.getByLabelText(label)))
}
/** Picks how far back to look. */
const when = async (option: string) => choose(screen.getByRole('combobox', { name: 'When' }), option)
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

  it('tells a person the audit route does not admit, who opens the page directly, that it is for admins and auditors, and asks for no events', async () => {
    const a = api({}, true, me as never)
    renderApp('/admin/audit')
    expect(await screen.findByText(/for platform admins and auditors/)).toBeTruthy()
    expect(screen.queryByText('This area is for platform admins.')).toBeNull()
    expect(eventCalls(a)).toHaveLength(0)
  })

  it('page off: no Audit tab, and the audit route is never asked, for an admin or anyone else', async () => {
    const admin = api({}, false)
    const first = renderApp('/admin')
    const tabs = await screen.findByRole('navigation', { name: 'Admin sections' })
    await waitFor(() => expect(admin.count('GET', '/api/info')).toBe(1))
    expect(within(tabs).queryByRole('link', { name: 'Audit' })).toBeNull()
    expect(accessCalls(admin)).toBe(0)
    first.unmount()
    const member = api({ [ACCESS]: access('admitted') }, false, me as never)
    renderApp('/admin/audit')
    expect(await screen.findByText('This area is for platform admins.')).toBeTruthy()
    await waitFor(() => expect(member.count('GET', '/api/info')).toBe(1))
    expect(screen.queryByRole('link', { name: 'Audit' })).toBeNull()
    expect(screen.queryByRole('link', { name: 'Admin' })).toBeNull()
    expect(accessCalls(member)).toBe(0)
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
    if (label !== 'Action') await addFilter(label)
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
      await userEvent.click(screen.getByRole('button', { name: 'Clear all' }))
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
      await when('Custom range')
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
    await when('Custom range')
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

  it('still offers to keep looking after an empty page that has a next', async () => {
    api({ [EVENTS]: page([], 'c1') })
    renderApp('/admin/audit')
    expect(await screen.findByRole('button', { name: 'Keep looking' })).toBeTruthy()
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

const keycloak = {
  id: 'kc-1',
  at: '2026-12-10T09:25:00Z',
  app: 'keycloak',
  action: 'session.create',
  result: 'allowed',
  actor: { kind: 'person', subject: 'sub-dana' },
  via: {},
  object: { kind: 'account', id: 'sub-dana' },
  sourceIp: '10.0.0.7',
}
/** As the reader's clock shows a time on the page. */
const shown = (at: string) => new Intl.DateTimeFormat(undefined, { dateStyle: 'medium', timeStyle: 'short' }).format(new Date(at))
const location = () => screen.getByTestId('location').textContent

describe('Admin audit for auditors', () => {
  it('gives a person the audit route admits an Audit page of its own, with no Admin tabs and no banner', async () => {
    const a = auditor('admitted')
    renderApp('/admin')
    await waitFor(() => expect(location()).toBe('/admin/audit'))
    await ready()
    expect(screen.getByRole('heading', { level: 1, name: 'Audit' })).toBeTruthy()
    expect(screen.queryByRole('heading', { level: 1, name: 'Admin' })).toBeNull()
    expect(screen.queryByRole('navigation', { name: 'Admin sections' })).toBeNull()
    expect(screen.queryByText('This area is for platform admins.')).toBeNull()
    expect(eventCalls(a).length).toBeGreaterThan(0)
    // The sidebar leads them to it by its own name.
    const main = within(screen.getByRole('navigation', { name: 'Main' }))
    expect(main.getByRole('link', { name: 'Audit' }).getAttribute('href')).toBe('/admin/audit')
    expect(main.queryByRole('link', { name: 'Admin' })).toBeNull()
    expect(accessCalls(a)).toBe(1)
  })

  it('does not tell an auditor Admin is for platform admins while the server info is on its way', async () => {
    let release!: () => void
    const hold = new Promise<void>((r) => (release = r))
    const a = auditor('admitted', { 'GET /api/info': { hold, body: { apiDocs: false, audit: true, tokenMaxDays: 0, version: 'dev' } } })
    renderApp('/admin/audit')
    await waitFor(() => expect(a.count('GET', '/api/me')).toBe(1))
    await new Promise((r) => setTimeout(r, 50))
    expect(screen.queryByText('This area is for platform admins.')).toBeNull()
    release()
    await ready()
  })

  it('shows an auditor the Audit link once the audit route answers again, without a reload', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true })
    try {
      const a = auditor('route_unavailable', { [ACCESS]: [access('route_unavailable'), access('admitted')] })
      renderApp('/')
      await waitFor(() => expect(accessCalls(a)).toBe(1))
      expect(screen.queryByRole('link', { name: 'Audit' })).toBeNull()
      await act(() => vi.advanceTimersByTimeAsync(60_000))
      await waitFor(() => expect(accessCalls(a)).toBe(2))
      expect(await screen.findByRole('link', { name: 'Audit' })).toBeTruthy()
    } finally {
      vi.useRealTimers()
    }
  })

  it('sends an admitted auditor who opens another Admin tab to Audit', async () => {
    auditor('admitted')
    renderApp('/admin/connectors')
    await waitFor(() => expect(location()).toBe('/admin/audit'))
    await ready()
  })

  it('never asks the audit route about a platform admin', async () => {
    const a = api()
    renderApp('/admin/audit')
    await ready()
    expect(accessCalls(a)).toBe(0)
  })

  it.each(['not_admitted', 'sign_in_again', 'route_unavailable'])('hides the Audit tab and the Admin link for %s', async (reason) => {
    const a = auditor(reason)
    renderApp('/admin')
    await waitFor(() => expect(accessCalls(a)).toBe(1))
    expect(await screen.findByText('This area is for platform admins.')).toBeTruthy()
    expect(screen.queryByRole('navigation', { name: 'Admin sections' })).toBeNull()
    expect(screen.queryByRole('link', { name: 'Admin' })).toBeNull()
    expect(screen.queryByRole('link', { name: 'Audit' })).toBeNull()
    expect(eventCalls(a)).toHaveLength(0)
  })

  it.each([
    ['not_admitted', /for platform admins and auditors/],
    ['sign_in_again', /sign in again/i],
    ['route_unavailable', /could not ask the audit log/i],
  ])('opened directly, says why for %s, and asks for no events', async (reason, text) => {
    const a = auditor(reason)
    renderApp('/admin/audit')
    expect(await screen.findByText(text)).toBeTruthy()
    expect(screen.queryByRole('navigation', { name: 'Admin sections' })).toBeNull()
    // Nothing to read, so nothing says what the list would hold.
    expect(screen.queryByText(/Who did what/)).toBeNull()
    expect(eventCalls(a)).toHaveLength(0)
  })

  it('asks the audit route again when the person tries again after it could not be reached', async () => {
    const a = auditor('route_unavailable', { [ACCESS]: [access('route_unavailable'), access('admitted')] })
    renderApp('/admin/audit')
    await screen.findByText(/could not ask the audit log/i)
    await userEvent.click(screen.getByRole('button', { name: 'Try again' }))
    await ready()
    expect(accessCalls(a)).toBe(2)
  })

  it('does not say what happened in Tapas alone', async () => {
    auditor('admitted', { [EVENTS]: platform([keycloak]) })
    renderApp('/admin/audit')
    await ready()
    expect(screen.queryByText(/What happened in Tapas/)).toBeNull()
  })
})

describe('Admin audit notices', () => {
  it('says the list is every application, and shows the app of each event', async () => {
    auditor('admitted', { [EVENTS]: platform([session, keycloak]) })
    renderApp('/admin/audit')
    await ready()
    expect(screen.getByText(/every application's events/i)).toBeTruthy()
    expect(screen.getByRole('columnheader', { name: 'App' })).toBeTruthy()
    expect(within(rowOf('session.create')).getByText('keycloak')).toBeTruthy()
  })

  it("has no App column and no notice for this platform's own events with no notice", async () => {
    api()
    renderApp('/admin/audit')
    await ready()
    expect(screen.queryByRole('columnheader', { name: 'App' })).toBeNull()
    expect(screen.queryByText(/every application's events/i)).toBeNull()
    expect(screen.queryByText(/Tapas's own events/i)).toBeNull()
  })

  it("says how many of this platform's events wait to be sent, and since when", async () => {
    auditor('admitted', { [EVENTS]: platform([keycloak], undefined, { pending: 3, oldestPending: '2026-12-10T08:00:00Z' }) })
    renderApp('/admin/audit')
    await ready()
    const note = screen.getByText(/3 of this platform's events are not in the audit log yet/)
    expect(note.closest('[role=status]')?.textContent).toContain(shown('2026-12-10T08:00:00Z'))
  })

  it("says how many of this platform's events the audit log did not take, and who can retry them", async () => {
    auditor('admitted', { [EVENTS]: platform([keycloak], undefined, { setAside: 2 }) })
    renderApp('/admin/audit')
    await ready()
    const note = screen.getByText(/did not take 2 of this platform's events/)
    expect(note.closest('.banner')?.textContent).toMatch(/person who runs this platform/)
    // An auditor cannot run the operator's command.
    expect(note.closest('.banner')?.textContent).not.toMatch(/javo/)
  })

  it('says what waits and what was set aside in one notice', async () => {
    auditor('admitted', { [EVENTS]: platform([keycloak], undefined, { pending: 3, setAside: 2 }) })
    renderApp('/admin/audit')
    await ready()
    const waiting = screen.getByText(/3 of this platform's events are not in the audit log yet/).closest('.banner')
    expect(waiting).toBeTruthy()
    expect(screen.getByText(/did not take 2 of this platform's events/).closest('.banner')).toBe(waiting)
    expect(document.querySelectorAll('.aud-notices .banner')).toHaveLength(1)
  })

  it('says nothing waits when nothing does', async () => {
    auditor('admitted', { [EVENTS]: platform([keycloak], undefined, { pending: 0, setAside: 0 }) })
    renderApp('/admin/audit')
    await ready()
    expect(screen.queryByText(/not in the audit log yet/)).toBeNull()
    expect(screen.queryByText(/did not take/)).toBeNull()
  })

  it.each([
    ['not_auditor', /does not admit you as an auditor/],
    ['sign_in_again', /sign in again/i],
    ['route_timeout', /did not answer in time/],
    ['route_unavailable', /cannot be read right now/],
  ])("says an admin sees this platform's own events, and why, for %s", async (notice, why) => {
    api({ [EVENTS]: page([session], undefined, { notice }) })
    renderApp('/admin/audit')
    await ready()
    const box = screen.getByText(/Only this platform's own events/).closest('.banner') as HTMLElement
    expect(within(box).getByText(why)).toBeTruthy()
  })

  it("lets an admin try every application's events again after a timeout", async () => {
    const a = api({ [EVENTS]: [page([session], undefined, { notice: 'route_timeout' }), platform([keycloak])] })
    renderApp('/admin/audit')
    await ready()
    await userEvent.click(screen.getByRole('button', { name: 'Try again' }))
    expect(await screen.findByText(/every application's events/i)).toBeTruthy()
    expect(eventCalls(a)).toHaveLength(2)
  })

  it.each([
    [403, 'You need to sign in again before the audit log can be read for you.'],
    [403, 'You do not have access to these audit events.'],
    [504, 'The audit log did not answer in time. Try again, or choose a shorter time range.'],
    [502, 'The audit log cannot be read right now. Try again in a few minutes.'],
  ])("shows the server's own words for a %i", async (status, detail) => {
    auditor('admitted', { [EVENTS]: problem(status, detail) })
    renderApp('/admin/audit')
    expect((await screen.findByRole('alert')).textContent).toContain(detail)
  })

  it("titles the timeout apart from the outage", async () => {
    const titleOf = async (status: number) => {
      auditor('admitted', { [EVENTS]: problem(status, 'x') })
      const r = renderApp('/admin/audit')
      const t = (await screen.findByRole('alert')).querySelector('[id]')?.textContent
      r.unmount()
      return t
    }
    const timeout = await titleOf(504)
    const outage = await titleOf(502)
    expect(timeout).toMatch(/took too long/)
    expect(outage).toMatch(/cannot be reached/)
  })

  it('keeps the events already loaded when the audit log fails partway, with its message', async () => {
    auditor('admitted', {
      [EVENTS]: (c) => (c.path.includes('cursor=') ? problem(502, 'The audit log cannot be read right now.') : platform([keycloak], 'c1')),
    })
    renderApp('/admin/audit')
    await ready()
    await userEvent.click(screen.getByRole('button', { name: 'Show more' }))
    expect((await screen.findByRole('alert')).textContent).toContain('The audit log cannot be read right now.')
    expect(screen.getByText('session.create')).toBeTruthy()
    // Still every application's events: an error is not a fallback.
    expect(screen.getByText(/every application's events/i)).toBeTruthy()
  })
})

describe('Admin audit paging over every application', () => {
  /** Every window empty, each searched a day further back, with always one more. */
  const endless = (c: Call) => {
    const n = Number(new URL(c.path, 'http://x').searchParams.get('cursor')?.slice(1) ?? 0)
    return platform([], `c${n + 1}`, { searchedTo: new Date(Date.UTC(2026, 10, 30 - n)).toISOString() })
  }

  it('keeps looking by itself past an empty window, and lists what it finds', async () => {
    const a = auditor('admitted', {
      [EVENTS]: (c) => (c.path.includes('cursor=c1') ? platform([keycloak]) : platform([], 'c1', { searchedTo: '2026-11-10T00:00:00Z' })),
    })
    renderApp('/admin/audit')
    await ready()
    expect(screen.getByText('session.create')).toBeTruthy()
    expect(eventCalls(a)).toHaveLength(2)
    expect(screen.queryByRole('button', { name: 'Keep looking' })).toBeNull()
  })

  it('stops after a few empty windows, says how far it got, and keeps looking when asked', async () => {
    const a = auditor('admitted', { [EVENTS]: endless })
    renderApp('/admin/audit')
    const more = await screen.findByRole('button', { name: 'Keep looking' })
    expect(eventCalls(a)).toHaveLength(4)
    expect(lastQuery(a).get('cursor')).toBe('c3')
    expect(screen.getByText(/Searched back to/).textContent).toContain(shown(new Date(Date.UTC(2026, 10, 27)).toISOString()))
    expect(screen.queryByText('No events yet')).toBeNull()
    await userEvent.click(more)
    await screen.findByRole('button', { name: 'Keep looking' })
    await waitFor(() => expect(eventCalls(a)).toHaveLength(7))
  })

  it('stops looking when asked', async () => {
    let release!: () => void
    const hold = new Promise<void>((r) => (release = r))
    const a = auditor('admitted', {
      [EVENTS]: (c) => (c.path.includes('cursor=c1') ? { hold, ...platform([], 'c2', { searchedTo: '2026-11-01T00:00:00Z' }) } : platform([], 'c1', { searchedTo: '2026-11-10T00:00:00Z' })),
    })
    renderApp('/admin/audit')
    await userEvent.click(await screen.findByRole('button', { name: 'Stop looking' }))
    release()
    expect(await screen.findByRole('button', { name: 'Keep looking' })).toBeTruthy()
    expect(eventCalls(a)).toHaveLength(2)
  })

  it('offers more while next is set, and looks past an empty window that follows events', async () => {
    auditor('admitted', {
      [EVENTS]: (c) => {
        if (c.path.includes('cursor=c2')) return platform([system])
        if (c.path.includes('cursor=c1')) return platform([], 'c2', { searchedTo: '2026-10-01T00:00:00Z' })
        return platform([session], 'c1')
      },
    })
    renderApp('/admin/audit')
    await ready()
    await userEvent.click(screen.getByRole('button', { name: 'Show more' }))
    expect(await screen.findByText('job.run')).toBeTruthy()
    expect(screen.queryByRole('button', { name: /Show more|Keep looking/ })).toBeNull()
  })

  it('says no events match once the search reaches the end empty', async () => {
    auditor('admitted', { [EVENTS]: (c) => (c.path.includes('cursor=c1') ? platform([]) : platform([], 'c1', { searchedTo: '2026-11-10T00:00:00Z' })) })
    renderApp('/admin/audit')
    expect(await screen.findByText('No events yet')).toBeTruthy()
  })
})

describe('Admin audit conflicts', () => {
  const v1 = { ...session, actor: { kind: 'person', name: 'alice', subject: 'sub-alice' } }
  const v2 = { ...session, actor: { kind: 'person', name: 'mallory', subject: 'sub-mallory' } }
  const marks = () => within(screen.getByRole('table', { name: 'Audit events' })).queryAllByText('Conflict')

  it('shows both versions of one event on one page, each marked', async () => {
    auditor('admitted', { [EVENTS]: platform([{ ...v1, conflict: true }, { ...v2, conflict: true }, system]) })
    renderApp('/admin/audit')
    await ready()
    const table = within(screen.getByRole('table', { name: 'Audit events' }))
    expect(table.getByText('alice')).toBeTruthy()
    expect(table.getByText('mallory')).toBeTruthy()
    expect(marks()).toHaveLength(2)
  })

  it('marks two versions of one event that are on two loaded pages', async () => {
    auditor('admitted', { [EVENTS]: (c) => (c.path.includes('cursor=c1') ? platform([v2, system]) : platform([v1], 'c1')) })
    renderApp('/admin/audit')
    await ready()
    expect(marks()).toHaveLength(0)
    await userEvent.click(screen.getByRole('button', { name: 'Show more' }))
    await screen.findByText('mallory')
    expect(marks()).toHaveLength(2)
  })

  it('does not mark the same id in two applications', async () => {
    auditor('admitted', { [EVENTS]: platform([v1, { ...v2, app: 'other' }]) })
    renderApp('/admin/audit')
    await ready()
    expect(marks()).toHaveLength(0)
  })

  it('says what the mark means in the expanded event', async () => {
    auditor('admitted', { [EVENTS]: platform([{ ...v1, conflict: true }, { ...v2, conflict: true }]) })
    renderApp('/admin/audit')
    await ready()
    await userEvent.click(within(screen.getAllByRole('row')[1]).getByRole('button', { name: /Show details/ }))
    expect(within(screen.getByRole('region', { name: /Details of app.create/ })).getByText(/another version of this event/i)).toBeTruthy()
  })

  it('names what differs from the other version', async () => {
    auditor('admitted', { [EVENTS]: platform([{ ...v1, conflict: true }, { ...v2, conflict: true }]) })
    renderApp('/admin/audit')
    await ready()
    await userEvent.click(within(screen.getAllByRole('row')[1]).getByRole('button', { name: /Show details/ }))
    const d = screen.getByRole('region', { name: /Details of app.create/ })
    expect(within(d).getByText(/another version of this event/i).textContent).toMatch(/differs in Who and Subject\./)
    // The facts that differ are marked, and only those.
    expect([...d.querySelectorAll('.aud-diff dt')].map((t) => t.textContent)).toEqual(['Who', 'Subject'])
  })
})

describe('Admin audit filters', () => {
  it('shows the common filters in one bar, and keeps the rest in Add filter', async () => {
    api()
    renderApp('/admin/audit')
    await ready()
    const bar = within(screen.getByRole('form', { name: 'Filters' }))
    expect(bar.getByRole('combobox', { name: 'Person' })).toBeTruthy()
    expect(bar.getByLabelText('Action')).toBeTruthy()
    expect(bar.getByRole('radio', { name: 'Refused' })).toBeTruthy()
    expect(bar.getByRole('combobox', { name: 'When' })).toBeTruthy()
    expect(bar.queryByLabelText('Object kind')).toBeNull()
    expect(bar.queryByLabelText('From')).toBeNull()
    expect(bar.queryByRole('button', { name: 'Clear all' })).toBeNull()
    await userEvent.click(bar.getByRole('button', { name: 'Add filter' }))
    // No App: the list holds only this platform's events.
    expect((await screen.findAllByRole('menuitem')).map((i) => i.textContent)).toEqual(['Object kind', 'Object ID'])
  })

  it('removes an added filter, and what it filtered by', async () => {
    const a = api()
    renderApp('/admin/audit')
    await ready()
    await addFilter('Object kind')
    await userEvent.keyboard('app{Enter}')
    await waitFor(() => expect(lastQuery(a).get('objectKind')).toBe('app'))
    await userEvent.click(screen.getByRole('button', { name: 'Remove the Object kind filter' }))
    await waitFor(() => expect(lastQuery(a).has('objectKind')).toBe(false))
    expect(screen.queryByLabelText('Object kind')).toBeNull()
  })

  it('shows a filter the address holds, even one from Add filter', async () => {
    api()
    renderApp('/admin/audit?kind=job')
    await ready()
    expect((screen.getByLabelText('Object kind') as HTMLInputElement).value).toBe('job')
    await userEvent.click(screen.getByRole('button', { name: 'Add filter' }))
    expect((await screen.findAllByRole('menuitem')).map((i) => i.textContent)).toEqual(['Object ID'])
  })

  it('looks back over a recent stretch, by the clock, with no end', async () => {
    const a = api()
    renderApp('/admin/audit')
    await ready()
    await when('Last 7 days')
    await waitFor(() => expect(lastQuery(a).get('from')).toBeTruthy())
    const back = Date.now() - new Date(lastQuery(a).get('from')!).getTime()
    expect(Math.abs(back - 7 * 86_400_000)).toBeLessThan(60_000)
    expect(lastQuery(a).has('to')).toBe(false)
    expect(location()).toBe('/admin/audit?when=7d')
    expect(screen.queryByLabelText('From')).toBeNull()
  })

  it('takes a custom range of days, and leaves it for a recent stretch', async () => {
    const a = api()
    renderApp('/admin/audit?from=2026-12-01&to=2026-12-05')
    await ready()
    expect((screen.getByLabelText('From') as HTMLInputElement).value).toBe('2026-12-01')
    expect(screen.getByRole('combobox', { name: 'When' }).textContent).toContain('Custom range')
    await when('Last 24 hours')
    await waitFor(() => expect(location()).toBe('/admin/audit?when=1d'))
    expect(screen.queryByLabelText('From')).toBeNull()
    await when('Any time')
    await waitFor(() => expect(lastQuery(a).has('from')).toBe(false))
    expect(location()).toBe('/admin/audit')
  })

  it('suggests the apps it has listed in the App filter', async () => {
    auditor('admitted', { [EVENTS]: platform([session, keycloak]) })
    renderApp('/admin/audit')
    await ready()
    await addFilter('App')
    const list = screen.getByLabelText('App').getAttribute('list')!
    expect([...document.getElementById(list)!.querySelectorAll('option')].map((o) => o.value)).toEqual(['keycloak', 'tapas'])
  })

  it('reads the filters from the address', async () => {
    const a = api()
    renderApp('/admin/audit?action=job.run&result=refused&from=2026-12-01')
    await ready()
    expect(lastQuery(a).get('action')).toBe('job.run')
    expect(lastQuery(a).get('result')).toBe('refused')
    expect(lastQuery(a).get('from')).toBeTruthy()
    expect((screen.getByLabelText('Action') as HTMLInputElement).value).toBe('job.run')
  })

  it('ignores a result or day in the address that is not one', async () => {
    const a = api()
    renderApp('/admin/audit?result=maybe&from=yesterday')
    await ready()
    expect([...lastQuery(a).keys()]).toEqual([])
  })

  it('keeps what else the address holds when a filter changes', async () => {
    api()
    renderApp('/admin/audit?view=compact')
    await ready()
    await filter('Action', 'app.create')
    await waitFor(() => expect(location()).toBe('/admin/audit?view=compact&action=app.create'))
  })

  it('puts the filters in the address, so a filtered list can be shared', async () => {
    api()
    renderApp('/admin/audit')
    await ready()
    await filter('Action', 'app.create')
    await waitFor(() => expect(location()).toBe('/admin/audit?action=app.create'))
    await userEvent.click(screen.getByRole('button', { name: 'Clear all' }))
    await waitFor(() => expect(location()).toBe('/admin/audit'))
  })

  it('marks refused events and leaves allowed ones plain', async () => {
    api({ [EVENTS]: page([session, refused]) })
    renderApp('/admin/audit')
    await ready()
    expect(within(rowOf('app.create')).getByText('Allowed').classList.contains('chip')).toBe(false)
    expect(within(rowOf('connector.call')).getByText('Refused').classList.contains('chip')).toBe(true)
  })
})

describe('Admin audit, every application', () => {
  it('filters by app', async () => {
    const a = auditor('admitted', { [EVENTS]: platform([keycloak]) })
    renderApp('/admin/audit')
    await ready()
    await addFilter('App')
    await filter('App', 'keycloak')
    await waitFor(() => expect(lastQuery(a).get('app')).toBe('keycloak'))
    expect(lastQuery(a).has('scope')).toBe(false)
  })

  it('expands an event to its app, operation, outcome, count and size', async () => {
    const call = { ...refused, result: 'allowed', operation: 'notion-search', outcome: 'ok', count: 12, bytes: 2048 }
    auditor('admitted', { [EVENTS]: platform([call]) })
    renderApp('/admin/audit')
    await ready()
    await expand('connector.call')
    const d = within(screen.getByRole('region', { name: /Details of connector.call/ }))
    expect(d.getByText('App')).toBeTruthy()
    expect(d.getByText('notion-search')).toBeTruthy()
    expect(d.getByText('ok')).toBeTruthy()
    expect(d.getByText('12')).toBeTruthy()
    expect(d.getByText('2.0 KiB')).toBeTruthy()
  })

  it('shows a count of 0, which the event has', async () => {
    auditor('admitted', { [EVENTS]: platform([{ ...refused, count: 0 }]) })
    renderApp('/admin/audit')
    await ready()
    await expand('connector.call')
    const d = within(screen.getByRole('region', { name: /Details of connector.call/ }))
    expect(d.getByText('Count')).toBeTruthy()
  })

  it('leaves out the operation, outcome, count and size lines the event does not have', async () => {
    auditor('admitted', { [EVENTS]: platform([refused]) })
    renderApp('/admin/audit')
    await ready()
    await expand('connector.call')
    const d = within(screen.getByRole('region', { name: /Details of connector.call/ }))
    for (const label of ['Operation', 'Outcome', 'Count', 'Size']) expect(d.queryByText(label)).toBeNull()
  })

  it('expands a sign-in from another application to its address', async () => {
    auditor('admitted', { [EVENTS]: platform([keycloak]) })
    renderApp('/admin/audit')
    await ready()
    await expand('session.create')
    const d = within(screen.getByRole('region', { name: /Details of session.create/ }))
    expect(d.getByText('10.0.0.7')).toBeTruthy()
    expect(d.getByText('keycloak')).toBeTruthy()
  })
})
