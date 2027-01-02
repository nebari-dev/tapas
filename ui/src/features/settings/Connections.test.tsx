import { screen, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { mockApi, renderApp } from '../../test/api'
import { me } from '../../test/fixtures'

afterEach(() => {
  vi.unstubAllGlobals()
})

const chat = {
  id: 'c-1',
  catalogId: '',
  slug: 'chat',
  name: 'Team chat',
  connected: true,
  status: 'active',
  state: 'connected',
  connectedAt: '2026-11-20T10:00:00Z',
  connectUrl: 'https://tapas.example.org/settings/connections',
  tools: [
    { name: 'chat__list_channels', mode: 'read' },
    { name: 'chat__post_message', mode: 'write' },
  ],
}
const tickets = { ...chat, id: 'c-2', slug: 'tickets', name: 'Tickets', connected: false, status: undefined, state: 'not_connected', connectedAt: undefined }
const docs = { ...chat, id: 'c-3', slug: 'docs', name: 'Docs', status: 'needs_reauth', state: 'needs_reconnect' }

function api(routes: Parameters<typeof mockApi>[0] = {}) {
  return mockApi({
    'GET /api/me': { body: me },
    'GET /api/connectors': { body: { items: [chat, tickets, docs] } },
    ...routes,
  })
}

const row = async (name: string) => (await screen.findByRole('listitem', { name })) as HTMLElement

describe('Connected accounts', () => {
  it('lists every connector the person may use, one row each, with its status', async () => {
    api()
    renderApp('/settings/connections')
    expect((await screen.findByRole('link', { name: 'Connected accounts' })).getAttribute('aria-current')).toBe('page')
    const list = await screen.findByRole('list', { name: 'Connected accounts' })
    expect(within(list).getAllByRole('listitem')).toHaveLength(3)
    expect((await row('Team chat')).textContent).toContain('Connected since 20 Nov 2026')
    expect((await row('Team chat')).textContent).toContain('Tools: list_channels; post_message asks you first')
    expect(within(await row('Team chat')).getByRole('button', { name: 'Disconnect Team chat' })).toBeTruthy()
    expect((await row('Tickets')).textContent).toContain('Not connected')
    expect(within(await row('Tickets')).getByRole('button', { name: 'Connect Tickets' })).toBeTruthy()
    expect((await row('Docs')).textContent).toContain('Needs reconnecting')
    expect(within(await row('Docs')).getByRole('button', { name: 'Reconnect Docs' })).toBeTruthy()
  })

  it('says a connection needs reconnecting when the connector changed since the person connected', async () => {
    api({ 'GET /api/connectors': { body: { items: [{ ...chat, state: 'settings_changed' }] } } })
    renderApp('/settings/connections')
    const r = await row('Team chat')
    expect(r.textContent).toContain("Needs reconnecting: the connector's settings changed since you connected")
    expect(within(r).getByRole('button', { name: 'Reconnect Team chat' })).toBeTruthy()
  })

  it("says when it last tried a service that did not answer, on the reader's clock", async () => {
    const tried = new Date(2026, 11, 10, 14, 3).toISOString()
    api({ 'GET /api/connectors': { body: { items: [{ ...chat, state: 'unavailable', stateSince: tried }] } } })
    renderApp('/settings/connections')
    const r = await row('Team chat')
    expect(r.textContent).toContain('Not working right now: the service did not answer. Last tried 10 Dec 2026, 14:03')
    expect(within(r).queryByRole('button', { name: 'Reconnect Team chat' })).toBeNull()
  })

  it('reads the row from the state the server answers', async () => {
    api({
      'GET /api/connectors': {
        body: {
          items: [
            { ...chat, connectedAt: undefined, state: 'connected', stateSince: '2026-12-03T10:00:00Z' },
            { ...tickets, connected: true, status: 'active', state: 'needs_reconnect' },
            { ...docs, connected: false, status: undefined, state: 'not_connected' },
          ],
        },
      },
    })
    renderApp('/settings/connections')
    expect((await row('Team chat')).textContent).toContain('Connected since 3 Dec 2026')
    expect((await row('Tickets')).textContent).toContain('Needs reconnecting: the service no longer accepts it')
    expect(within(await row('Tickets')).getByRole('button', { name: 'Reconnect Tickets' })).toBeTruthy()
    expect((await row('Docs')).textContent).toContain('Not connected')
    expect(within(await row('Docs')).getByRole('button', { name: 'Connect Docs' })).toBeTruthy()
  })

  it('checks a connection with the service now and shows what it found', async () => {
    const m = api({
      'GET /api/connectors': { body: { items: [{ ...chat, state: 'connected' }, tickets] } },
      'POST /api/connectors/c-1/check': { body: { connector: { ...chat, state: 'needs_reconnect' } } },
    })
    renderApp('/settings/connections')
    expect(within(await row('Tickets')).queryByRole('button', { name: 'Check Tickets' })).toBeNull()
    await userEvent.click(within(await row('Team chat')).getByRole('button', { name: 'Check Team chat' }))
    await vi.waitFor(() => expect(m.count('POST', '/api/connectors/c-1/check')).toBe(1))
    expect(await within(await row('Team chat')).findByText('Needs reconnecting: the service no longer accepts it')).toBeTruthy()
    expect(within(await row('Team chat')).getByRole('button', { name: 'Reconnect Team chat' })).toBeTruthy()
  })

  it('says why a check could not run', async () => {
    const wait = 'This connection was checked a moment ago. Try again in a minute.'
    api({
      'GET /api/connectors': { body: { items: [{ ...chat, state: 'connected' }] } },
      'POST /api/connectors/c-1/check': { status: 429, body: { status: 429, title: wait } },
    })
    renderApp('/settings/connections')
    await userEvent.click(within(await row('Team chat')).getByRole('button', { name: 'Check Team chat' }))
    expect(await screen.findByText(wait)).toBeTruthy()
    expect((await row('Team chat')).textContent).toContain('Connected since 20 Nov 2026')
  })

  it("shows each catalogue connector's vendor logo to a member, and a plug for a custom one", async () => {
    api({ 'GET /api/connectors': { body: { items: [{ ...chat, catalogId: 'slack', name: 'Slack' }, tickets] } } })
    renderApp('/settings/connections')
    expect((await row('Slack')).querySelector('.mark')).not.toBeNull()
    expect((await row('Tickets')).querySelector('svg.lucide-plug')).not.toBeNull()
  })

  it('says so when there is nothing to connect', async () => {
    api({ 'GET /api/connectors': { body: { items: [] } } })
    renderApp('/settings/connections')
    expect(await screen.findByText('No connectors yet')).toBeTruthy()
  })

  it('says calmly that connectors are not turned on when the platform has them off', async () => {
    api({ 'GET /api/connectors': { status: 409, body: { status: 409, title: 'Connectors are off on this platform (connectors.enabled in the platform config).' } } })
    renderApp('/settings/connections')
    expect(await screen.findByText('Connectors are not turned on')).toBeTruthy()
    expect(screen.queryByText(/Connectors are off on this platform/)).toBeNull()
    expect(document.querySelector('.banner')).toBeNull()
  })

  it('sends the browser to the vendor to connect', async () => {
    const assign = vi.fn()
    vi.stubGlobal('location', { ...window.location, origin: window.location.origin, assign })
    const signIn = 'https://tickets.example.org/oauth/authorize?state=s-1'
    const m = api({ 'POST /api/connectors/c-2/connect': { body: { authorizeUrl: signIn } } })
    renderApp('/settings/connections')
    await userEvent.click(within(await row('Tickets')).getByRole('button', { name: 'Connect Tickets' }))
    await vi.waitFor(() => expect(assign).toHaveBeenCalledWith(signIn))
    expect(m.count('POST', '/api/connectors/c-2/connect')).toBe(1)
  })

  it('shows why connecting could not start', async () => {
    const assign = vi.fn()
    vi.stubGlobal('location', { ...window.location, origin: window.location.origin, assign })
    api({ 'POST /api/connectors/c-2/connect': { status: 502, body: { status: 502, title: 'Tickets did not answer. Try again in a minute.' } } })
    renderApp('/settings/connections')
    await userEvent.click(within(await row('Tickets')).getByRole('button', { name: 'Connect Tickets' }))
    expect(await screen.findByText('Tickets did not answer. Try again in a minute.')).toBeTruthy()
    expect(assign).not.toHaveBeenCalled()
  })

  it('disconnects only after asking', async () => {
    const m = api({
      'GET /api/connectors': [{ body: { items: [chat] } }, { body: { items: [{ ...chat, connected: false, status: undefined, state: 'not_connected', connectedAt: undefined }] } }],
      'DELETE /api/connectors/c-1/connection': { body: { revoke: 'kept', accessUrl: 'https://chat.example.org/access' } },
    })
    renderApp('/settings/connections')
    await userEvent.click(within(await row('Team chat')).getByRole('button', { name: 'Disconnect Team chat' }))
    const ask = await screen.findByRole('alertdialog', { name: 'Disconnect Team chat?' })
    expect(m.count('DELETE', '/api/connectors/c-1/connection')).toBe(0)
    await userEvent.click(within(ask).getByRole('button', { name: 'Disconnect' }))
    await vi.waitFor(() => expect(m.count('DELETE', '/api/connectors/c-1/connection')).toBe(1))
    await vi.waitFor(() => expect(screen.queryByRole('alertdialog')).toBeNull())
    expect(await within(await row('Team chat')).findByRole('button', { name: 'Connect Team chat' })).toBeTruthy()
    // The access may live on at the service: says why, and where to end it.
    const line = await row('Team chat')
    expect(line.textContent).toContain('Team chat was not asked to end the access')
    expect(within(line).getByRole('link', { name: 'End it at Team chat' }).getAttribute('href')).toBe('https://chat.example.org/access')
  })

  describe('with shared accounts', () => {
    const sales = { id: 's-1', name: 'Sales', account: 'sales@example.com', state: 'connected' }
    const bot = { id: 's-2', name: 'Alerts bot', account: '', state: 'connected' }
    const choice = async (name: string) => within(await row(name)).getByRole('radiogroup', { name: `Account your agents use for ${name}` })

    it('chooses none for someone without an account, and names each one they may choose', async () => {
      api({ 'GET /api/connectors': { body: { items: [{ ...tickets, shared: [sales, bot], using: '' }] } } })
      renderApp('/settings/connections')
      const g = await choice('Tickets')
      expect((within(g).getByRole('radio', { name: /^Your own account/ }) as HTMLInputElement).checked).toBe(true)
      expect(g.textContent).toContain('Not connected, so calls do not work.')
      expect(within(g).getByRole('radio', { name: 'Sales (shared) sales@example.com' })).toBeTruthy()
      expect(within(g).getByRole('radio', { name: 'Alerts bot (shared) The service did not say which account this is.' })).toBeTruthy()
      expect(g.textContent).toContain('A shared account is not yours: everyone it is shared with sees what it can see.')
      expect((await row('Tickets')).textContent).toContain('Not connected')
      expect(within(await row('Tickets')).getByRole('button', { name: 'Connect Tickets' })).toBeTruthy()
    })

    it('uses the shared account the person chooses', async () => {
      const m = api({
        'GET /api/connectors': { body: { items: [{ ...chat, shared: [sales], using: '' }] } },
        'PUT /api/connectors/c-1/use': { body: { connector: { ...chat, shared: [sales], using: 's-1' } } },
      })
      renderApp('/settings/connections')
      const g = await choice('Team chat')
      await userEvent.click(within(g).getByRole('radio', { name: /^Sales/ }))
      await vi.waitFor(() => expect(m.count('PUT', '/api/connectors/c-1/use')).toBe(1))
      expect(m.calls.find((c) => c.method === 'PUT')?.body).toEqual({ shared: 's-1' })
      await vi.waitFor(() => expect((within(g).getByRole('radio', { name: /^Sales/ }) as HTMLInputElement).checked).toBe(true))
    })

    it('says when the chosen one needs an admin, or is gone', async () => {
      api({
        'GET /api/connectors': {
          body: { items: [{ ...tickets, shared: [{ ...sales, state: 'needs_reconnect' }], using: 's-1' }, { ...chat, shared: [], using: 's-9' }] },
        },
      })
      renderApp('/settings/connections')
      expect((await choice('Tickets')).textContent).toContain('An admin must connect it again.')
      const gone = await choice('Team chat')
      expect(gone.textContent).toContain('The shared account you chose is no longer open to you')
      expect(within(gone).queryAllByRole('radio', { checked: true })).toHaveLength(0)
    })

    it('shows no choice without a shared account', async () => {
      api()
      renderApp('/settings/connections')
      expect(within(await row('Team chat')).queryByRole('radiogroup')).toBeNull()
    })
  })
})
