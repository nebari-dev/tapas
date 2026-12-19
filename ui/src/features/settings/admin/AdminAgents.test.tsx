import { screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { mockApi, renderApp } from '../../../test/api'
import { adminMe, me } from '../../../test/fixtures'

afterEach(() => vi.unstubAllGlobals())

describe('Agents settings', () => {
  it('turns off letting agents act without asking, which ends it where it is on', async () => {
    const api = mockApi({
      'GET /api/me': { body: adminMe },
      'GET /api/admin/agents': { body: { allowTrusted: true, configAllows: true } },
      'PUT /api/admin/agents': (c) => ({ body: { allowTrusted: (c.body as { allowTrusted: boolean }).allowTrusted, configAllows: true } }),
    })
    renderApp('/admin/agents')
    const toggle = await screen.findByRole('switch', { name: 'Owners may let their agents act without asking' })
    expect(toggle.getAttribute('aria-checked')).toBe('true')
    await userEvent.click(toggle)
    await waitFor(() => expect(api.calls.find((c) => c.method === 'PUT')?.body).toEqual({ allowTrusted: false }))
    await waitFor(() => expect(toggle.getAttribute('aria-checked')).toBe('false'))
  })

  it('says when the platform config turns it off', async () => {
    mockApi({ 'GET /api/me': { body: adminMe }, 'GET /api/admin/agents': { body: { allowTrusted: true, configAllows: false } } })
    renderApp('/admin/agents')
    expect(await screen.findByText(/agents.allowTrusted is false in the platform config/)).toBeTruthy()
    expect(screen.queryByRole('switch')).toBeNull()
  })

  it('is for platform admins only', async () => {
    mockApi({ 'GET /api/me': { body: me } })
    renderApp('/admin/agents')
    expect(await screen.findByText('This area is for platform admins.')).toBeTruthy()
    expect(screen.queryByRole('link', { name: 'Agents' })).toBeNull()
    expect(screen.queryByRole('switch')).toBeNull()
  })
})

describe('Agents settings, agent access for a person', () => {
  const on = { enabled: true, active: true, blocked: false, since: '2026-11-30T09:00:00Z' }
  const ana = { id: 'ana', displayName: 'Ana Silva', email: 'ana@example.com' }
  const anb = { id: 'anb', displayName: 'Ana Brown', email: 'anb@corp.example' }
  const setup = (routes: Parameters<typeof mockApi>[0] = {}) =>
    mockApi({
      'GET /api/me': { body: adminMe },
      'GET /api/admin/agents': { body: { allowTrusted: true, configAllows: true } },
      'GET /api/auth/agent-access': { body: on },
      ...routes,
    })
  const lookUp = async (text: string) => {
    await userEvent.type(await screen.findByLabelText('Person'), text)
    await userEvent.click(screen.getByRole('button', { name: 'Look up' }))
  }

  it('has no form while the platform switch is off', async () => {
    setup({ 'GET /api/auth/agent-access': { body: { enabled: false, active: false, blocked: false } } })
    renderApp('/admin/agents')
    await screen.findByRole('switch', { name: 'Owners may let their agents act without asking' })
    await waitFor(() => expect(screen.queryByLabelText('Person')).toBeNull())
  })

  it('resolves the typed text to a person, then revokes by the identity name', async () => {
    const api = setup({
      'GET /api/directory': { body: { people: [ana], groups: [] } },
      'GET /api/admin/people/ana/agent-access': [{ body: on }, { body: { enabled: true, active: false, blocked: true } }],
      'DELETE /api/admin/people/ana/agent-access': { status: 204 },
    })
    renderApp('/admin/agents')
    await lookUp('ana@example.com')
    expect(await screen.findByText(/can act since 30 Nov 2026/)).toBeTruthy()
    expect(api.calls.find((c) => c.path.startsWith('/api/directory'))?.path).toContain('q=ana%40example.com')
    await userEvent.click(screen.getByRole('button', { name: 'Revoke agent access' }))
    const dialog = screen.getByRole('alertdialog')
    expect(dialog.textContent).toContain('signed out')
    await userEvent.click(within(dialog).getByRole('button', { name: 'Revoke' }))
    await waitFor(() => expect(api.count('DELETE', '/api/admin/people/ana/agent-access')).toBe(1))
    expect(await screen.findByText(/Agent access revoked for Ana Silva\. It stays off until you allow it again\./)).toBeTruthy()
    expect(await screen.findByRole('button', { name: 'Allow agent access again' })).toBeTruthy()
  })

  it('allows it again by the identity name', async () => {
    const api = setup({
      'GET /api/directory': { body: { people: [ana], groups: [] } },
      'GET /api/admin/people/ana/agent-access': [
        { body: { enabled: true, active: false, blocked: true } },
        { body: { enabled: true, active: false, blocked: false } },
      ],
      'DELETE /api/admin/people/ana/agent-access/block': { status: 204 },
    })
    renderApp('/admin/agents')
    await lookUp('ana')
    expect(await screen.findByText(/blocked by an admin/)).toBeTruthy()
    await userEvent.click(screen.getByRole('button', { name: 'Allow agent access again' }))
    await waitFor(() => expect(api.count('DELETE', '/api/admin/people/ana/agent-access/block')).toBe(1))
    expect(await screen.findByText(/Ana Silva gets agent access back at their next sign-in/)).toBeTruthy()
  })

  it('says when no one matches', async () => {
    const api = setup({ 'GET /api/directory': { body: { people: [], groups: [] } } })
    renderApp('/admin/agents')
    await lookUp('nobody')
    expect(await screen.findByText(/No one matches “nobody”/)).toBeTruthy()
    expect(api.calls.some((c) => c.path.includes('/api/admin/people/'))).toBe(false)
  })

  it('asks for at least 3 characters instead of saying no one matches, and calls no admin route', async () => {
    const api = setup({ 'GET /api/directory': { body: { people: [], groups: [] } } })
    renderApp('/admin/agents')
    await lookUp(' jo ')
    expect(await screen.findByText('Type at least 3 characters')).toBeTruthy()
    expect(screen.queryByText(/No one matches/)).toBeNull()
    expect(api.calls.some((c) => c.path.includes('/api/admin/people/'))).toBe(false)
  })

  it('asks which person when several match, and calls the routes only for the one chosen', async () => {
    const api = setup({
      'GET /api/directory': { body: { people: [ana, anb], groups: [] } },
      'GET /api/admin/people/anb/agent-access': { body: on },
    })
    renderApp('/admin/agents')
    await lookUp('ana')
    expect(api.calls.some((c) => c.path.includes('/api/admin/people/'))).toBe(false)
    await userEvent.click(await screen.findByRole('button', { name: /Ana Brown.*anb@corp\.example/ }))
    expect(await screen.findByText(/can act since 30 Nov 2026/)).toBeTruthy()
    expect(api.calls.some((c) => c.path.includes('/api/admin/people/ana/'))).toBe(false)
  })

  it('shows the problem text when the routes answer 404', async () => {
    setup({
      'GET /api/directory': { body: { people: [ana], groups: [] } },
      'GET /api/admin/people/ana/agent-access': { status: 404, body: { title: 'No such person' } },
    })
    renderApp('/admin/agents')
    await lookUp('ana')
    expect(await screen.findByText('No such person')).toBeTruthy()
  })
})

describe('Agents settings, agent access for a person covers all AI (person mode)', () => {
  const ai = { enabled: true, blocked: false, allAI: true }
  const ana = { id: 'ana', displayName: 'Ana Silva', email: 'ana@example.com' }
  const setup = (person: Record<string, unknown>) =>
    mockApi({
      'GET /api/me': { body: adminMe },
      'GET /api/admin/agents': { body: { allowTrusted: true, configAllows: true } },
      'GET /api/auth/agent-access': { body: { ...ai, active: true } },
      'GET /api/directory': { body: { people: [ana], groups: [] } },
      'GET /api/admin/people/ana/agent-access': { body: { ...ai, ...person } },
      'DELETE /api/admin/people/ana/agent-access': { status: 204 },
    })
  const lookUp = async () => {
    await userEvent.type(await screen.findByLabelText('Person'), 'ana')
    await userEvent.click(screen.getByRole('button', { name: 'Look up' }))
  }

  it('words the form, the state and the revoke for all AI', async () => {
    setup({ active: true, since: '2026-11-30T09:00:00Z' })
    renderApp('/admin/agents')
    expect(await screen.findByLabelText('Person')).toBeTruthy()
    expect(screen.getByRole('form', { name: 'AI access for a person' })).toBeTruthy()
    expect(screen.getByText(/Revoking turns off all AI for them/)).toBeTruthy()
    await lookUp()
    expect(await screen.findByText(/AI can act since 30 Nov 2026/)).toBeTruthy()
    expect(screen.queryByRole('button', { name: 'Revoke agent access' })).toBeNull()
    await userEvent.click(screen.getByRole('button', { name: 'Revoke AI access' }))
    const dialog = screen.getByRole('alertdialog')
    expect(dialog.textContent).toContain('Revoke AI access for Ana Silva?')
    expect(dialog.textContent).toContain('apps, scheduled jobs and the platform')
  })

  it('offers to allow AI access again for a blocked person', async () => {
    setup({ active: false, blocked: true })
    renderApp('/admin/agents')
    await lookUp()
    expect(await screen.findByText(/blocked by an admin/)).toBeTruthy()
    expect(await screen.findByRole('button', { name: 'Allow AI access again' })).toBeTruthy()
  })
})

describe('Agents settings, agent access for a person with allAI false (shared mode)', () => {
  const shared = { enabled: true, blocked: false, allAI: false }
  const ana = { id: 'ana', displayName: 'Ana Silva', email: 'ana@example.com' }

  it('keeps every shared string', async () => {
    const api = mockApi({
      'GET /api/me': { body: adminMe },
      'GET /api/admin/agents': { body: { allowTrusted: true, configAllows: true } },
      'GET /api/auth/agent-access': { body: { ...shared, active: true } },
      'GET /api/directory': { body: { people: [ana], groups: [] } },
      'GET /api/admin/people/ana/agent-access': [
        { body: { ...shared, active: true, since: '2026-11-30T09:00:00Z' } },
        { body: { ...shared, active: false, blocked: true } },
      ],
      'DELETE /api/admin/people/ana/agent-access': { status: 204 },
    })
    renderApp('/admin/agents')
    expect(await screen.findByRole('heading', { name: 'Agent access' })).toBeTruthy()
    expect(screen.getByRole('form', { name: 'Agent access for a person' })).toBeTruthy()
    expect(
      screen.getByText(
        'Revoking turns agent access off for them and ends their session at the identity provider, so they are signed out. It stays off until you allow it again.',
      ),
    ).toBeTruthy()
    await userEvent.type(screen.getByLabelText('Person'), 'ana')
    await userEvent.click(screen.getByRole('button', { name: 'Look up' }))
    expect(await screen.findByText('Ana Silva: can act since 30 Nov 2026.')).toBeTruthy()
    await userEvent.click(screen.getByRole('button', { name: 'Revoke agent access' }))
    const dialog = screen.getByRole('alertdialog')
    expect(dialog.textContent).toContain('Revoke agent access for Ana Silva?')
    expect(dialog.textContent).toContain('Their agents stop acting for them now, and it stays off until you allow it again.')
    await userEvent.click(within(dialog).getByRole('button', { name: 'Revoke' }))
    await waitFor(() => expect(api.count('DELETE', '/api/admin/people/ana/agent-access')).toBe(1))
    expect(await screen.findByText('Agent access revoked for Ana Silva. It stays off until you allow it again.')).toBeTruthy()
    expect(await screen.findByRole('button', { name: 'Allow agent access again' })).toBeTruthy()
  })
})
