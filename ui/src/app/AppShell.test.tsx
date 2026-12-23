import { render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { QueryClientProvider } from '@tanstack/react-query'
import { MemoryRouter, Route, Routes, useLocation } from 'react-router'
import { describe, expect, it } from 'vitest'
import { AppShell, pageName } from './AppShell'
import { makeQueryClient } from '../lib/queries'
import { mockApi } from '../test/api'
import { me, storageView } from '../test/fixtures'

const sha = '0123456789abcdef0123456789abcdef01234567'

function setup(path = '/', who: object = me, info: object = { apiDocs: false, version: 'v0.2.22', commit: sha }, more: Parameters<typeof mockApi>[0] = {}) {
  const api = mockApi({ 'GET /api/me': { body: who }, 'GET /api/storage': { body: storageView() }, 'GET /api/info': { body: info }, ...more })
  const view = render(
    <QueryClientProvider client={makeQueryClient()}>
    <MemoryRouter initialEntries={[path]}>
      <Routes>
        <Route element={<AppShell />}>
          <Route index element={<p>Home placeholder</p>} />
          <Route path="chat" element={<p>Chat placeholder</p>} />
          <Route path="apps/new" element={<p>New app placeholder</p>} />
          <Route path="apps" element={<p>Apps placeholder</p>} />
          <Route path="shared" element={<p>Shared placeholder</p>} />
          <Route path="files" element={<p>Files placeholder</p>} />
          <Route path="settings" element={<p>Settings placeholder</p>} />
        </Route>
      </Routes>
    </MemoryRouter>
    </QueryClientProvider>,
  )
  // The calls the shell made, for a test that checks what was sent.
  return Object.assign(view, { calls: api.calls })
}

describe('AppShell', () => {
  it('renders the routed page and the navigation', () => {
    setup('/apps')
    expect(screen.getByText('Apps placeholder')).toBeTruthy()
    const nav = screen.getByRole('navigation', { name: 'Main' })
    expect(within(nav).getByRole('link', { name: 'Home' })).toBeTruthy()
  })

  it("keeps the phone's top bar to the menu and the page's name, and leaves the theme and the build to Settings", async () => {
    setup('/apps')
    const bar = screen.getByRole('banner')
    expect(within(bar).getByRole('button', { name: 'Open menu' })).toBeTruthy()
    expect(bar.textContent).toBe('Apps')
    await new Promise((r) => setTimeout(r, 20))
    expect(screen.queryByRole('button', { name: /^Appearance/ })).toBeNull()
    expect(screen.queryByRole('link', { name: 'v0.2.22' })).toBeNull()
  })

  it('starts a chat from New, second in the sidebar, for a person with the chat', async () => {
    setup('/apps', me, undefined, { 'GET /api/chat/status': { body: { enabled: true, template: 'chat' } } })
    const nav = screen.getByRole('navigation', { name: 'Main' })
    const item = await within(nav).findByRole('link', { name: 'New chat' })
    expect(item.textContent).toBe('New')
    expect(item.getAttribute('href')).toBe('/chat')
    const order = [...nav.querySelectorAll('a, button')].map((el) => el.getAttribute('aria-label'))
    expect(order.slice(0, 3)).toEqual(['Home', 'New chat', 'Search'])
  })

  it('lists conversations under All by day, each opening its conversation', async () => {
    const now = Date.now()
    const at = (days: number) => new Date(now - days * 86_400_000).toISOString()
    const items = [
      { id: 'c0', title: 'Chart sales', createdAt: at(0), updatedAt: at(0) },
      { id: 'c1', title: '', createdAt: at(3), updatedAt: at(3) },
      { id: 'c2', title: 'Old notes', createdAt: at(60), updatedAt: at(60) },
    ]
    setup('/apps', me, undefined, {
      'GET /api/chat/status': { body: { enabled: true, template: 'chat' } },
      'GET /api/chat/conversations': { body: { items } },
    })
    const all = await screen.findByRole('navigation', { name: 'All' })
    await within(all).findByRole('link', { name: 'Chart sales' })
    expect(within(all).getAllByRole('heading', { level: 3 }).map((h) => h.textContent)).toEqual(['Today', 'Previous 7 days', 'Older'])
    expect(within(all).getByRole('link', { name: 'Chart sales' }).getAttribute('href')).toBe('/chat/c0')
    expect(within(all).getByRole('link', { name: 'Untitled conversation' })).toBeTruthy()
    expect(within(all).getByRole('button', { name: 'All conversations' })).toBeTruthy()
  })

  it('filters the conversations in place, and closes the search with Escape', async () => {
    const items = [
      { id: 'c0', title: 'Chart sales by month', createdAt: '2026-12-01T10:00:00Z', updatedAt: '2026-12-01T10:00:00Z' },
      { id: 'c1', title: 'Write a FastAPI service', createdAt: '2026-11-30T10:00:00Z', updatedAt: '2026-11-30T10:00:00Z' },
    ]
    setup('/apps', me, undefined, {
      'GET /api/chat/status': { body: { enabled: true, template: 'chat' } },
      'GET /api/chat/conversations': { body: { items } },
    })
    const all = await screen.findByRole('navigation', { name: 'All' })
    await within(all).findByRole('link', { name: 'Chart sales by month' })
    await userEvent.click(within(all).getByRole('button', { name: 'Search conversations' }))
    const field = screen.getByRole('searchbox', { name: 'Search conversations' })
    expect(document.activeElement).toBe(field)
    await userEvent.type(field, 'fastapi')
    const list = screen.getByRole('navigation', { name: 'Conversations' })
    expect(within(list).getAllByRole('link').map((a) => a.textContent)).toEqual(['Write a FastAPI service'])
    await userEvent.type(field, ' nothing')
    expect(within(list).getByText('No conversation matches.')).toBeTruthy()
    await userEvent.keyboard('{Escape}')
    expect(screen.queryByRole('searchbox')).toBeNull()
    expect(within(screen.getByRole('navigation', { name: 'All' })).getAllByRole('link')).toHaveLength(2)
  })

  it('deletes a conversation after asking, and leaves it when it is open', async () => {
    const items = [
      { id: 'c0', title: 'Chart sales', createdAt: '2026-12-01T10:00:00Z', updatedAt: '2026-12-01T10:00:00Z' },
      { id: 'c1', title: 'Old notes', createdAt: '2026-11-30T10:00:00Z', updatedAt: '2026-11-30T10:00:00Z' },
    ]
    let listed = items
    const api = setup('/chat', me, undefined, {
      'GET /api/chat/status': { body: { enabled: true, template: 'chat' } },
      'GET /api/chat/conversations': () => ({ body: { items: listed } }),
      'DELETE /api/chat/conversations/c0': () => {
        listed = items.slice(1)
        return { status: 204 }
      },
    })
    const all = await screen.findByRole('navigation', { name: 'All' })
    await userEvent.click(await within(all).findByRole('button', { name: 'Delete Chart sales' }))
    const ask = screen.getByRole('alertdialog', { name: 'Delete “Chart sales”?' })
    // Cancel keeps it, and focus returns to its delete button.
    await userEvent.click(within(ask).getByRole('button', { name: 'Cancel' }))
    expect(document.activeElement).toBe(within(all).getByRole('button', { name: 'Delete Chart sales' }))
    expect(api.calls.filter((c) => c.method === 'DELETE')).toEqual([])
    await userEvent.click(within(all).getByRole('button', { name: 'Delete Chart sales' }))
    await userEvent.click(within(screen.getByRole('alertdialog')).getByRole('button', { name: 'Delete' }))
    await waitFor(() => expect(within(all).queryByRole('link', { name: 'Chart sales' })).toBeNull())
    expect(within(all).getByRole('link', { name: 'Old notes' })).toBeTruthy()
    expect(screen.queryByRole('alertdialog')).toBeNull()
  })

  it('has no New for a person without the chat', async () => {
    setup('/apps', me, undefined, { 'GET /api/chat/status': { body: { enabled: false } } })
    await new Promise((r) => setTimeout(r, 20))
    expect(screen.queryByRole('link', { name: 'New chat' })).toBeNull()
  })

  it('links to the apps list from the navigation', async () => {
    setup()
    await userEvent.click(screen.getByRole('link', { name: 'Apps' }))
    expect(screen.getByText('Apps placeholder')).toBeTruthy()
  })

  it('collapses the sidebar and remembers it across mounts', async () => {
    const first = setup()
    const toggle = screen.getByRole('button', { name: 'Collapse sidebar' })
    expect(toggle.getAttribute('aria-expanded')).toBe('true')
    await userEvent.click(toggle)
    expect(screen.getByRole('button', { name: 'Expand sidebar' }).getAttribute('aria-expanded')).toBe('false')
    first.unmount()

    setup()
    expect(screen.getByRole('button', { name: 'Expand sidebar' })).toBeTruthy()
  })

  it('keeps nav links reachable by name when collapsed', async () => {
    setup()
    await userEvent.click(screen.getByRole('button', { name: 'Collapse sidebar' }))
    expect(screen.getByRole('link', { name: 'Home' })).toBeTruthy()
  })

  it('names a local account, which has no display name, by its username', async () => {
    mockApi({ 'GET /api/me': { body: { ...me, displayName: '' } } })
    render(
      <QueryClientProvider client={makeQueryClient()}>
        <MemoryRouter>
          <Routes>
            <Route element={<AppShell />}>
              <Route index element={<p>Home placeholder</p>} />
            </Route>
          </Routes>
        </MemoryRouter>
      </QueryClientProvider>,
    )
    expect(await screen.findByRole('button', { name: 'Account: alice' })).toBeTruthy()
  })

  it('has one sign-out control, in the account menu', async () => {
    setup()
    expect(screen.queryByRole('button', { name: 'Sign out' })).toBeNull()
    await userEvent.click(await screen.findByRole('button', { name: 'Account: Alice' }))
    expect(await screen.findAllByRole('menuitem', { name: 'Sign out' })).toHaveLength(1)
  })

  describe('sign-out', () => {
    function Where() {
      const l = useLocation()
      return <output data-testid="where">{l.pathname + l.search}</output>
    }
    async function signOut(access: object | undefined) {
      const api = mockApi({
        'GET /api/me': { body: me },
        'GET /api/storage': { body: storageView() },
        'GET /api/info': { body: { apiDocs: false } },
        ...(access ? { 'GET /api/auth/agent-access': { body: access } } : {}),
        'POST /api/auth/logout': { status: 204 },
      })
      render(
        <QueryClientProvider client={makeQueryClient()}>
          <MemoryRouter>
            <Routes>
              <Route element={<AppShell />}>
                <Route index element={<p>Home placeholder</p>} />
                <Route path="login" element={<p>Login placeholder</p>} />
              </Route>
            </Routes>
            <Where />
          </MemoryRouter>
        </QueryClientProvider>,
      )
      if (access) await waitFor(() => expect(api.count('GET', '/api/auth/agent-access')).toBe(1))
      await userEvent.click(await screen.findByRole('button', { name: 'Account: Alice' }))
      await userEvent.click(await screen.findByRole('menuitem', { name: 'Sign out' }))
      await screen.findByText('Login placeholder')
      return screen.getByTestId('where').textContent
    }

    it.each([
      ['a token', { enabled: true, active: true, blocked: false }],
      ['no token', { enabled: true, active: false, blocked: false }],
    ])('adds agents=1 when the platform switch is on and the person has %s', async (_, access) => {
      expect(await signOut(access)).toBe('/login?signedOut=1&agents=1')
    })

    it('is as before when the switch is off', async () => {
      expect(await signOut({ enabled: false, active: false, blocked: false })).toBe('/login?signedOut=1')
    })

    it('is as before when the switch state could not be read', async () => {
      expect(await signOut(undefined)).toBe('/login?signedOut=1')
    })
  })

  it('has no separate sidebar entry for shared apps', () => {
    setup()
    expect(screen.queryByRole('link', { name: 'Shared with me' })).toBeNull()
  })

  it('opens settings from the account menu at the foot of the sidebar', async () => {
    setup()
    await userEvent.click(await screen.findByRole('button', { name: 'Account: Alice' }))
    await userEvent.click(await screen.findByRole('menuitem', { name: 'Settings' }))
    expect(screen.getByText('Settings placeholder')).toBeTruthy()
  })

  it('names the product at the top of the sidebar by its short name', () => {
    setup('/apps')
    const side = screen.getByRole('complementary')
    expect(within(side).getByText('PowerShift')).toBeTruthy()
    expect(within(side).getByTitle('PowerShift | Intelligence Hub')).toBeTruthy()
  })

  it('returns Home from the product name at the top of the sidebar', async () => {
    setup('/apps')
    expect(screen.getByText('Apps placeholder')).toBeTruthy()
    await userEvent.click(within(screen.getByRole('complementary')).getByRole('link', { name: 'PowerShift' }))
    expect(screen.getByText('Home placeholder')).toBeTruthy()
  })

  it('opens the navigation from the menu button on small screens and closes it after a choice', async () => {
    setup('/')
    const menu = screen.getByRole('button', { name: 'Open menu' })
    expect(menu.getAttribute('aria-expanded')).toBe('false')
    await userEvent.click(menu)
    expect(menu.getAttribute('aria-expanded')).toBe('true')
    await userEvent.click(screen.getByRole('link', { name: 'Apps' }))
    expect(screen.getByText('Apps placeholder')).toBeTruthy()
    expect(menu.getAttribute('aria-expanded')).toBe('false')
  })

  // Settings opens over the page, which stays where it is: the drawer still closes.
  it('closes the navigation when Settings is chosen from the account menu', async () => {
    setup('/')
    const menu = screen.getByRole('button', { name: 'Open menu' })
    await userEvent.click(menu)
    await userEvent.click(await screen.findByRole('button', { name: /^Account:/ }))
    await userEvent.click(await screen.findByRole('menuitem', { name: 'Settings' }))
    expect(menu.getAttribute('aria-expanded')).toBe('false')
  })

  it('closes the menu on Escape and on the backdrop', async () => {
    setup('/')
    const menu = screen.getByRole('button', { name: 'Open menu' })
    await userEvent.click(menu)
    await userEvent.keyboard('{Escape}')
    expect(menu.getAttribute('aria-expanded')).toBe('false')
    await userEvent.click(menu)
    await userEvent.click(screen.getByTestId('nav-backdrop'))
    expect(menu.getAttribute('aria-expanded')).toBe('false')
  })

  it('shows no storage note or storage item in the sidebar, for admins either', async () => {
    setup('/', { ...me, roles: ['platform-admin'] })
    await screen.findByRole('button', { name: /^Account:/ })
    await new Promise((r) => setTimeout(r, 20))
    expect(screen.queryByText('Files on one machine')).toBeNull()
    expect(screen.queryByRole('link', { name: 'Storage' })).toBeNull()
  })

  it('shows the person at the foot of the sidebar, with their username under the name', async () => {
    setup('/apps')
    const account = await screen.findByRole('button', { name: 'Account: Alice' })
    expect(screen.getByRole('complementary').contains(account)).toBe(true)
    expect(account.textContent).toContain('alice')
  })

  it('puts Home and Search first, then a divider, then Apps, Workflows, Activity, Knowledge and Files', () => {
    setup('/apps')
    const nav = screen.getByRole('navigation', { name: 'Main' })
    const order = [...nav.querySelectorAll('a, button, hr')].map((el) => el.getAttribute('aria-label') ?? el.tagName)
    expect(order).toEqual(['Home', 'Search', 'HR', 'Apps', 'Workflows', 'Activity', 'Knowledge', 'Files'])
  })

  it('links to the Files page from the navigation', async () => {
    setup('/apps')
    await userEvent.click(within(screen.getByRole('navigation', { name: 'Main' })).getByRole('link', { name: 'Files' }))
    expect(screen.getByText('Files placeholder')).toBeTruthy()
  })

  it('opens the search palette from the sidebar and shows its shortcut', async () => {
    setup('/apps')
    const search = within(screen.getByRole('navigation', { name: 'Main' })).getByRole('button', { name: 'Search' })
    expect(search.getAttribute('aria-keyshortcuts')).toBe('Meta+K Control+K')
    await userEvent.click(search)
    expect(await screen.findByRole('dialog', { name: 'Search and commands' })).toBeTruthy()
  })

  it('keeps the account and Search reachable by name when collapsed', async () => {
    setup('/apps')
    await userEvent.click(screen.getByRole('button', { name: 'Collapse sidebar' }))
    expect(await screen.findByRole('button', { name: 'Account: Alice' })).toBeTruthy()
    expect(screen.getByRole('button', { name: 'Search' })).toBeTruthy()
  })

  it('names the page in the top bar by its sidebar item or its section', () => {
    expect(pageName('/')).toBe('Home')
    expect(pageName('/jobs/nightly/edit')).toBe('Workflows')
    expect(pageName('/chat/abc')).toBe('Chat')
    expect(pageName('/files/view')).toBe('Files')
    expect(pageName('/terminal')).toBe('Terminal')
    expect(pageName('/settings/tokens')).toBe('Settings')
  })
})
