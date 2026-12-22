import { screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { mockApi, renderApp } from '../../test/api'
import { me } from '../../test/fixtures'

afterEach(() => vi.unstubAllGlobals())

const base = { 'GET /api/me': { body: me }, 'GET /api/info': { body: { apiDocs: false, tokenMaxDays: 0 } }, 'GET /api/tokens': { body: [] } }
const section = () => screen.findByRole('region', { name: 'Acting for you in other services' })

describe('Settings, agent access', () => {
  it('shows nothing while the platform switch is off', async () => {
    mockApi({ ...base, 'GET /api/auth/agent-access': { body: { enabled: false, active: false, blocked: false } } })
    renderApp('/settings/acting-for-you')
    // Its address says it is not here, and Settings does not list it.
    expect(await screen.findByText('Agents do not act for people on this platform.')).toBeTruthy()
    expect(screen.queryByRole('link', { name: 'Acting for you' })).toBeNull()
    expect(screen.queryByRole('region', { name: 'Acting for you in other services' })).toBeNull()
    expect(screen.queryByRole('button', { name: 'Turn off for this session' })).toBeNull()
  })

  it('says agents can act, since when, and that signing out does not stop them', async () => {
    mockApi({ ...base, 'GET /api/auth/agent-access': { body: { enabled: true, active: true, blocked: false, since: '2026-11-30T09:00:00Z' } } })
    renderApp('/settings/acting-for-you')
    const s = within(await section())
    expect(s.getByText(/this app may act for you/i)).toBeTruthy()
    expect(s.getByText(/since 30 Nov 2026/)).toBeTruthy()
    expect(s.getByText(/Signing out of this app does not turn it off/)).toBeTruthy()
    await userEvent.click(s.getByRole('button', { name: 'What turning it off does' }))
    expect(s.getByText(/and signs you out/)).toBeTruthy()
    expect(s.getByRole('button', { name: 'Turn off for this session' })).toBeTruthy()
  })

  it('confirms with the sign-in line, then revokes and reads the state again', async () => {
    const api = mockApi({
      ...base,
      'GET /api/auth/agent-access': [
        { body: { enabled: true, active: true, blocked: false, since: '2026-11-30T09:00:00Z' } },
        { body: { enabled: true, active: false, blocked: false } },
      ],
      'DELETE /api/auth/agent-access': { status: 204 },
    })
    renderApp('/settings/acting-for-you')
    await userEvent.click(within(await section()).getByRole('button', { name: 'Turn off for this session' }))
    const dialog = screen.getByRole('alertdialog')
    expect(dialog.textContent).toContain('until your next sign-in')
    expect(dialog.textContent).toContain('can happen without a click')
    await userEvent.click(within(dialog).getByRole('button', { name: 'Turn off' }))
    await waitFor(() => expect(api.count('DELETE', '/api/auth/agent-access')).toBe(1))
    expect(await within(await section()).findByText(/cannot act for you yet/)).toBeTruthy()
    expect(screen.queryByRole('button', { name: 'Turn off for this session' })).toBeNull()
  })

  it('says an admin turned it off, with no control', async () => {
    mockApi({ ...base, 'GET /api/auth/agent-access': { body: { enabled: true, active: false, blocked: true } } })
    renderApp('/settings/acting-for-you')
    const s = within(await section())
    expect(s.getByText(/An admin turned off agent access for you/)).toBeTruthy()
    expect(s.queryByRole('button')).toBeNull()
  })

  it('says agents cannot act yet, and that signing in again turns it on', async () => {
    mockApi({ ...base, 'GET /api/auth/agent-access': { body: { enabled: true, active: false, blocked: false } } })
    renderApp('/settings/acting-for-you')
    const s = within(await section())
    expect(s.getByText(/Agents cannot act for you yet/)).toBeTruthy()
    expect(s.getByText(/Sign out and in again to turn it on/)).toBeTruthy()
    expect(s.queryByRole('button')).toBeNull()
  })
})

describe('Settings, agent access covers all AI (person mode)', () => {
  const ai = { enabled: true, blocked: false, allAI: true }
  const aiSection = () => screen.findByRole('region', { name: 'AI acting for you' })

  it('says all AI acts for them, in place of the agents wording', async () => {
    mockApi({ ...base, 'GET /api/auth/agent-access': { body: { ...ai, active: true, since: '2026-11-30T09:00:00Z' } } })
    renderApp('/settings/acting-for-you')
    const s = within(await aiSection())
    expect(s.getByText(/all AI that uses your access runs as you/i)).toBeTruthy()
    expect(s.getByText(/chat, apps, scheduled jobs and the platform's AI features/)).toBeTruthy()
    expect(s.getByText(/so AI keeps working/)).toBeTruthy()
    expect(s.getByText(/since 30 Nov 2026/)).toBeTruthy()
    await userEvent.click(s.getByRole('button', { name: 'What turning it off does' }))
    expect(s.getByText(/turns off all AI for you/i)).toBeTruthy()
    expect(screen.queryByRole('region', { name: 'Agents acting for you' })).toBeNull()
  })

  it('confirms that all AI stops', async () => {
    mockApi({ ...base, 'GET /api/auth/agent-access': { body: { ...ai, active: true } }, 'DELETE /api/auth/agent-access': { status: 204 } })
    renderApp('/settings/acting-for-you')
    await userEvent.click(within(await aiSection()).getByRole('button', { name: 'Turn off for this session' }))
    const dialog = screen.getByRole('alertdialog')
    expect(dialog.textContent).toContain('Turn off all AI?')
    expect(dialog.textContent).toContain('apps, scheduled jobs and the platform')
    expect(dialog.textContent).toContain('until your next sign-in')
  })

  it('says an admin turned AI off', async () => {
    mockApi({ ...base, 'GET /api/auth/agent-access': { body: { ...ai, active: false, blocked: true } } })
    renderApp('/settings/acting-for-you')
    expect(within(await aiSection()).getByText(/An admin turned off your AI access/)).toBeTruthy()
  })

  it('says AI cannot act yet', async () => {
    mockApi({ ...base, 'GET /api/auth/agent-access': { body: { ...ai, active: false } } })
    renderApp('/settings/acting-for-you')
    const s = within(await aiSection())
    expect(s.getByText(/AI cannot act for you yet/)).toBeTruthy()
    expect(s.getByText(/Sign out and in again to turn it on/)).toBeTruthy()
  })
})

describe('Settings, agent access with allAI false (shared mode, what the server sends)', () => {
  const shared = { enabled: true, blocked: false, allAI: false }

  it('keeps every shared string', async () => {
    mockApi({
      ...base,
      'GET /api/auth/agent-access': { body: { ...shared, active: true, since: '2026-11-30T09:00:00Z' } },
      'DELETE /api/auth/agent-access': { status: 204 },
    })
    renderApp('/settings/acting-for-you')
    const s = within(await section())
    expect(
      s.getByText(
        'When you sign in, this app may act for you: your coding agents can use your access in other services, since 30 Nov 2026. Signing out of this app does not turn it off, so agents keep working.',
      ),
    ).toBeTruthy()
    await userEvent.click(s.getByRole('button', { name: 'What turning it off does' }))
    expect(
      s.getByText(
        'Turning it off turns it off for this session and signs you out. It lasts until your next sign-in, which can be automatic: a sign-in that collects it turns it on again.',
      ),
    ).toBeTruthy()
    await userEvent.click(s.getByRole('button', { name: 'Turn off for this session' }))
    const dialog = screen.getByRole('alertdialog')
    expect(dialog.textContent).toContain('Turn off agent access?')
    expect(dialog.textContent).toContain('Agents stop acting for you now. It turns off until your next sign-in, which can happen without a click.')
  })

  it('keeps the blocked and not-yet strings', async () => {
    mockApi({ ...base, 'GET /api/auth/agent-access': [{ body: { ...shared, active: false, blocked: true } }] })
    renderApp('/settings/acting-for-you')
    expect((await section()).textContent).toContain('An admin turned off agent access for you. Ask them if you need it back.')
  })

  it('keeps the not-yet string', async () => {
    mockApi({ ...base, 'GET /api/auth/agent-access': { body: { ...shared, active: false } } })
    renderApp('/settings/acting-for-you')
    expect((await section()).textContent).toContain('Agents cannot act for you yet. Sign out and in again to turn it on.')
  })
})
