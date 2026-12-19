import { screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { location, mockApi, renderApp } from '../../test/api'
import { adminMe, me } from '../../test/fixtures'

afterEach(() => vi.unstubAllGlobals())

const agent = { mode: 'login', template: 'pi', templateName: 'pi coding agent', available: true }
const access = { enabled: true, active: true, blocked: false }
const secret = { name: 'SLACK_WEBHOOK', note: '', updatedAt: '2026-11-01T09:00:00Z', apps: [], jobs: [] }

function api(routes: Parameters<typeof mockApi>[0] = {}) {
  return mockApi({
    'GET /api/me': { body: me },
    'GET /api/info': { body: { apiDocs: false, tokenMaxDays: 0 } },
    'GET /api/workspaces': { body: [] },
    'GET /api/connectors': { body: [] },
    'GET /api/secrets': { body: [secret] },
    'GET /api/tokens': { body: [] },
    'GET /api/memories': { body: [] },
    'GET /api/ai/agent': { body: agent },
    'GET /api/auth/agent-access': { body: access },
    ...routes,
  })
}

const dialog = () => screen.findByRole('dialog', { name: 'Settings' })
const entries = async () => Array.from(within(await dialog()).getByRole('navigation', { name: 'Settings' }).querySelectorAll('a')).map((a) => a.textContent)

describe('Settings', () => {
  it('opens from the account menu as a dialog over the page the person was on, and closes back to it', async () => {
    api()
    renderApp('/apps')
    // Apps is its own chunk, drawn once it loads: wait for the page the person is on.
    expect(await screen.findByRole('heading', { level: 1, name: 'Apps' })).toBeTruthy()
    await userEvent.click(await screen.findByRole('button', { name: /^Account/ }))
    await userEvent.click(screen.getByRole('menuitem', { name: 'Settings' }))
    const d = await dialog()
    expect(location()).toBe('/settings')
    // The page is still there, behind the dialog.
    expect(screen.getByRole('heading', { level: 1, name: 'Apps', hidden: true })).toBeTruthy()
    await userEvent.click(within(d).getByRole('button', { name: 'Close' }))
    await waitFor(() => expect(screen.queryByRole('dialog', { name: 'Settings' })).toBeNull())
    expect(location()).toBe('/apps')
    expect(await screen.findByRole('heading', { level: 1, name: 'Apps' })).toBeTruthy()
  })

  // Nothing is grouped: every setting has an entry of its own.
  it('lists one entry per setting, what everyone uses first and what developers use last, and opens on the first', async () => {
    api()
    renderApp('/settings')
    await waitFor(async () =>
      expect(await entries()).toEqual(['Connected accounts', 'Memories', 'Model', 'Acting for you', 'Secrets', 'Deploy from your computer', 'API tokens', 'About']),
    )
    const d = await dialog()
    expect(within(d).getByRole('link', { name: 'Connected accounts' }).getAttribute('aria-current')).toBe('page')
    expect(within(d).getByRole('heading', { level: 2, name: 'Connected accounts' })).toBeTruthy()
    expect(await within(d).findByRole('region', { name: 'Connected accounts' })).toBeTruthy()
  })

  it('lists nothing of the platform, for an admin either', async () => {
    api({ 'GET /api/me': { body: adminMe } })
    renderApp('/settings')
    await waitFor(async () => expect(await entries()).toContain('Model'))
    expect(await entries()).toEqual(['Connected accounts', 'Memories', 'Model', 'Acting for you', 'Secrets', 'Deploy from your computer', 'API tokens', 'About'])
  })

  it('leaves out Model and Acting for you where the platform has neither', async () => {
    api({ 'GET /api/ai/agent': { body: { ...agent, available: false } }, 'GET /api/auth/agent-access': { body: { enabled: false, active: false, blocked: false } } })
    renderApp('/settings/model')
    expect(await screen.findByText('You cannot use the coding agent on this platform.')).toBeTruthy()
    expect(await entries()).toEqual(['Connected accounts', 'Memories', 'Secrets', 'Deploy from your computer', 'API tokens', 'About'])
  })

  it('gives each entry its own address, and keeps the page behind it while moving between them', async () => {
    api()
    renderApp('/apps')
    await userEvent.click(await screen.findByRole('button', { name: /^Account/ }))
    await userEvent.click(screen.getByRole('menuitem', { name: 'Settings' }))
    const d = await dialog()
    await userEvent.click(within(d).getByRole('link', { name: 'Secrets' }))
    expect(location()).toBe('/settings/secrets')
    expect(within(d).getByRole('heading', { level: 2, name: 'Secrets' })).toBeTruthy()
    expect(await within(d).findByRole('list', { name: 'Secrets' })).toBeTruthy()
    await userEvent.click(within(d).getByRole('link', { name: 'Deploy from your computer' }))
    expect(location()).toBe('/settings/deploy')
    expect(within(d).getByText(/Paste this into a coding agent/)).toBeTruthy()
    await userEvent.click(within(d).getByRole('button', { name: 'Close' }))
    await waitFor(() => expect(location()).toBe('/apps'))
  })

  it.each([
    ['/settings/about', 'About'],
    ['/settings/tokens', 'API tokens'],
    ['/settings/secrets', 'Secrets'],
    ['/settings/memories', 'Memories'],
  ])('names %s once, as the heading of the dialog’s open entry', async (path, name) => {
    api()
    renderApp(path)
    const d = await dialog()
    expect(within(d).getAllByRole('heading', { name })).toHaveLength(1)
    expect(within(d).getByRole('link', { name }).getAttribute('aria-current')).toBe('page')
  })

  // Your agent and API each held several settings; old links and bookmarks still work.
  it.each([
    ['/settings/agent', '/settings/memories', 'Memories'],
    ['/settings/api', '/settings/tokens', 'API tokens'],
    ['/settings/access', '/settings/tokens', 'API tokens'],
  ])('sends the old address %s to %s', async (from, to, name) => {
    api()
    renderApp(from)
    await waitFor(() => expect(location()).toBe(to))
    expect(within(await dialog()).getByRole('heading', { level: 2, name })).toBeTruthy()
  })

  it('keeps what an old address asked for: the new token form', async () => {
    api()
    renderApp('/settings/api?token=new')
    await waitFor(() => expect(location()).toBe('/settings/tokens?token=new'))
    expect(await within(await dialog()).findByRole('heading', { name: 'New token' })).toBeTruthy()
  })

  // A question is asked in the row, not in a second dialog: the first Escape
  // answers it, and only the next one closes Settings.
  it('asks before deleting inside the row, and Escape cancels the question before it closes Settings', async () => {
    const m = api()
    renderApp('/settings/secrets')
    const d = await dialog()
    const row = (await within(d).findByText('SLACK_WEBHOOK')).closest('li') as HTMLElement
    await userEvent.click(within(row).getByRole('button', { name: 'Delete SLACK_WEBHOOK' }))
    const ask = within(row).getByRole('alertdialog', { name: 'Delete SLACK_WEBHOOK?' })
    expect(ask.getAttribute('aria-modal')).toBeNull()
    await userEvent.keyboard('{Escape}')
    expect(screen.queryByRole('alertdialog')).toBeNull()
    expect(screen.getByRole('dialog', { name: 'Settings' })).toBeTruthy()
    expect(document.activeElement).toBe(within(row).getByRole('button', { name: 'Delete SLACK_WEBHOOK' }))
    expect(m.count('DELETE', '/api/secrets/SLACK_WEBHOOK')).toBe(0)
    await userEvent.keyboard('{Escape}')
    await waitFor(() => expect(screen.queryByRole('dialog', { name: 'Settings' })).toBeNull())
    expect(location()).toBe('/')
  })

  it('comes back to the entry after signing in again', async () => {
    mockApi({ 'GET /api/me': { status: 401, body: { title: 'Sign in' } } })
    renderApp('/settings/secrets')
    await waitFor(() => expect(location()).toBe(`/login?next=${encodeURIComponent('/settings/secrets')}`))
  })
})
