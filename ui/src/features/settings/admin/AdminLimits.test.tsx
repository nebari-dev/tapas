import { screen, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { mockApi, renderApp, type Reply } from '../../../test/api'
import { adminMe, me } from '../../../test/fixtures'

afterEach(() => {
  vi.unstubAllGlobals()
})

const personMode = { enabled: true, identity: 'person', overridden: false, provider: 'openai', baseURL: '', model: 'gpt-4o', keyStored: false, keyFrom: 'none', config: { provider: 'openai', baseURL: '', model: 'gpt-4o', key: false } }

const limits = {
  default: { limit: '10' },
  groups: [
    { group: '/org/team-a', limit: '25.50' },
    { group: 'researchers', limit: null },
  ],
  people: [{ subject: 'sub-alice', username: 'alice', limit: '0' }],
}

const SHARED_INTRO = 'The model every AI feature uses, and what coding agents may do without asking.'
const PERSON_INTRO = 'The model every AI feature uses, what coding agents may do without asking, and what each person may spend.'

const REFUSED = { status: 403, body: { status: 403, title: 'Forbidden', detail: 'Only members of llm-usage-admins may manage limits.' } }

function api(routes: Record<string, Reply | Reply[]> = {}) {
  return mockApi({
    'GET /api/me': { body: adminMe },
    'GET /api/admin/ai': { body: personMode },
    'GET /api/admin/ai/limits': { body: limits },
    ...routes,
  })
}

/** The default's row: who it covers, the amount and its buttons. */
const defaultRow = () => within(screen.getByRole('list', { name: 'Default limit' }))
const ready = () => screen.findByRole('list', { name: 'Default limit' })
/** The Limits section of Settings > AI, which also holds the model form and the agent settings. */
const section = () => within(screen.getByRole('region', { name: 'Limits' }))
/** Open the default's dialog and answer its contents. */
async function openDefault(name = 'Change the default limit') {
  await userEvent.click(await screen.findByRole('button', { name }))
  return within(await screen.findByRole('dialog', { name }))
}

describe('Admin limits', () => {
  it('lists the default, group and personal limits', async () => {
    api()
    renderApp('/settings/ai')
    await ready()
    expect(defaultRow().getByText('$10.00')).toBeTruthy()
    // Only the limit shows: the field is in a dialog.
    expect(section().queryByRole('textbox')).toBeNull()
    const groups = within(screen.getByRole('list', { name: 'Group limits' })).getAllByRole('listitem')
    expect(groups.map((g) => g.textContent)).toEqual([expect.stringContaining('/org/team-a$25.50'), expect.stringContaining('researchersNo limit')])
    const people = within(screen.getByRole('list', { name: 'Personal limits' })).getAllByRole('listitem')
    expect(people).toHaveLength(1)
    // A limit of 0 is a limit: the person gets nothing.
    expect(people[0].textContent).toContain('alicesub-alice$0.00')
  })

  it('says so when nothing is set', async () => {
    api({ 'GET /api/admin/ai/limits': { body: {} } })
    renderApp('/settings/ai')
    await ready()
    expect(defaultRow().getByText('Not set: no limit')).toBeTruthy()
    expect(screen.getByText('No group has a limit.')).toBeTruthy()
    expect(screen.getByText('No one has a personal limit.')).toBeTruthy()
    expect(screen.queryByRole('button', { name: 'Remove the default limit' })).toBeNull()
    expect(screen.getByRole('button', { name: 'Set a default limit' })).toBeTruthy()
  })

  it('changes the default in a dialog, and removes it', async () => {
    const m = api({ 'PUT /api/admin/ai/limits/default': { body: { limit: '15' } }, 'DELETE /api/admin/ai/limits/default': { status: 204 } })
    renderApp('/settings/ai')
    const f = await openDefault()
    const amount = f.getByLabelText('Limit')
    expect((amount as HTMLInputElement).value).toBe('10')
    await userEvent.clear(amount)
    await userEvent.type(amount, '15')
    await userEvent.click(f.getByRole('button', { name: 'Save' }))
    await vi.waitFor(() => expect(m.count('GET', '/api/admin/ai/limits')).toBe(2))
    expect(m.calls.find((c) => c.method === 'PUT')?.body).toEqual({ limit: '15' })
    await vi.waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
    await userEvent.click(screen.getByRole('button', { name: 'Remove the default limit' }))
    // Removing asks first: nothing is sent until it is confirmed.
    const ask = within(await screen.findByRole('alertdialog', { name: 'Remove the default limit?' }))
    expect(m.count('DELETE', '/api/admin/ai/limits/default')).toBe(0)
    await userEvent.click(ask.getByRole('button', { name: 'Remove' }))
    await vi.waitFor(() => expect(m.count('DELETE', '/api/admin/ai/limits/default')).toBe(1))
    await vi.waitFor(() => expect(screen.queryByRole('alertdialog')).toBeNull())
  })

  it('removes nothing when the question is canceled', async () => {
    const m = api()
    renderApp('/settings/ai')
    await userEvent.click(await screen.findByRole('button', { name: 'Remove the limit of alice' }))
    const ask = within(await screen.findByRole('alertdialog', { name: 'Remove the limit of alice?' }))
    await userEvent.click(ask.getByRole('button', { name: 'Cancel' }))
    expect(screen.queryByRole('alertdialog')).toBeNull()
    expect(m.calls.filter((c) => c.method === 'DELETE')).toHaveLength(0)
  })

  it("shows the pack's words in the question when a removal fails, and turns read-only on a 403", async () => {
    api({ 'DELETE /api/admin/ai/limits/groups': [{ status: 502, body: { status: 502, title: 'The model gateway did not answer.' } }, REFUSED] })
    renderApp('/settings/ai')
    await userEvent.click(await screen.findByRole('button', { name: 'Remove the limit of researchers' }))
    const ask = within(await screen.findByRole('alertdialog'))
    await userEvent.click(ask.getByRole('button', { name: 'Remove' }))
    expect(await ask.findByText('The model gateway did not answer.')).toBeTruthy()
    await userEvent.click(ask.getByRole('button', { name: 'Remove' }))
    expect(await screen.findByText('Only members of llm-usage-admins may manage limits.')).toBeTruthy()
    expect(screen.queryByRole('alertdialog')).toBeNull()
    expect(screen.queryByRole('button', { name: /^Remove/ })).toBeNull()
  })

  it('sets a default where there is none', async () => {
    const m = api({ 'GET /api/admin/ai/limits': { body: {} }, 'PUT /api/admin/ai/limits/default': { body: { limit: '20' } } })
    renderApp('/settings/ai')
    const f = await openDefault('Set a default limit')
    await userEvent.type(f.getByLabelText('Limit'), '20')
    await userEvent.click(f.getByRole('button', { name: 'Save' }))
    await vi.waitFor(() => expect(m.count('PUT', '/api/admin/ai/limits/default')).toBe(1))
    expect(m.calls.find((c) => c.method === 'PUT')?.body).toEqual({ limit: '20' })
  })

  it('adds a group limit in a dialog, and "no limit" as null', async () => {
    const m = api({ 'PUT /api/admin/ai/limits/groups': { body: {} } })
    renderApp('/settings/ai')
    await ready()
    // The form is not on the page until asked for.
    expect(screen.queryByRole('form', { name: 'Limit for a group' })).toBeNull()
    await userEvent.click(screen.getByRole('button', { name: 'Add a group limit' }))
    let f = within(await screen.findByRole('dialog', { name: 'Add a group limit' }))
    await userEvent.type(f.getByLabelText('Group'), '/org/team-b')
    await userEvent.type(f.getByLabelText('Limit'), '40.25')
    await userEvent.click(f.getByRole('button', { name: 'Save' }))
    await vi.waitFor(() => expect(m.count('PUT', '/api/admin/ai/limits/groups')).toBe(1))
    // Saved: the dialog closes and the list is read again.
    await vi.waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
    await vi.waitFor(() => expect(m.count('GET', '/api/admin/ai/limits')).toBe(2))
    await userEvent.click(screen.getByRole('button', { name: 'Add a group limit' }))
    f = within(await screen.findByRole('dialog', { name: 'Add a group limit' }))
    expect((f.getByLabelText('Group') as HTMLInputElement).value).toBe('')
    await userEvent.type(f.getByLabelText('Group'), 'everyone')
    await userEvent.click(f.getByRole('button', { name: 'Save' }))
    await vi.waitFor(() => expect(m.count('PUT', '/api/admin/ai/limits/groups')).toBe(2))
    expect(m.calls.filter((c) => c.method === 'PUT').map((c) => c.body)).toEqual([
      { group: '/org/team-b', limit: '40.25' },
      { group: 'everyone', limit: null },
    ])
  })

  it('closes the dialog on Cancel without saving', async () => {
    const m = api()
    renderApp('/settings/ai')
    await userEvent.click(await screen.findByRole('button', { name: 'Add a personal limit' }))
    const f = within(await screen.findByRole('dialog', { name: 'Add a personal limit' }))
    await userEvent.type(f.getByLabelText('Subject'), 'sub-carol')
    await userEvent.click(f.getByRole('button', { name: 'Cancel' }))
    await vi.waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
    expect(m.count('PUT', '/api/admin/ai/limits/people')).toBe(0)
  })

  it("keeps the dialog open with the pack's words when it refuses an amount, and closes it read-only on a 403", async () => {
    api({
      'PUT /api/admin/ai/limits/groups': [{ status: 400, body: { status: 400, title: 'Bad Request', detail: 'The limit is not an amount.' } }, REFUSED],
    })
    renderApp('/settings/ai')
    await userEvent.click(await screen.findByRole('button', { name: 'Add a group limit' }))
    const f = within(await screen.findByRole('dialog'))
    await userEvent.type(f.getByLabelText('Group'), 'team')
    await userEvent.click(f.getByRole('button', { name: 'Save' }))
    expect(await f.findByText('The limit is not an amount.')).toBeTruthy()
    await userEvent.click(f.getByRole('button', { name: 'Save' }))
    expect(await screen.findByText('Only members of llm-usage-admins may manage limits.')).toBeTruthy()
    expect(screen.queryByRole('dialog')).toBeNull()
    expect(screen.queryByRole('button', { name: 'Add a group limit' })).toBeNull()
  })

  it('removes a group by its name in the query, slashes and all', async () => {
    const m = api({ 'DELETE /api/admin/ai/limits/groups': { status: 204 } })
    renderApp('/settings/ai')
    await userEvent.click(await screen.findByRole('button', { name: 'Remove the limit of /org/team-a' }))
    await userEvent.click(within(await screen.findByRole('alertdialog', { name: 'Remove the limit of /org/team-a?' })).getByRole('button', { name: 'Remove' }))
    await vi.waitFor(() => expect(m.count('DELETE', '/api/admin/ai/limits/groups')).toBe(1))
    const call = m.calls.find((c) => c.method === 'DELETE')
    expect(call?.path.startsWith('/api/admin/ai/limits/groups?')).toBe(true)
    expect(new URLSearchParams(call?.path.split('?')[1]).get('group')).toBe('/org/team-a')
  })

  it('adds a personal limit with its name, and removes one by subject', async () => {
    const m = api({ 'PUT /api/admin/ai/limits/people': { body: {} }, 'DELETE /api/admin/ai/limits/people': { status: 204 } })
    renderApp('/settings/ai')
    await userEvent.click(await screen.findByRole('button', { name: 'Add a personal limit' }))
    const f = within(await screen.findByRole('dialog', { name: 'Add a personal limit' }))
    await userEvent.type(f.getByLabelText('Subject'), 'a&b=c#d')
    await userEvent.type(f.getByLabelText('Name'), 'bob')
    await userEvent.type(f.getByLabelText('Limit'), '5')
    await userEvent.click(f.getByRole('button', { name: 'Save' }))
    await vi.waitFor(() => expect(m.count('PUT', '/api/admin/ai/limits/people')).toBe(1))
    expect(m.calls.find((c) => c.method === 'PUT')?.body).toEqual({ subject: 'a&b=c#d', name: 'bob', limit: '5' })
    await vi.waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
    await userEvent.click(screen.getByRole('button', { name: 'Remove the limit of alice' }))
    await userEvent.click(within(await screen.findByRole('alertdialog')).getByRole('button', { name: 'Remove' }))
    await vi.waitFor(() => expect(m.count('DELETE', '/api/admin/ai/limits/people')).toBe(1))
    expect(new URLSearchParams(m.calls.find((c) => c.method === 'DELETE')?.path.split('?')[1]).get('subject')).toBe('sub-alice')
  })

  it('changes a listed entry in the dialog, keeping whose it is', async () => {
    const m = api({ 'PUT /api/admin/ai/limits/people': { body: {} } })
    renderApp('/settings/ai')
    await userEvent.click(await screen.findByRole('button', { name: 'Change the limit of alice' }))
    const f = within(await screen.findByRole('dialog', { name: 'Change the limit of alice' }))
    const subject = f.getByLabelText('Subject') as HTMLInputElement
    expect(subject.value).toBe('sub-alice')
    expect(subject.readOnly).toBe(true)
    const amount = f.getByLabelText('Limit')
    await vi.waitFor(() => expect(document.activeElement).toBe(amount))
    await userEvent.clear(amount)
    await userEvent.type(amount, '12')
    await userEvent.click(f.getByRole('button', { name: 'Save' }))
    await vi.waitFor(() => expect(m.count('PUT', '/api/admin/ai/limits/people')).toBe(1))
    expect(m.calls.find((c) => c.method === 'PUT')?.body).toEqual({ subject: 'sub-alice', name: 'alice', limit: '12' })
  })

  it.each(['-1', '1e3', 'abc', '+5', '10.', '$5'])('does not send %s as an amount', async (text) => {
    const m = api()
    renderApp('/settings/ai')
    const f = await openDefault()
    await userEvent.clear(f.getByLabelText('Limit'))
    await userEvent.type(f.getByLabelText('Limit'), text)
    expect((f.getByRole('button', { name: 'Save' }) as HTMLButtonElement).disabled).toBe(true)
    expect(f.getByText(/digits only/)).toBeTruthy()
    expect(m.count('PUT', '/api/admin/ai/limits/default')).toBe(0)
  })

  it("shows the pack's words when it refuses an amount", async () => {
    api({ 'PUT /api/admin/ai/limits/default': { status: 400, body: { status: 400, title: 'Bad Request', detail: 'The limit is not an amount.' } } })
    renderApp('/settings/ai')
    const f = await openDefault()
    await userEvent.click(f.getByRole('button', { name: 'Save' }))
    expect(await f.findByText('The limit is not an amount.')).toBeTruthy()
    // Not a refusal of the admin: the dialog stays, and so do the buttons.
    expect(f.getByLabelText('Limit')).toBeTruthy()
  })

  it("is read-only, with the pack's reason, for an admin the pack refuses", async () => {
    api({ 'GET /api/admin/ai/limits': REFUSED })
    renderApp('/settings/ai')
    expect(await screen.findByText(/This screen is read-only/)).toBeTruthy()
    expect(screen.getByText('Only members of llm-usage-admins may manage limits.')).toBeTruthy()
    expect(section().queryByRole('button', { name: 'Save' })).toBeNull()
    expect(section().queryByRole('button', { name: /^Add/ })).toBeNull()
    expect(section().queryByRole('textbox')).toBeNull()
  })

  it('turns read-only when the pack refuses a change', async () => {
    api({ 'PUT /api/admin/ai/limits/default': REFUSED })
    renderApp('/settings/ai')
    const f = await openDefault()
    await userEvent.click(f.getByRole('button', { name: 'Save' }))
    expect(await screen.findByText('Only members of llm-usage-admins may manage limits.')).toBeTruthy()
    expect(screen.queryByRole('dialog')).toBeNull()
    expect(section().queryByRole('button', { name: /^(Change|Remove|Add|Set)/ })).toBeNull()
    expect(section().queryByRole('textbox')).toBeNull()
    // What is set stays in view.
    expect(defaultRow().getByText('$10.00')).toBeTruthy()
    expect(screen.getByRole('list', { name: 'Group limits' })).toBeTruthy()
  })

  it('is a section of Settings > AI in person mode only, for admins only', async () => {
    api()
    const first = renderApp('/settings/ai')
    expect(await screen.findByRole('region', { name: 'Limits' })).toBeTruthy()
    // The page's intro names the limits only where the section shows.
    expect(screen.getByText(PERSON_INTRO)).toBeTruthy()
    first.unmount()
    vi.unstubAllGlobals()
    // Shared mode: one key, nothing to limit per person, and the pack is not asked.
    const shared = api({ 'GET /api/admin/ai': { body: { ...personMode, identity: 'shared' } } })
    const second = renderApp('/settings/ai')
    await screen.findByRole('region', { name: 'Models' })
    expect(screen.queryByRole('region', { name: 'Limits' })).toBeNull()
    expect(shared.count('GET', '/api/admin/ai/limits')).toBe(0)
    expect(screen.getByText(SHARED_INTRO)).toBeTruthy()
    second.unmount()
    vi.unstubAllGlobals()
    const m = mockApi({ 'GET /api/me': { body: me } })
    renderApp('/settings/ai')
    await screen.findByRole('link', { name: 'About' })
    expect(screen.queryByRole('region', { name: 'Limits' })).toBeNull()
    expect(m.count('GET', '/api/admin/ai/limits')).toBe(0)
  })
})
