import { screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { describe, expect, it } from 'vitest'
import { pageName } from '../../app/AppShell'
import { location, mockApi, renderApp } from '../../test/api'
import { me } from '../../test/fixtures'

function setup() {
  return mockApi({
    'GET /api/me': { body: me },
    'GET /api/memories': { body: [{ id: 'm1', text: 'Prefers Go', createdAt: '2026-11-27T09:00:00Z', updatedAt: '2026-11-27T09:00:00Z' }] },
  })
}

describe('Knowledge', () => {
  it('is in the sidebar and opens on Memories', async () => {
    setup()
    renderApp('/apps')
    const nav = await screen.findByRole('navigation', { name: 'Main' })
    await userEvent.click(within(nav).getByRole('link', { name: 'Knowledge' }))
    await waitFor(() => expect(location()).toBe('/knowledge/memories'))
    expect(screen.getByRole('heading', { level: 1, name: 'Knowledge' })).toBeTruthy()
    expect(await screen.findByRole('list', { name: 'Memories' })).toBeTruthy()
  })

  it('marks the open section in its tabs', async () => {
    setup()
    renderApp('/knowledge/memories')
    const tabs = await screen.findByRole('navigation', { name: 'Knowledge sections' })
    expect(within(tabs).getByRole('link', { name: 'Memories' }).getAttribute('aria-current')).toBe('page')
  })

  it('marks Knowledge in the sidebar on any of its sections', async () => {
    setup()
    renderApp('/knowledge/memories')
    const nav = await screen.findByRole('navigation', { name: 'Main' })
    expect(within(nav).getByRole('link', { name: 'Knowledge' }).classList.contains('active')).toBe(true)
  })

  // Memories was a Settings entry; old links and bookmarks still work.
  it.each(['/settings/memories', '/settings/agent'])('sends the old address %s to Knowledge, Memories', async (from) => {
    setup()
    renderApp(from)
    await waitFor(() => expect(location()).toBe('/knowledge/memories'))
    expect(await screen.findByRole('list', { name: 'Memories' })).toBeTruthy()
    expect(screen.queryByRole('dialog')).toBeNull()
  })

  it('names the page Knowledge in the phone’s top bar', () => {
    expect(pageName('/knowledge/memories')).toBe('Knowledge')
  })
})
