import { screen, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { mockApi, renderApp, type Call } from '../../../test/api'
import { adminMe, me } from '../../../test/fixtures'

afterEach(() => {
  vi.unstubAllGlobals()
})

const PREFIX = 'https://tapas.example.org/settings/connections/callback/'

const chat = {
  id: 'c-1',
  rev: 'r-1',
  catalogId: 'chat',
  slug: 'chat',
  name: 'Team chat',
  url: 'https://mcp.example.org/chat',
  enabled: true,
  oauth: { clientId: 'client-1', secretStored: true, registration: 'static', authorizeUrl: '', tokenUrl: '', revokeUrl: '' },
  scopes: ['channels:read', 'chat:write'],
  allowedGroups: ['sales'],
  toolModes: { list_channels: 'read' },
  tools: [
    { name: 'list_channels', description: 'List channels', readOnlyHint: true },
    { name: 'post_message', description: 'Post a message', readOnlyHint: false },
  ],
  redirectUri: PREFIX + 'chat',
  updatedAt: '2026-11-20T10:00:00Z',
}

const wiki = {
  ...chat,
  id: 'c-2',
  rev: 'r-7',
  catalogId: '',
  slug: 'wiki',
  name: 'Wiki',
  url: 'https://wiki.example.org/mcp',
  enabled: false,
  oauth: { clientId: '', secretStored: false, registration: '', authorizeUrl: '', tokenUrl: '', revokeUrl: '' },
  scopes: [],
  allowedGroups: [],
  toolModes: {},
  tools: [],
}

const catalog = {
  redirectUriPrefix: PREFIX,
  items: [
    {
      id: 'chat',
      slug: 'chat',
      name: 'Team chat',
      url: 'https://mcp.example.org/chat',
      scopes: ['channels:read'],
      toolModes: { post_message: 'write' },
      oauthEndpoints: 'discovered',
      oauth: {},
      setup: 'Create an OAuth app at the vendor and paste its client id and secret.',
      docs: 'https://docs.example.org/chat-mcp',
    },
    {
      id: 'tickets',
      slug: 'tickets',
      name: 'Tickets',
      url: '',
      scopes: [],
      toolModes: {},
      oauthEndpoints: 'static',
      oauth: { authorizeUrl: 'https://tickets.example.org/oauth/authorize', tokenUrl: 'https://tickets.example.org/oauth/token' },
      setup: 'Fill in your own address.',
      docs: '',
    },
  ],
}

function api(routes: Parameters<typeof mockApi>[0] = {}) {
  return mockApi({
    'GET /api/me': { body: adminMe },
    'GET /api/admin/connectors': { body: { items: [chat, wiki] } },
    'GET /api/admin/connectors/catalog': { body: catalog },
    ...routes,
  })
}

const body = (m: ReturnType<typeof mockApi>, method: string) => m.calls.filter((c) => c.method === method).at(-1)?.body as Record<string, unknown>

describe('Connectors (admin)', () => {
  it('is not there for members', async () => {
    const m = mockApi({ 'GET /api/me': { body: me }, 'GET /api/secrets': { body: { items: [] } } })
    renderApp('/admin/connectors')
    expect(await screen.findByText('This area is for platform admins.')).toBeTruthy()
    expect(screen.queryByRole('link', { name: 'Connectors' })).toBeNull()
    expect(m.count('GET', '/api/admin/connectors')).toBe(0)
  })

  it('lists every connector with whether it is on', async () => {
    api()
    renderApp('/admin/connectors')
    expect((await screen.findByRole('link', { name: 'Connectors' })).getAttribute('aria-current')).toBe('page')
    const list = await screen.findByRole('table', { name: 'Connectors' })
    const rows = within(list).getAllByRole('row').slice(1)
    // Catalogue order first (set up or not), then the custom ones, one per row.
    expect(rows).toHaveLength(3)
    expect(rows[0].textContent).toContain('Team chat')
    expect(within(rows[0]).getByRole('switch', { name: 'Turn on Team chat' }).getAttribute('aria-checked')).toBe('true')
    expect(rows[1].textContent).toContain('Tickets')
    expect(rows[1].textContent).toContain('Not set up')
    expect(within(rows[1]).queryByRole('switch')).toBeNull()
    expect(within(rows[1]).getByRole('button', { name: 'Set up Tickets' })).toBeTruthy()
    expect(rows[2].textContent).toContain('Wiki')
    expect(within(rows[2]).getByRole('switch', { name: 'Turn on Wiki' }).getAttribute('aria-checked')).toBe('false')
  })

  it('shows each catalogue connector with its vendor logo and a custom one with a plug', async () => {
    const github = { ...chat, catalogId: 'github', slug: 'github', name: 'GitHub' }
    api({
      'GET /api/admin/connectors': { body: { items: [github, wiki] } },
      'GET /api/admin/connectors/catalog': { body: { items: [{ ...catalog.items[0], id: 'github', slug: 'github', name: 'GitHub' }] } },
    })
    renderApp('/admin/connectors')
    const rows = within(await screen.findByRole('table', { name: 'Connectors' })).getAllByRole('row').slice(1)
    expect(rows[0].textContent).toContain('GitHub')
    expect(rows[0].querySelector('.mark')).not.toBeNull()
    expect(rows[1].textContent).toContain('Wiki')
    expect(rows[1].querySelector('svg.lucide-plug')).not.toBeNull()
  })

  it('says so when connectors are off on the platform', async () => {
    api({
      'GET /api/admin/connectors': { status: 409, body: { status: 409, title: 'Connectors are off on this platform (connectors.enabled in the platform config).' } },
    })
    renderApp('/admin/connectors')
    expect(await screen.findByText(/Connectors are off on this platform/)).toBeTruthy()
    expect(screen.queryByRole('button', { name: 'Add connector' })).toBeNull()
  })

  it('adds one from the catalogue with the fields it prefills', async () => {
    const m = api({
      'GET /api/admin/connectors': { body: { items: [wiki] } },
      'POST /api/admin/connectors': (c: Call) => ({ status: 201, body: { ...chat, id: 'c-9', ...(c.body as object) } }),
    })
    renderApp('/admin/connectors')
    await userEvent.click(await screen.findByRole('button', { name: 'Set up Team chat' }))
    const form = await screen.findByRole('form', { name: 'Add Team chat' })
    expect(within(form).getByText(/Create an OAuth app at the vendor/)).toBeTruthy()
    expect((within(form).getByLabelText('Address of the MCP server') as HTMLInputElement).value).toBe('https://mcp.example.org/chat')
    expect(within(form).getByText(PREFIX + 'chat')).toBeTruthy()
    await userEvent.type(within(form).getByLabelText('OAuth client id'), 'client-9')
    await userEvent.type(within(form).getByLabelText('OAuth client secret'), 'shh-9')
    await userEvent.type(within(form).getByLabelText('Allowed groups'), 'sales, *')
    await userEvent.click(within(form).getByRole('button', { name: 'Add connector' }))
    await vi.waitFor(() => expect(m.count('POST', '/api/admin/connectors')).toBe(1))
    expect(body(m, 'POST')).toEqual({
      catalogId: 'chat',
      slug: 'chat',
      name: 'Team chat',
      url: 'https://mcp.example.org/chat',
      enabled: true,
      oauth: { clientId: 'client-9', clientSecret: 'shh-9' },
      scopes: ['channels:read'],
      allowedGroups: ['sales', '*'],
      toolModes: { post_message: 'write' },
    })
    expect(await screen.findByRole('table', { name: 'Connectors' })).toBeTruthy()
    expect(document.body.textContent).not.toContain('shh-9')
  })

  it('adds a custom MCP server by its address', async () => {
    const m = api({ 'POST /api/admin/connectors': (c: Call) => ({ status: 201, body: { ...wiki, ...(c.body as object) } }) })
    renderApp('/admin/connectors')
    await userEvent.click(await screen.findByRole('button', { name: 'Add a custom MCP server' }))
    const form = await screen.findByRole('form', { name: 'Add a custom connector' })
    await userEvent.type(within(form).getByLabelText('Name'), 'Docs')
    expect(within(form).getByText(/Shown here once the short name is filled in/)).toBeTruthy()
    await userEvent.type(within(form).getByLabelText('Short name'), 'docs')
    // Each connector has its own redirect address, ending in its short name.
    expect(within(form).getByText(PREFIX + 'docs')).toBeTruthy()
    await userEvent.type(within(form).getByLabelText('Address of the MCP server'), 'https://docs.example.org/mcp')
    await userEvent.click(within(form).getByRole('button', { name: 'Add connector' }))
    await vi.waitFor(() => expect(m.count('POST', '/api/admin/connectors')).toBe(1))
    expect(body(m, 'POST')).toEqual({
      slug: 'docs',
      name: 'Docs',
      url: 'https://docs.example.org/mcp',
      enabled: true,
      oauth: { clientId: '' },
      scopes: [],
      allowedGroups: [],
      toolModes: {},
    })
  })

  it('never shows the stored client secret, and keeps it when the field is left empty', async () => {
    const m = api({ 'PUT /api/admin/connectors/c-1': (c: Call) => ({ body: { ...chat, ...(c.body as object), rev: 'r-2' } }) })
    renderApp('/admin/connectors')
    await userEvent.click(await screen.findByRole('button', { name: 'Edit Team chat' }))
    const form = await screen.findByRole('form', { name: 'Team chat' })
    const secret = within(form).getByLabelText('OAuth client secret') as HTMLInputElement
    expect(secret.value).toBe('')
    expect(secret.type).toBe('password')
    expect(within(form).getByText(/A secret is stored/)).toBeTruthy()
    const name = within(form).getByLabelText('Name')
    await userEvent.clear(name)
    await userEvent.type(name, 'Chat')
    await userEvent.click(within(form).getByRole('button', { name: 'Save' }))
    await vi.waitFor(() => expect(m.count('PUT', '/api/admin/connectors/c-1')).toBe(1))
    const put = body(m, 'PUT')
    expect(put.rev).toBe('r-1')
    expect(put.name).toBe('Chat')
    expect(put.oauth).toEqual({ clientId: 'client-1' })

    await userEvent.click(await screen.findByRole('button', { name: 'Edit Team chat' }))
    const again = await screen.findByRole('form', { name: 'Team chat' })
    await userEvent.type(within(again).getByLabelText('OAuth client secret'), 'new-secret')
    await userEvent.click(within(again).getByRole('button', { name: 'Save' }))
    await vi.waitFor(() => expect(m.count('PUT', '/api/admin/connectors/c-1')).toBe(2))
    expect(body(m, 'PUT').oauth).toEqual({ clientId: 'client-1', clientSecret: 'new-secret' })
  })

  it('saves the mode picked for each tool, and a tool added by name', async () => {
    const m = api({ 'PUT /api/admin/connectors/c-1': (c: Call) => ({ body: { ...chat, ...(c.body as object), rev: 'r-2' } }) })
    renderApp('/admin/connectors')
    await userEvent.click(await screen.findByRole('button', { name: 'Edit Team chat' }))
    const form = await screen.findByRole('form', { name: 'Team chat' })
    const tools = within(form).getByRole('table', { name: 'Tools' })
    expect(within(tools).getByRole('radiogroup', { name: 'list_channels' }).querySelector('[aria-checked="true"]')?.textContent).toBe('Read')
    // Not set yet: counts as a write.
    expect(within(tools).getByRole('radiogroup', { name: 'post_message' }).querySelector('[aria-checked="true"]')?.textContent).toBe('Write')
    await userEvent.click(within(within(tools).getByRole('radiogroup', { name: 'post_message' })).getByRole('radio', { name: 'Off' }))
    await userEvent.type(within(form).getByLabelText('Add a tool by name'), 'delete_channel')
    await userEvent.click(within(form).getByRole('button', { name: 'Add tool' }))
    await userEvent.click(within(within(tools).getByRole('radiogroup', { name: 'delete_channel' })).getByRole('radio', { name: 'Off' }))
    await userEvent.click(within(form).getByRole('button', { name: 'Save' }))
    await vi.waitFor(() => expect(m.count('PUT', '/api/admin/connectors/c-1')).toBe(1))
    expect(body(m, 'PUT').toolModes).toEqual({ list_channels: 'read', post_message: 'off', delete_channel: 'off' })
  })

  it('adds a tool whose name is also an object property, such as constructor', async () => {
    const m = api({ 'PUT /api/admin/connectors/c-2': (c: Call) => ({ body: { ...wiki, ...(c.body as object), rev: 'r-8' } }) })
    renderApp('/admin/connectors')
    await userEvent.click(await screen.findByRole('button', { name: 'Edit Wiki' }))
    const form = await screen.findByRole('form', { name: 'Wiki' })
    await userEvent.type(within(form).getByLabelText('Add a tool by name'), 'constructor')
    await userEvent.click(within(form).getByRole('button', { name: 'Add tool' }))
    expect(within(within(form).getByRole('table', { name: 'Tools' })).getByRole('radiogroup', { name: 'constructor' })).toBeTruthy()
    await userEvent.click(within(form).getByRole('button', { name: 'Save' }))
    await vi.waitFor(() => expect(m.count('PUT', '/api/admin/connectors/c-2')).toBe(1))
    expect(body(m, 'PUT').toolModes).toEqual({ constructor: 'write' })
  })

  it('takes the read hint of a listed tool whose name is also an object property', async () => {
    const odd = { ...wiki, tools: [{ name: 'constructor', description: 'Reads', readOnlyHint: true }] }
    const m = api({
      'GET /api/admin/connectors': { body: { items: [chat, odd] } },
      'PUT /api/admin/connectors/c-2': (c: Call) => ({ body: { ...odd, ...(c.body as object), rev: 'r-8' } }),
    })
    renderApp('/admin/connectors')
    await userEvent.click(await screen.findByRole('button', { name: 'Edit Wiki' }))
    const form = await screen.findByRole('form', { name: 'Wiki' })
    const tools = within(form).getByRole('table', { name: 'Tools' })
    expect(within(tools).getByRole('radiogroup', { name: 'constructor' }).querySelector('[aria-checked="true"]')?.textContent).toBe('Read')
    await userEvent.click(within(form).getByRole('button', { name: 'Save' }))
    await vi.waitFor(() => expect(m.count('PUT', '/api/admin/connectors/c-2')).toBe(1))
    expect(body(m, 'PUT').toolModes).toEqual({ constructor: 'read' })
  })

  it('says the tool list is empty until Tapas reads it from the server', async () => {
    api()
    renderApp('/admin/connectors')
    await userEvent.click(await screen.findByRole('button', { name: 'Edit Wiki' }))
    const form = await screen.findByRole('form', { name: 'Wiki' })
    expect(within(form).getByText(/No tools are known yet/)).toBeTruthy()
    expect(within(form).queryByRole('table', { name: 'Tools' })).toBeNull()
  })

  it('turns a connector on from the list', async () => {
    const m = api({ 'PUT /api/admin/connectors/c-2': (c: Call) => ({ body: { ...wiki, ...(c.body as object), rev: 'r-8' } }) })
    renderApp('/admin/connectors')
    await userEvent.click(await screen.findByRole('switch', { name: 'Turn on Wiki' }))
    await vi.waitFor(() => expect(m.count('PUT', '/api/admin/connectors/c-2')).toBe(1))
    expect(body(m, 'PUT')).toEqual({
      slug: 'wiki',
      name: 'Wiki',
      url: 'https://wiki.example.org/mcp',
      enabled: true,
      oauth: { clientId: '' },
      scopes: [],
      allowedGroups: [],
      toolModes: {},
      rev: 'r-7',
    })
  })

  it('opens the form instead of turning on a connector whose sign-in server moved', async () => {
    const moved = { ...chat, enabled: false, oauth: { ...chat.oauth, issuer: 'https://login.example.org', serverMoved: true } }
    const m = api({ 'GET /api/admin/connectors': { body: { items: [moved, wiki] } } })
    renderApp('/admin/connectors')
    await userEvent.click(await screen.findByRole('switch', { name: 'Turn on Team chat' }))
    const form = await screen.findByRole('form', { name: 'Team chat' })
    expect(within(form).getByText(/Saving it turned on trusts the new sign-in server/)).toBeTruthy()
    expect(m.count('PUT', '/api/admin/connectors/c-1')).toBe(0)
  })

  it('opens the form in a dialog over the list, and Cancel closes it', async () => {
    api()
    renderApp('/admin/connectors')
    await userEvent.click(await screen.findByRole('button', { name: 'Set up Tickets' }))
    const dialog = await screen.findByRole('dialog', { name: 'Add Tickets' })
    expect(within(dialog).getByRole('form', { name: 'Add Tickets' })).toBeTruthy()
    await userEvent.click(within(dialog).getByRole('button', { name: 'Cancel' }))
    await vi.waitFor(() => expect(screen.queryByRole('dialog', { name: 'Add Tickets' })).toBeNull())
    expect(screen.getByRole('table', { name: 'Connectors' })).toBeTruthy()
  })

  it('removes a connector after asking in the dialog, where Escape answers the question first', async () => {
    const m = api({ 'DELETE /api/admin/connectors/c-2': { status: 204 } })
    renderApp('/admin/connectors')
    await userEvent.click(await screen.findByRole('button', { name: 'Edit Wiki' }))
    const dialog = await screen.findByRole('dialog', { name: 'Wiki' })
    await userEvent.click(within(dialog).getByRole('button', { name: 'Remove connector' }))
    expect(within(dialog).getByRole('alertdialog', { name: 'Remove Wiki?' })).toBeTruthy()
    await userEvent.keyboard('{Escape}')
    expect(within(dialog).queryByRole('alertdialog')).toBeNull()
    expect(screen.getByRole('dialog', { name: 'Wiki' })).toBeTruthy()
    await userEvent.click(within(dialog).getByRole('button', { name: 'Remove connector' }))
    const ask = within(dialog).getByRole('alertdialog', { name: 'Remove Wiki?' })
    expect(m.count('DELETE', '/api/admin/connectors/c-2')).toBe(0)
    await userEvent.click(within(ask).getByRole('button', { name: 'Remove' }))
    await vi.waitFor(() => expect(m.count('DELETE', '/api/admin/connectors/c-2')).toBe(1))
    await vi.waitFor(() => expect(screen.queryByRole('dialog', { name: 'Wiki' })).toBeNull())
  })

  it('asks for the client secret again when the client id or the address changes, as the server requires', async () => {
    api({})
    renderApp('/admin/connectors')
    await userEvent.click(await screen.findByRole('button', { name: 'Edit Team chat' }))
    const form = await screen.findByRole('form', { name: 'Team chat' })
    const secret = within(form).getByLabelText('OAuth client secret') as HTMLInputElement
    expect(secret.required).toBe(false)
    const id = within(form).getByLabelText('OAuth client id')
    await userEvent.type(id, '-new')
    expect(within(form).queryByText(/Leave this empty to keep it/)).toBeNull()
    expect(within(form).getByText(/Paste the client secret again/)).toBeTruthy()
    expect(secret.required).toBe(true)
    // Back to the stored client: the stored secret is kept again.
    await userEvent.clear(id)
    await userEvent.type(id, 'client-1')
    expect(within(form).getByText(/Leave this empty to keep it/)).toBeTruthy()
    expect(secret.required).toBe(false)
    // Emptying the client id drops the secret, so none is needed.
    await userEvent.clear(id)
    expect(secret.required).toBe(false)
    await userEvent.type(id, 'client-1')
    const url = within(form).getByLabelText('Address of the MCP server')
    await userEvent.type(url, '/v2')
    expect(within(form).getByText(/Paste the client secret again/)).toBeTruthy()
    expect(secret.required).toBe(true)
  })

  it('says an emptied client id removes the stored secret', async () => {
    api({})
    renderApp('/admin/connectors')
    await userEvent.click(await screen.findByRole('button', { name: 'Edit Team chat' }))
    const form = await screen.findByRole('form', { name: 'Team chat' })
    await userEvent.clear(within(form).getByLabelText('OAuth client id'))
    expect(within(form).queryByText(/Leave this empty to keep it/)).toBeNull()
    expect(within(form).getByText(/stored secret is removed/)).toBeTruthy()
  })

  it('does not ask for the secret of a client Tapas registered itself when the address changes', async () => {
    const dyn = { ...chat, oauth: { ...chat.oauth, registration: 'dynamic' } }
    api({ 'GET /api/admin/connectors': { body: { items: [dyn, wiki] } } })
    renderApp('/admin/connectors')
    await userEvent.click(await screen.findByRole('button', { name: 'Edit Team chat' }))
    const form = await screen.findByRole('form', { name: 'Team chat' })
    const secret = within(form).getByLabelText('OAuth client secret') as HTMLInputElement
    await userEvent.type(within(form).getByLabelText('Address of the MCP server'), '/v2')
    expect(secret.required).toBe(false)
    expect(within(form).queryByText(/Paste the client secret again/)).toBeNull()
  })

  it('says when the vendor rejected the OAuth client at a sign-in', async () => {
    const rejected = { ...chat, oauth: { ...chat.oauth, clientStatus: 'rejected' } }
    api({ 'GET /api/admin/connectors': { body: { items: [rejected, wiki] } } })
    renderApp('/admin/connectors')
    const list = await screen.findByRole('table', { name: 'Connectors' })
    expect(within(list).getAllByRole('row')[1].textContent).toContain('OAuth client rejected by the vendor')
    await userEvent.click(screen.getByRole('button', { name: 'Edit Team chat' }))
    const form = await screen.findByRole('form', { name: 'Team chat' })
    expect(within(form).getByText(/The vendor rejected this client id and secret at a sign-in/)).toBeTruthy()
  })

  it('says the client could not be checked only when the server says this save checked it', async () => {
    // The first save sends a new secret but the server asked nothing (no
    // checker); the second only renames but the server asked the vendor.
    const answer = (clientChecked: boolean) => (c: Call) => ({
      body: { ...chat, ...(c.body as object), rev: 'r-2', oauth: { ...chat.oauth, clientStatus: 'unverified' }, clientChecked },
    })
    const m = api({ 'PUT /api/admin/connectors/c-1': [answer(false), answer(true)] })
    renderApp('/admin/connectors')
    await userEvent.click(await screen.findByRole('button', { name: 'Edit Team chat' }))
    let form = await screen.findByRole('form', { name: 'Team chat' })
    await userEvent.type(within(form).getByLabelText('OAuth client secret'), 'secret-2')
    await userEvent.click(within(form).getByRole('button', { name: 'Save' }))
    await vi.waitFor(() => expect(m.count('PUT', '/api/admin/connectors/c-1')).toBe(1))
    await vi.waitFor(() => expect(screen.queryByRole('form', { name: 'Team chat' })).toBeNull())
    expect(screen.queryByText(/could not be asked/)).toBeNull()

    await userEvent.click(await screen.findByRole('button', { name: 'Edit Team chat' }))
    form = await screen.findByRole('form', { name: 'Team chat' })
    await userEvent.type(within(form).getByLabelText('Name'), ' 2')
    await userEvent.click(within(form).getByRole('button', { name: 'Save' }))
    await vi.waitFor(() => expect(m.count('PUT', '/api/admin/connectors/c-1')).toBe(2))
    expect((await screen.findByRole('status', { name: /could not be asked/ })).textContent).toContain('Saved')
  })

  it('says a public client saved on after its sign-in server moved could not be checked', async () => {
    const moved = { ...chat, oauth: { ...chat.oauth, secretStored: false, issuer: 'https://idp.example.org', serverMoved: true } }
    api({
      'GET /api/admin/connectors': { body: { items: [moved, wiki] } },
      'PUT /api/admin/connectors/c-1': (c: Call) => ({
        body: { ...moved, ...(c.body as object), rev: 'r-2', oauth: { ...chat.oauth, secretStored: false, clientStatus: 'unverified' }, clientChecked: true },
      }),
    })
    renderApp('/admin/connectors')
    await userEvent.click(await screen.findByRole('button', { name: 'Edit Team chat' }))
    const form = await screen.findByRole('form', { name: 'Team chat' })
    await userEvent.click(within(form).getByRole('button', { name: 'Save' }))
    expect(await screen.findByRole('status', { name: /could not be asked/ })).toBeTruthy()
  })

  it('shows a refused save at the top of the form as well as under the field', async () => {
    const msg = 'The address, the OAuth endpoints, the client or the server\'s authorization server changed, so paste the client secret again.'
    api({
      'PUT /api/admin/connectors/c-1': {
        status: 422,
        body: { title: 'Invalid', status: 422, errors: [{ location: 'body.oauth.clientSecret', message: msg }] },
      },
    })
    renderApp('/admin/connectors')
    await userEvent.click(await screen.findByRole('button', { name: 'Edit Team chat' }))
    const form = await screen.findByRole('form', { name: 'Team chat' })
    await userEvent.type(within(form).getByLabelText('OAuth client id'), '-new')
    await userEvent.click(within(form).getByRole('button', { name: 'Save' }))
    const alert = await within(form).findByRole('alert')
    expect(alert.textContent).toContain('Not saved')
    expect(alert.textContent).toContain(msg)
    expect(within(form).getAllByText(msg)).toHaveLength(2)
  })

  it('says someone else saved first, and reloads the connector', async () => {
    const changed = { ...chat, rev: 'r-2', name: 'Chat by bob' }
    const m = api({
      'GET /api/admin/connectors': [{ body: { items: [chat, wiki] } }, { body: { items: [changed, wiki] } }],
      'PUT /api/admin/connectors/c-1': {
        status: 409,
        body: { status: 409, title: 'Someone else saved this connector in the meantime. Reload it and make your change again.' },
      },
    })
    renderApp('/admin/connectors')
    await userEvent.click(await screen.findByRole('button', { name: 'Edit Team chat' }))
    const form = await screen.findByRole('form', { name: 'Team chat' })
    await userEvent.click(within(form).getByRole('button', { name: 'Save' }))
    expect(await screen.findByText(/Someone else saved this connector/)).toBeTruthy()
    const fresh = await screen.findByRole('form', { name: 'Chat by bob' })
    expect((within(fresh).getByLabelText('Name') as HTMLInputElement).value).toBe('Chat by bob')
    expect(screen.getByText(/Someone else saved this connector/)).toBeTruthy()
    await userEvent.click(within(fresh).getByRole('button', { name: 'Save' }))
    await vi.waitFor(() => expect(m.count('PUT', '/api/admin/connectors/c-1')).toBe(2))
    expect(body(m, 'PUT').rev).toBe('r-2')
  })

  it('says how many people connected each connector', async () => {
    api({ 'GET /api/admin/connectors': { body: { items: [{ ...chat, connections: 3 }, wiki] } } })
    renderApp('/admin/connectors')
    const rows = within(await screen.findByRole('table', { name: 'Connectors' })).getAllByRole('row').slice(1)
    expect(rows[0].textContent).toContain('3 people connected')
  })

  it('says where sign-ins go, and warns when the server now names another sign-in server', async () => {
    const moved = { ...chat, connections: 2, oauth: { ...chat.oauth, issuer: 'https://login.example.org', serverMoved: true } }
    api({ 'GET /api/admin/connectors': { body: { items: [moved, wiki] } } })
    renderApp('/admin/connectors')
    const rows = within(await screen.findByRole('table', { name: 'Connectors' })).getAllByRole('row').slice(1)
    expect(rows[0].textContent).toContain('Its server now sends sign-ins to another server')
    await userEvent.click(within(rows[0]).getByRole('button', { name: 'Edit Team chat' }))
    expect(await screen.findByText(/Sign-ins go to https:\/\/login\.example\.org/)).toBeTruthy()
    expect(screen.getByText(/Saving it turned on trusts the new sign-in server/)).toBeTruthy()
  })

  it('refreshes the tool list from the server, keeping what was typed, and saves at the new rev', async () => {
    const refreshed = {
      ...chat,
      rev: 'r-5',
      tools: [...chat.tools, { name: 'archive_channel', description: 'Archive a channel', readOnlyHint: false }],
    }
    const m = api({
      'POST /api/admin/connectors/c-1/tools/refresh': { body: refreshed },
      'PUT /api/admin/connectors/c-1': (c: Call) => ({ body: { ...refreshed, ...(c.body as object), rev: 'r-6' } }),
    })
    renderApp('/admin/connectors')
    await userEvent.click(await screen.findByRole('button', { name: 'Edit Team chat' }))
    const form = await screen.findByRole('form', { name: 'Team chat' })
    const name = within(form).getByLabelText('Name')
    await userEvent.clear(name)
    await userEvent.type(name, 'Chat')
    await userEvent.click(within(form).getByRole('button', { name: 'Refresh tools' }))
    await vi.waitFor(() => expect(m.count('POST', '/api/admin/connectors/c-1/tools/refresh')).toBe(1))
    const again = await screen.findByRole('form', { name: 'Team chat' })
    const tools = within(again).getByRole('table', { name: 'Tools' })
    expect(await within(tools).findByText('archive_channel')).toBeTruthy()
    expect((within(again).getByLabelText('Name') as HTMLInputElement).value).toBe('Chat')
    await userEvent.click(within(again).getByRole('button', { name: 'Save' }))
    await vi.waitFor(() => expect(m.count('PUT', '/api/admin/connectors/c-1')).toBe(1))
    expect(body(m, 'PUT').rev).toBe('r-5')
    expect(body(m, 'PUT').toolModes).toEqual({ list_channels: 'read', post_message: 'write', archive_channel: 'write' })
  })

  it('says why the tools could not be refreshed', async () => {
    api({
      'POST /api/admin/connectors/c-1/tools/refresh': {
        status: 409,
        body: { status: 409, title: 'You have not connected Team chat yet. Connect it under Connected accounts first.' },
      },
    })
    renderApp('/admin/connectors')
    await userEvent.click(await screen.findByRole('button', { name: 'Edit Team chat' }))
    const form = await screen.findByRole('form', { name: 'Team chat' })
    await userEvent.click(within(form).getByRole('button', { name: 'Refresh tools' }))
    expect(await within(form).findByText(/You have not connected Team chat yet/)).toBeTruthy()
  })

  describe('shared accounts', () => {
    const sales = {
      id: 's-1', rev: 'r-1', name: 'Sales', account: 'sales@example.com', confirmed: false, credential: 'oauth', groups: ['team'],
      connectedBy: 'bob', connectedAt: '2026-12-01T10:00:00Z', state: 'connected',
    }
    const bot = { ...sales, id: 's-2', name: 'Alerts bot', account: '', confirmed: true, credential: 'key', header: 'X-Api-Key', groups: ['*'] }
    const withShared = (...shared: object[]) => ({ ...chat, shared })
    const list = (...shared: object[]) => ({ body: { items: [withShared(...shared), wiki] } })
    const at = '/api/admin/connectors/c-1/shared'

    const sharedGroup = async () => {
      await userEvent.click(await screen.findByRole('button', { name: 'Edit Team chat' }))
      const form = await screen.findByRole('form', { name: 'Team chat' })
      return within(form).getByRole('group', { name: 'Shared accounts' })
    }

    it('says in the list which accounts are shared, with whom, and which wait', async () => {
      api({ 'GET /api/admin/connectors': list(sales, bot) })
      renderApp('/admin/connectors')
      const rows = within(await screen.findByRole('table', { name: 'Connectors' })).getAllByRole('row').slice(1)
      expect(rows[0].textContent).toContain('Shared account Sales waits for you to confirm it')
      expect(rows[0].textContent).toContain('Shared account Alerts bot for everyone allowed')
      expect(rows[1].textContent).not.toContain('Shared account')
    })

    it('shows which account it is, and shares it only once the admin confirms', async () => {
      const m = api({
        'GET /api/admin/connectors': [list(sales), list({ ...sales, confirmed: true })],
        [`POST ${at}/s-1/confirm`]: { body: withShared({ ...sales, confirmed: true }) },
      })
      renderApp('/admin/connectors')
      const item = within(await sharedGroup()).getByRole('listitem', { name: 'Sales' })
      expect(item.textContent).toContain('sales@example.com')
      expect(item.textContent).toContain('Nobody can use it until you confirm')
      await userEvent.click(within(item).getByRole('button', { name: 'Confirm Sales' }))
      const ask = within(item).getByRole('alertdialog', { name: 'Share Sales?' })
      expect(ask.textContent).toContain('People it is shared with (team) can read and do all that sales@example.com can.')
      expect(m.count('POST', `${at}/s-1/confirm`)).toBe(0)
      await userEvent.click(within(ask).getByRole('button', { name: 'Confirm' }))
      await vi.waitFor(() => expect(m.count('POST', `${at}/s-1/confirm`)).toBe(1))
      expect(body(m, 'POST')).toEqual({ rev: 'r-1' })
      await vi.waitFor(() => expect(within(item).queryByRole('button', { name: 'Confirm Sales' })).toBeNull())
    })

    it('says plainly when the service gave no name', async () => {
      api({ 'GET /api/admin/connectors': list({ ...bot, confirmed: false }) })
      renderApp('/admin/connectors')
      const item = within(await sharedGroup()).getByRole('listitem', { name: 'Alerts bot' })
      expect(item.textContent).toContain('The service did not say which account this is.')
      await userEvent.click(within(item).getByRole('button', { name: 'Confirm Alerts bot' }))
      expect(within(item).getByRole('alertdialog').textContent).toContain('Check where it came from first.')
    })

    it('adds one by its key, sent in the header named, and never shows it again', async () => {
      const m = api({ 'GET /api/admin/connectors': [list(), list(bot)], [`POST ${at}`]: { body: withShared(bot) } })
      renderApp('/admin/connectors')
      const g = await sharedGroup()
      await userEvent.click(within(g).getByRole('button', { name: 'Add shared account' }))
      await userEvent.type(within(g).getByLabelText('What people see it as'), 'Alerts bot')
      await userEvent.type(within(g).getByLabelText('Groups that may use it'), 'team, ops')
      await userEvent.type(within(g).getByLabelText('Key'), 'k-1')
      await userEvent.type(within(g).getByLabelText('Header'), 'X-Api-Key')
      await userEvent.click(within(g).getByRole('button', { name: 'Add key' }))
      await vi.waitFor(() => expect(m.count('POST', at)).toBe(1))
      expect(body(m, 'POST')).toEqual({ name: 'Alerts bot', groups: ['team', 'ops'], key: 'k-1', header: 'X-Api-Key' })
      expect((await within(g).findByRole('listitem', { name: 'Alerts bot' })).textContent).toContain('A key, sent in X-Api-Key. Added by bob on 1 Dec')
      expect(within(g).queryByLabelText('Key')).toBeNull()
    })

    it('shows why one was refused', async () => {
      const refused = 'Name a header of up to 64 letters, digits and dashes.'
      api({ [`POST ${at}`]: { status: 422, body: { status: 422, title: 'Unprocessable Entity', errors: [{ location: 'body.header', message: refused }] } } })
      renderApp('/admin/connectors')
      const g = await sharedGroup()
      await userEvent.click(within(g).getByRole('button', { name: 'Add shared account' }))
      await userEvent.type(within(g).getByLabelText('What people see it as'), 'Bot')
      await userEvent.type(within(g).getByLabelText('Key'), 'k-1')
      await userEvent.type(within(g).getByLabelText('Header'), 'Host')
      await userEvent.click(within(g).getByRole('button', { name: 'Add key' }))
      expect(await within(g).findByText(refused)).toBeTruthy()
    })

    it('signs in to a new one, or again to the same one, with the sign-in people use', async () => {
      const assign = vi.fn()
      vi.stubGlobal('location', { ...window.location, origin: window.location.origin, assign })
      const signIn = 'https://chat.example.org/oauth/authorize?state=s-1'
      const m = api({ 'GET /api/admin/connectors': list(sales), [`POST ${at}/connect`]: { body: { authorizeUrl: signIn } } })
      renderApp('/admin/connectors')
      const g = await sharedGroup()
      await userEvent.click(within(g).getByRole('button', { name: 'Connect again Sales' }))
      await vi.waitFor(() => expect(assign).toHaveBeenCalledWith(signIn))
      await userEvent.click(within(g).getByRole('button', { name: 'Add shared account' }))
      const add = within(g).getByRole('group', { name: 'Add a shared account' })
      await userEvent.type(within(add).getByLabelText('What people see it as'), 'Support')
      await userEvent.type(within(add).getByLabelText('Groups that may use it'), 'team')
      await userEvent.click(within(add).getByRole('button', { name: 'Sign in to the account' }))
      await vi.waitFor(() => expect(assign).toHaveBeenCalledTimes(2))
      expect(m.calls.filter((c) => c.method === 'POST').map((c) => c.body)).toEqual([{ connection: 's-1' }, { name: 'Support', groups: ['team'] }])
    })

    it('changes the groups, and takes a new key only as the same account', async () => {
      const m = api({ 'GET /api/admin/connectors': list(bot), [`PUT ${at}/s-2`]: { body: withShared(bot) }, [`PUT ${at}/s-2/key`]: { body: withShared(bot) } })
      renderApp('/admin/connectors')
      const item = within(await sharedGroup()).getByRole('listitem', { name: 'Alerts bot' })
      const groups = within(item).getByLabelText('Groups that may use it')
      await userEvent.clear(groups)
      await userEvent.type(groups, 'team, ops')
      await userEvent.click(within(item).getByRole('button', { name: 'Save groups of Alerts bot' }))
      await vi.waitFor(() => expect(m.count('PUT', `${at}/s-2`)).toBe(1))
      await userEvent.click(within(item).getByRole('button', { name: 'New key for Alerts bot' }))
      const ask = within(item).getByRole('alertdialog')
      expect(ask.textContent).toContain('For another account, add a new shared account.')
      expect(ask.textContent).toContain('Nobody can use it until you confirm the account again.')
      await userEvent.type(within(ask).getByLabelText('New key'), 'k-2')
      await userEvent.click(within(ask).getByRole('button', { name: 'It is the same account' }))
      await vi.waitFor(() => expect(m.count('PUT', `${at}/s-2/key`)).toBe(1))
      expect(m.calls.filter((c) => c.method === 'PUT').map((c) => c.body)).toEqual([{ groups: ['team', 'ops'] }, { key: 'k-2', sameAccount: true }])
    })

    it('removes one only after asking', async () => {
      const m = api({ 'GET /api/admin/connectors': [list(sales), list()], [`DELETE ${at}/s-1`]: { body: { revoke: 'failed' } } })
      renderApp('/admin/connectors')
      const g = await sharedGroup()
      await userEvent.click(within(g).getByRole('button', { name: 'Remove Sales' }))
      const ask = within(g).getByRole('alertdialog', { name: 'Remove Sales?' })
      expect(m.count('DELETE', `${at}/s-1`)).toBe(0)
      await userEvent.click(within(ask).getByRole('button', { name: 'Remove' }))
      await vi.waitFor(() => expect(m.count('DELETE', `${at}/s-1`)).toBe(1))
      await vi.waitFor(() => expect(within(g).queryByRole('listitem', { name: 'Sales' })).toBeNull())
      expect(within(g).getByRole('status').textContent).toContain('did not confirm that the access ended')
    })
  })
})
