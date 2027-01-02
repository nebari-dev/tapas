import { fireEvent, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import type { HomeBlock, HomeLayout, HomePage, Workspace } from '../../api'
import { location, mockApi, renderApp } from '../../test/api'
import { allReady, me, plan, ws } from '../../test/fixtures'

const view = (blocks?: HomeBlock[], embedApps = false) => ({ custom: !!blocks, rev: blocks ? 1 : 0, embedApps, ...(blocks ? { layout: { version: 1, pages: [{ id: 'home', name: 'Home', blocks }] } } : {}) })

function api(home: unknown, more: Record<string, unknown> = {}, apps: Workspace[] = []) {
  return mockApi({
    'GET /api/me': { body: me },
    'GET /api/jobs': { body: { items: [] } },
    'GET /api/workspaces': { body: { items: apps } },
    'GET /api/shared': { body: { items: [] } },
    'GET /api/storage': { body: { notices: [] } },
    'GET /api/chat/status': { body: { enabled: false } },
    'GET /api/home': home as object,
    ...(more as object),
  })
}

const note = (over: Partial<HomeBlock> = {}): HomeBlock => ({ id: 'note', type: 'note', x: 0, y: 0, w: 4, h: 4, settings: { title: 'Week 51', text: 'Ship the dashboard. See https://example.org/plan now.' }, ...over })

/** The grid measures its own width; jsdom lays nothing out, so the tests say how wide the page is. */
function pageWidth(px: number) {
  Object.defineProperty(HTMLElement.prototype, 'clientWidth', { configurable: true, get: () => px })
}

const saved = (api: ReturnType<typeof mockApi>) => api.calls.filter((c) => c.method === 'PUT' && c.path === '/api/home').at(-1)?.body as HomeLayout

async function customize() {
  await userEvent.click(await screen.findByRole('button', { name: 'Customize' }))
  return screen.getByRole('toolbar', { name: 'Arrange Home' })
}

describe('Home as blocks', () => {
  beforeEach(() => pageWidth(1200))
  afterEach(() => {
    delete (HTMLElement.prototype as { clientWidth?: number }).clientWidth
  })

  it('draws the standard blocks when the person saved no layout', async () => {
    api({ body: view() })
    renderApp('/')
    expect(await screen.findByRole('region', { name: 'Recent apps' })).toBeTruthy()
    expect(screen.getByRole('region', { name: 'Today' })).toBeTruthy()
    expect(screen.getByRole('heading', { level: 1 })).toBeTruthy()
  })

  it('draws the standard blocks when the layout cannot be read', async () => {
    api({ status: 500, body: { title: 'The server failed.' } })
    renderApp('/')
    expect(await screen.findByRole('region', { name: 'Recent apps' })).toBeTruthy()
    // What they saved is unknown, so nothing offers to arrange, and save over, it.
    expect(screen.queryByRole('button', { name: 'Customize' })).toBeNull()
  })

  it('offers no View all link for recent apps when their title is hidden', async () => {
    api({ body: view([{ id: 'recent-apps', type: 'recent-apps', x: 0, y: 0, w: 12, h: 6, settings: { showTitle: false } }]) })
    renderApp('/')
    const apps = await screen.findByRole('region', { name: 'Recent apps' })
    expect(within(apps).queryByRole('link', { name: 'View all' })).toBeNull()
  })

  it("draws the person's own layout, and only the blocks in it", async () => {
    api({ body: view([note()]) })
    renderApp('/')
    const block = await screen.findByRole('region', { name: 'Week 51' })
    expect(within(block).getByRole('link', { name: 'https://example.org/plan' }).getAttribute('target')).toBe('_blank')
    expect(screen.queryByRole('region', { name: 'Recent apps' })).toBeNull()
  })

  it('keeps a block of a type it does not know, and saves it as it was', async () => {
    const calls = api({ body: view([note(), { id: 'x', type: 'from-the-future', x: 0, y: 4, w: 6, h: 3, settings: { depth: 3 } }]) }, { 'PUT /api/home': { body: view([note()]) } })
    renderApp('/')
    expect(await screen.findByRole('region', { name: 'Block not available' })).toBeTruthy()
    await customize()
    await userEvent.click(screen.getByRole('button', { name: 'Remove Note' }))
    await userEvent.click(screen.getByRole('button', { name: 'Save' }))
    await waitFor(() => expect(saved(calls)).toBeTruthy())
    expect(saved(calls).pages[0].blocks).toEqual([{ id: 'x', type: 'from-the-future', x: 0, y: 0, w: 6, h: 3, settings: { depth: 3 } }])
  })

  const greetingBlock = { id: 'hero', type: 'hero', x: 0, y: 0, w: 12, h: 7, settings: {} }

  it('adds a block under the others and saves the layout', async () => {
    const calls = api({ body: view() }, { 'PUT /api/home': { body: view([note()]) } })
    renderApp('/')
    const bar = await customize()
    expect((within(bar).getByRole('button', { name: 'Save' }) as HTMLButtonElement).disabled).toBe(true)
    await userEvent.click(within(bar).getByRole('button', { name: 'Add block' }))
    // The standard Home has no greeting, but it can be added. Home holds one; a note can be added any number of times.
    await userEvent.click(within(await screen.findByRole('dialog', { name: 'Add a block' })).getByRole('button', { name: /^Greeting/ }))
    await userEvent.click(within(bar).getByRole('button', { name: 'Add block' }))
    const dialog = await screen.findByRole('dialog', { name: 'Add a block' })
    expect(within(dialog).queryByRole('button', { name: /^Greeting/ })).toBeNull()
    await userEvent.click(within(dialog).getByRole('button', { name: /^Note/ }))
    await userEvent.click(within(bar).getByRole('button', { name: 'Save' }))
    await waitFor(() => expect(saved(calls)).toBeTruthy())
    const { version, pages } = saved(calls)
    const blocks = pages[0].blocks
    expect(version).toBe(1)
    expect(blocks.map((b) => b.type)).toEqual(['today', 'updates', 'recent-apps', 'hero', 'note'])
    const added = blocks[4]
    expect(added.y).toBe(Math.max(...blocks.slice(0, 4).map((b) => b.y + b.h)))
    // Saved: the bar is gone and Home is live again.
    await waitFor(() => expect(screen.queryByRole('toolbar', { name: 'Arrange Home' })).toBeNull())
  })

  it('moves and resizes a block with the keyboard, and takes a step back with Undo', async () => {
    const calls = api({ body: view([note(), note({ id: 'note-2', y: 4, settings: { title: 'Second', text: '' } })]) }, { 'PUT /api/home': { body: view([note()]) } })
    renderApp('/')
    const bar = await customize()
    const first = screen.getAllByRole('button', { name: 'Move Note' })[0]
    first.focus()
    fireEvent.keyDown(first, { key: 'ArrowRight' })
    fireEvent.keyDown(first, { key: 'ArrowRight', shiftKey: true })
    fireEvent.keyDown(first, { key: 'ArrowDown', shiftKey: true })
    expect(document.querySelector('.home-grid [role="status"]')?.textContent).toBe('Note: column 2, row 1, 5 wide, 5 tall.')
    await userEvent.click(within(bar).getByRole('button', { name: 'Undo' }))
    await userEvent.click(within(bar).getByRole('button', { name: 'Save' }))
    await waitFor(() => expect(saved(calls)).toBeTruthy())
    const byId = Object.fromEntries(saved(calls).pages[0].blocks.map((b) => [b.id, b]))
    expect(byId.note).toMatchObject({ x: 1, y: 0, w: 5, h: 4 })
    // The block under it keeps clear of it.
    expect(byId['note-2'].y).toBe(4)
  })

  it("changes a block's settings in a panel beside the page, shown at once and saved with the layout", async () => {
    const calls = api({ body: view([note()]) }, { 'PUT /api/home': { body: view([note()]) } })
    renderApp('/')
    await customize()
    await userEvent.click(screen.getByRole('button', { name: 'Note settings' }))
    const panel = await screen.findByRole('complementary', { name: 'Note settings' })
    // A panel, not a dialog: the page beside it stays in use.
    expect(screen.queryByRole('dialog')).toBeNull()
    const title = within(panel).getByLabelText('Title')
    await userEvent.clear(title)
    await userEvent.type(title, 'Offsite')
    expect(screen.getByRole('region', { name: 'Offsite', hidden: true })).toBeTruthy()
    await userEvent.click(within(panel).getByRole('button', { name: 'Close settings' }))
    expect(screen.queryByRole('complementary', { name: 'Note settings' })).toBeNull()
    await userEvent.click(screen.getByRole('button', { name: 'Save' }))
    await waitFor(() => expect(saved(calls)).toBeTruthy())
    expect(saved(calls).pages[0].blocks[0].settings).toMatchObject({ title: 'Offsite' })
  })

  it('undoes what was typed in one setting in one step', async () => {
    api({ body: view([note()]) })
    renderApp('/')
    await customize()
    await userEvent.click(screen.getByRole('button', { name: 'Note settings' }))
    const panel = await screen.findByRole('complementary', { name: 'Note settings' })
    await userEvent.type(within(panel).getByLabelText('Title'), ' 52')
    expect(screen.getByRole('region', { name: 'Week 51 52', hidden: true })).toBeTruthy()
    await userEvent.click(screen.getByRole('button', { name: 'Undo' }))
    expect(screen.getByRole('region', { name: 'Week 51', hidden: true })).toBeTruthy()
    expect(screen.getByRole('button', { name: 'Undo' })).toHaveProperty('disabled', true)
  })

  it('shows a setting only while the one it depends on calls for it', async () => {
    api({ body: view([greetingBlock]) })
    renderApp('/')
    await customize()
    await userEvent.click(screen.getByRole('button', { name: 'Greeting settings' }))
    const panel = await screen.findByRole('complementary', { name: 'Greeting settings' })
    expect(within(panel).getByText('Graphic')).toBeTruthy()
    expect(within(panel).queryByText('Drawing')).toBeNull()
    expect(within(panel).queryByText('Image')).toBeNull()
  })

  it("turns the panel to another block's settings, and closes it with Escape", async () => {
    api({ body: view([greetingBlock, { id: 'today', type: 'today', x: 0, y: 7, w: 12, h: 8, settings: {} }]) })
    renderApp('/')
    await customize()
    await userEvent.click(screen.getByRole('button', { name: 'Greeting settings' }))
    await screen.findByRole('complementary', { name: 'Greeting settings' })
    await userEvent.click(screen.getByRole('button', { name: 'Today settings' }))
    const panel = await screen.findByRole('complementary', { name: 'Today settings' })
    expect(screen.queryByRole('complementary', { name: 'Greeting settings' })).toBeNull()
    expect(screen.getByRole('button', { name: 'Today settings' }).getAttribute('aria-expanded')).toBe('true')
    await userEvent.type(panel, '{Escape}')
    expect(screen.queryByRole('complementary', { name: / settings$/ })).toBeNull()
    // Home is still being arranged.
    expect(screen.getByRole('button', { name: 'Save' })).toBeTruthy()
  })

  it("sets a block's size from the panel, within its limits", async () => {
    const calls = api({ body: view([note(), note({ id: 'note-2', x: 4, settings: { title: 'Second', text: '' } })]) }, { 'PUT /api/home': { body: view([note()]) } })
    renderApp('/')
    await customize()
    await userEvent.click(screen.getAllByRole('button', { name: 'Note settings' })[0])
    const panel = await screen.findByRole('complementary', { name: 'Note settings' })
    fireEvent.change(within(panel).getByLabelText('Width'), { target: { value: '6' } })
    fireEvent.change(within(panel).getByLabelText('Height'), { target: { value: '1' } })
    await userEvent.click(screen.getByRole('button', { name: 'Save' }))
    await waitFor(() => expect(saved(calls)).toBeTruthy())
    const byId = Object.fromEntries(saved(calls).pages[0].blocks.map((b) => [b.id, b]))
    // A note is at least two rows.
    expect(byId.note).toMatchObject({ x: 0, y: 0, w: 6, h: 2 })
    // The block beside it gives way.
    expect(byId['note-2']).toMatchObject({ x: 4, y: 2 })
  })

  it('duplicates a block with its settings, and removes one, from the panel', async () => {
    api({ body: view([note()]) })
    renderApp('/')
    await customize()
    await userEvent.click(screen.getByRole('button', { name: 'Note settings' }))
    let panel = await screen.findByRole('complementary', { name: 'Note settings' })
    await userEvent.click(within(panel).getByRole('button', { name: 'Duplicate' }))
    expect(screen.getAllByRole('region', { name: 'Week 51', hidden: true })).toHaveLength(2)
    // The panel is on the copy now.
    panel = screen.getByRole('complementary', { name: 'Note settings' })
    await userEvent.click(within(panel).getByRole('button', { name: 'Remove' }))
    expect(screen.queryByRole('complementary', { name: / settings$/ })).toBeNull()
    expect(screen.getAllByRole('region', { name: 'Week 51', hidden: true })).toHaveLength(1)
    // Home is as it was saved, so there is nothing to save.
    expect(screen.getByRole('button', { name: 'Save' })).toHaveProperty('disabled', true)
  })

  it("greets with the person's own words, and without their name when that is off", async () => {
    api({ body: view([{ id: 'hero', type: 'hero', x: 0, y: 0, w: 12, h: 7, settings: { greeting: 'Welcome back', name: false } }]) })
    renderApp('/')
    expect((await screen.findByRole('heading', { level: 1 })).textContent).toBe('Welcome back')
  })

  it('names a block as the person titled it, and hides the title when that is off', async () => {
    api({
      body: view([
        note({ settings: { title: 'Plans', text: 'x', showTitle: false } }),
        { id: 'recent-apps', type: 'recent-apps', x: 0, y: 4, w: 12, h: 6, settings: { title: 'My tools' } },
        { id: 'today', type: 'today', x: 0, y: 10, w: 12, h: 11, settings: { title: 'My day', showTitle: false, week: false } },
      ]),
    })
    renderApp('/')
    // The block keeps its name for a screen reader; nothing shows it.
    const plans = await screen.findByRole('region', { name: 'Plans' })
    expect(within(plans).queryByRole('heading')).toBeNull()
    expect(screen.getByRole('heading', { name: 'My tools' }).className).toBe('home-sec-h')
    expect(screen.getByRole('heading', { name: 'My day' }).className).toBe('sr-only')
  })

  it('lists only calendar events, or only workflows, as Today is set', async () => {
    const at = (h: number, m: number) => {
      const d = new Date()
      d.setHours(h, m, 0, 0)
      return d.toISOString()
    }
    const day = {
      'GET /api/jobs': {
        body: { items: [{ name: 'brief', displayName: 'Daily brief', engine: 'papermill', source: '', template: 't', phase: 'Ready', recent: [], nextRuns: [], lastRun: { id: 'r1', trigger: 'schedule', outcome: 'Succeeded', scheduledTime: at(0, 2), outputs: [] } }] },
      },
      'GET /api/calendar/events': {
        body: { state: 'ok', connector: 'Google Calendar', incomplete: false, withheld: [], unasked: [], events: [{ id: 's', title: 'Standup', start: at(0, 0), end: at(0, 1), allDay: false, rsvp: 'going', attendees: [], attendeeCount: 0 }] },
      },
    }
    const today = (content: string): HomeBlock => ({ id: 'today', type: 'today', x: 0, y: 0, w: 12, h: 11, settings: { content } })
    const titles = async () => {
      const list = await screen.findByRole('list', { name: "Today's schedule" })
      return within(list).getAllByRole('button').map((r) => r.querySelector('.today-row-title')?.textContent)
    }
    api({ body: view([today('events')]) }, day)
    const first = renderApp('/')
    expect(await titles()).toEqual(['Standup'])
    first.unmount()
    const calls = api({ body: view([today('workflows')]) }, day)
    renderApp('/')
    expect(await titles()).toEqual(['Daily brief'])
    // A Today of workflows alone asks nothing of the calendar.
    expect(calls.calls.some((c) => c.path === '/api/calendar/events')).toBe(false)
  })

  const paged = (pages: HomePage[]) => ({ custom: true, rev: 1, embedApps: false, layout: { version: 1, pages } })

  it('shows no tabs for one page, and a tab for each of several, the first open', async () => {
    api({ body: view([note()]) })
    const one = renderApp('/')
    await screen.findByRole('region', { name: 'Week 51' })
    expect(screen.queryByRole('navigation', { name: 'Home pages' })).toBeNull()
    one.unmount()
    api({ body: paged([{ id: 'home', name: 'Home', blocks: [note()] }, { id: 'ops', name: 'Operations', blocks: [note({ settings: { title: 'On call', text: 'x' } })] }]) })
    renderApp('/')
    const tabs = await screen.findByRole('navigation', { name: 'Home pages' })
    expect(within(tabs).getByRole('link', { name: 'Home' }).getAttribute('aria-current')).toBe('page')
    expect(screen.getByRole('region', { name: 'Week 51' })).toBeTruthy()
    await userEvent.click(within(tabs).getByRole('link', { name: 'Operations' }))
    expect(await screen.findByRole('region', { name: 'On call' })).toBeTruthy()
    expect(screen.queryByRole('region', { name: 'Week 51' })).toBeNull()
  })

  it('opens the page the address names', async () => {
    api({ body: paged([{ id: 'home', name: 'Home', blocks: [note()] }, { id: 'ops', name: 'Operations', blocks: [note({ settings: { title: 'On call', text: 'x' } })] }]) })
    renderApp('/?page=ops')
    expect(await screen.findByRole('region', { name: 'On call' })).toBeTruthy()
  })

  it('adds a page, names it, fills it and saves it with the others', async () => {
    const calls = api({ body: view([note()]) }, { 'PUT /api/home': { body: view([note()]) } })
    renderApp('/')
    await customize()
    await userEvent.click(screen.getByRole('button', { name: 'Add page' }))
    const name = screen.getByRole('textbox', { name: 'Page name' })
    await userEvent.clear(name)
    await userEvent.type(name, 'Operations')
    expect(screen.getByText('This page is empty. Add a block to it.')).toBeTruthy()
    await userEvent.click(screen.getByRole('button', { name: 'Add block' }))
    await userEvent.click(within(await screen.findByRole('dialog', { name: 'Add a block' })).getByRole('button', { name: /^Links/ }))
    await userEvent.click(screen.getByRole('button', { name: 'Save' }))
    await waitFor(() => expect(saved(calls)).toBeTruthy())
    expect(saved(calls).pages.map((p) => [p.id, p.name, p.blocks.map((b) => b.type)])).toEqual([
      ['home', 'Home', ['note']],
      ['page-2', 'Operations', ['links']],
    ])
  })

  it('removes a page while arranging, and never the last one', async () => {
    const calls = api({ body: paged([{ id: 'home', name: 'Home', blocks: [note()] }, { id: 'ops', name: 'Operations', blocks: [] }]) }, { 'PUT /api/home': { body: view([note()]) } })
    renderApp('/?page=ops')
    await customize()
    await userEvent.click(screen.getByRole('button', { name: 'Remove the page Operations' }))
    // The first page opens in its place, and it cannot be removed.
    expect(screen.getByRole('textbox', { name: 'Page name' })).toHaveProperty('value', 'Home')
    expect(screen.queryByRole('button', { name: /^Remove the page/ })).toBeNull()
    await userEvent.click(screen.getByRole('button', { name: 'Save' }))
    await waitFor(() => expect(saved(calls)).toBeTruthy())
    expect(saved(calls).pages.map((p) => p.id)).toEqual(['home'])
  })

  it('draws the blocks a person adds: links, an image, approvals to decide, storage and a workflow result', async () => {
    const block = (type: string, y: number, settings: object): HomeBlock => ({ id: type, type, x: 0, y, w: 6, h: 6, settings: settings as HomeBlock['settings'] })
    api(
      {
        body: view([
          block('links', 0, { links: 'Wiki https://wiki.example.org\nnot a link\nhttps://status.example.org\nBad javascript:alert(1)' }),
          block('image', 6, { path: 'pictures/team.png', alt: 'The team', showTitle: false }),
          block('approvals', 12, {}),
          block('storage', 18, {}),
          block('workflow-result', 24, { workflow: 'brief' }),
          block('chats', 30, {}),
        ]),
      },
      {
        'GET /api/plans': { body: [] },
        'GET /api/storage': { body: { notices: [], folders: [], scratchPaths: [], mode: 'perUser', modeLabel: 'Your own disk', size: 10 * 2 ** 30, sizeEnforced: true, used: 4 * 2 ** 30 } },
        'GET /api/jobs': {
          body: { items: [{ name: 'brief', displayName: 'Daily brief', engine: 'papermill', source: '', template: 't', phase: 'Ready', recent: [], nextRuns: [], lastRun: { id: 'r1', trigger: 'schedule', outcome: 'Succeeded', outputs: ['runs/brief/out.html'] } }] },
        },
      },
    )
    renderApp('/')
    const links = within(await screen.findByRole('region', { name: 'Links' })).getAllByRole('link')
    // Only http and https addresses are links; one with no name is called by its host.
    expect(links.map((a) => [a.textContent, a.getAttribute('href')])).toEqual([
      ['Wiki', 'https://wiki.example.org'],
      ['status.example.org', 'https://status.example.org'],
    ])
    expect(screen.getByRole('img', { name: 'The team' }).getAttribute('src')).toBe('/api/files/raw?path=pictures%2Fteam.png')
    expect(await within(screen.getByRole('region', { name: 'Approvals' })).findByText('Nothing waits for your approval.')).toBeTruthy()
    const meter = await screen.findByRole('meter', { name: 'Storage used' })
    expect(meter.getAttribute('aria-valuenow')).toBe('40')
    // A page a workflow made runs in a frame that cannot reach this page.
    const frame = await waitFor(() => {
      const el = document.querySelector<HTMLIFrameElement>('.home-result-frame')
      if (!el) throw new Error('no frame yet')
      return el
    })
    expect(frame.getAttribute('sandbox')).toBe('allow-scripts')
    expect(frame.getAttribute('src')).toBe('/api/files/raw?path=runs%2Fbrief%2Fout.html')
    expect(within(screen.getByRole('region', { name: 'Recent chats' })).getByText('The chat is not turned on here.')).toBeTruthy()
  })

  it('approves no connector call that it does not show the values of', async () => {
    const call = (id: string, planned: object) => plan({ id, source: 'mcp:pi', createdAt: new Date().toISOString(), planned: { target: 'sales-app', summary: 'x', destructive: false, changes: [], ...planned } as never })
    api(
      { body: view([{ id: 'a', type: 'approvals', x: 0, y: 0, w: 6, h: 6, settings: {} }]) },
      {
        'GET /api/plans': {
          body: [
            call('p1', { action: 'connector-call', target: 'gmail__send_message', targetName: 'Gmail', changes: [{ field: 'to', from: '', to: 'bob@example.org' }] }),
            call('p2', { action: 'restart' }),
          ],
        },
      },
    )
    renderApp('/')
    const why = await screen.findByText('To approve, open Details to see what is sent.')
    const [send, restart] = screen.getAllByRole('button', { name: 'Decline' }).map((b) => b.closest('li') as HTMLElement)
    expect(send.contains(why)).toBe(true)
    expect(within(send).getByRole('button', { name: 'Send message' })).toHaveProperty('disabled', true)
    expect(within(send).getByRole('link', { name: 'Details' }).getAttribute('href')).toBe('/approvals/p1')
    expect(within(restart).getByRole('button', { name: /restart/i })).toHaveProperty('disabled', false)
  })

  it('opens an app block at the page it is set to, never at another site', async () => {
    const app = ws('sales', 'Sales dashboard', 'Running', allReady(), { url: 'https://sales.apps.example.com' })
    const block = (path: string): HomeBlock => ({ id: 'app', type: 'app', x: 0, y: 0, w: 6, h: 10, settings: { app: 'sales', path } })
    api({ body: view([block('/reports')], true) }, {}, [app])
    const first = renderApp('/')
    expect((await screen.findByTitle('Sales dashboard')).getAttribute('src')).toBe('https://sales.apps.example.com/reports')
    first.unmount()
    api({ body: view([block('https://evil.example.org/')], true) }, {}, [app])
    renderApp('/')
    expect((await screen.findByTitle('Sales dashboard')).getAttribute('src')).toBe('https://sales.apps.example.com')
  })

  it('leaves the saved layout alone on Cancel', async () => {
    const calls = api({ body: view([note()]) })
    renderApp('/')
    const bar = await customize()
    await userEvent.click(screen.getByRole('button', { name: 'Remove Note' }))
    expect(screen.queryByRole('region', { name: 'Week 51', hidden: true })).toBeNull()
    await userEvent.click(within(bar).getByRole('button', { name: 'Cancel' }))
    expect(await screen.findByRole('region', { name: 'Week 51' })).toBeTruthy()
    expect(calls.count('PUT', '/api/home')).toBe(0)
  })

  describe('with changes not saved', () => {
    afterEach(() => vi.restoreAllMocks())

    const nav = (name: string) => within(screen.getByRole('navigation', { name: 'Main' })).getByRole('link', { name })
    /** Whether the browser is told to ask before it reloads or closes the page. */
    const asksOnClose = () => {
      const e = new Event('beforeunload', { cancelable: true })
      window.dispatchEvent(e)
      return e.defaultPrevented
    }

    it('asks before a link leaves Home, and keeps the changes when the person stays', async () => {
      api({ body: view([note()]) })
      renderApp('/')
      await customize()
      await userEvent.click(screen.getByRole('button', { name: 'Add page' }))
      const ask = vi.spyOn(window, 'confirm').mockReturnValue(false)
      await userEvent.click(nav('Apps'))
      expect(ask).toHaveBeenCalledExactlyOnceWith('Leave without saving your changes?')
      expect(location()).toBe('/?page=page-2')
      expect(screen.getByRole('textbox', { name: 'Page name' })).toHaveProperty('value', 'Page 2')
      expect(asksOnClose()).toBe(true)
      ask.mockReturnValue(true)
      await userEvent.click(nav('Apps'))
      expect(location()).toBe('/apps')
      expect(asksOnClose()).toBe(false)
    })

    it('does not ask where nothing would be lost', async () => {
      api({ body: view([note()]) })
      renderApp('/')
      await customize()
      await userEvent.click(screen.getByRole('button', { name: 'Add page' }))
      const ask = vi.spyOn(window, 'confirm').mockReturnValue(false)
      // Another page of Home, and Home itself.
      await userEvent.click(within(screen.getByRole('navigation', { name: 'Home pages' })).getByRole('link', { name: 'Home' }))
      expect(screen.getByRole('textbox', { name: 'Page name' })).toHaveProperty('value', 'Home')
      await userEvent.click(nav('Home'))
      // A new tab leaves this one as it is.
      fireEvent.click(nav('Apps'), { metaKey: true })
      // Settings opens over Home.
      await userEvent.click(screen.getByRole('button', { name: /^Account/ }))
      await userEvent.click(await screen.findByRole('menuitem', { name: 'Settings' }))
      expect(location()).toMatch(/^\/settings/)
      expect(ask).not.toHaveBeenCalled()
      expect(screen.getByRole('link', { name: 'Page 2', hidden: true })).toBeTruthy()
    })

    it('does not ask before a change is made, or once it is undone or saved', async () => {
      api({ body: view([note()]) }, { 'PUT /api/home': { body: view([]) } })
      renderApp('/')
      const bar = await customize()
      expect(asksOnClose()).toBe(false)
      await userEvent.click(screen.getByRole('button', { name: 'Remove Note' }))
      expect(asksOnClose()).toBe(true)
      await userEvent.click(within(bar).getByRole('button', { name: 'Undo' }))
      expect(asksOnClose()).toBe(false)
      await userEvent.click(within(bar).getByRole('button', { name: 'Redo' }))
      await userEvent.click(within(bar).getByRole('button', { name: 'Save' }))
      await waitFor(() => expect(screen.queryByRole('toolbar', { name: 'Arrange Home' })).toBeNull())
      expect(asksOnClose()).toBe(false)
      const ask = vi.spyOn(window, 'confirm').mockReturnValue(false)
      await userEvent.click(nav('Apps'))
      expect(ask).not.toHaveBeenCalled()
      expect(location()).toBe('/apps')
    })
  })

  it('resets to the standard Home after asking', async () => {
    const calls = api([{ body: view([note()]) }, { body: view() }], { 'DELETE /api/home': { status: 204 } })
    renderApp('/')
    const bar = await customize()
    await userEvent.click(within(bar).getByRole('button', { name: 'Reset to default' }))
    expect(calls.count('DELETE', '/api/home')).toBe(0)
    await userEvent.click(await screen.findByRole('button', { name: 'Reset' }))
    expect(await screen.findByRole('region', { name: 'Recent apps' })).toBeTruthy()
    expect(calls.count('DELETE', '/api/home')).toBe(1)
    expect(screen.queryByRole('region', { name: 'Week 51' })).toBeNull()
  })

  it('says why a layout was not saved, and keeps it to try again', async () => {
    api({ body: view([note()]) }, { 'PUT /api/home': { status: 422, body: { title: 'That layout does not fit the grid.' } } })
    renderApp('/')
    const bar = await customize()
    await userEvent.click(screen.getByRole('button', { name: 'Remove Note' }))
    await userEvent.click(within(bar).getByRole('button', { name: 'Save' }))
    expect(await within(bar).findByText('That layout does not fit the grid.')).toBeTruthy()
  })

  describe('an app block', () => {
    const sales = ws('sales', 'Sales dashboard', 'Running', allReady(), { url: 'https://sales.apps.example.org/' })
    const block: HomeBlock = { id: 'app', type: 'app', x: 0, y: 0, w: 6, h: 10, settings: { app: 'sales', title: '', showTitle: true } }

    it('frames the app where every app has an address of its own, unable to move the page', async () => {
      api({ body: view([block], true) }, {}, [sales])
      renderApp('/')
      const frame = (await screen.findByTitle('Sales dashboard')) as HTMLIFrameElement
      expect(frame.tagName).toBe('IFRAME')
      expect(frame.getAttribute('src')).toBe('https://sales.apps.example.org/')
      expect(frame.getAttribute('referrerpolicy')).toBe('origin')
      const sandbox = frame.getAttribute('sandbox') ?? ''
      expect(sandbox).toContain('allow-scripts')
      expect(sandbox).not.toContain('allow-top-navigation')
      expect(screen.getByRole('link', { name: 'Open Sales dashboard in a new tab' }).getAttribute('href')).toBe('https://sales.apps.example.org/')
    })

    it('links to the app, in no frame, where apps share an address', async () => {
      api({ body: view([block], false) }, {}, [sales])
      renderApp('/')
      const region = await screen.findByRole('region', { name: 'Sales dashboard' })
      expect(await within(region).findByRole('link', { name: 'Open' })).toBeTruthy()
      expect(document.querySelector('iframe')).toBeNull()
    })

    it('starts nothing by itself: a stopped app says so and offers Start', async () => {
      const calls = api({ body: view([block], true) }, { 'POST /api/workspaces/sales/start': { body: { ...sales, phase: 'Starting' } } }, [{ ...sales, phase: 'Stopped' }])
      renderApp('/')
      const region = await screen.findByRole('region', { name: 'Sales dashboard' })
      expect(await within(region).findByText('Sales dashboard is stopped.')).toBeTruthy()
      expect(document.querySelector('iframe')).toBeNull()
      expect(calls.count('POST', '/api/workspaces/sales/start')).toBe(0)
      await userEvent.click(within(region).getByRole('button', { name: 'Start' }))
      await waitFor(() => expect(calls.count('POST', '/api/workspaces/sales/start')).toBe(1))
    })

    it('asks for no modal dialogs or fullscreen in the frame', async () => {
      api({ body: view([block], true) }, {}, [sales])
      renderApp('/')
      const frame = await screen.findByTitle('Sales dashboard')
      expect(frame.getAttribute('sandbox')).not.toContain('allow-modals')
      expect(frame.getAttribute('allow')).toBe('clipboard-write')
    })

    it("loads an app someone else shared only when the person asks", async () => {
      const shared = { name: 'forecast', displayName: 'Sales forecast', template: 'panel', kind: 'panel', phase: 'Running', url: 'https://forecast.apps.example.org/', owner: { id: 'bob-1', displayName: 'Bob Ruiz' }, via: 'Restricted' }
      api({ body: view([{ ...block, settings: { app: 'bob-1/forecast', title: '', showTitle: true } }], true) }, { 'GET /api/shared': { body: { items: [shared] } } })
      renderApp('/')
      const region = await screen.findByRole('region', { name: 'Sales forecast' })
      expect(await within(region).findByText(/shared with you by Bob Ruiz/)).toBeTruthy()
      expect(document.querySelector('iframe')).toBeNull()
      await userEvent.click(within(region).getByRole('button', { name: 'Show app' }))
      expect((await screen.findByTitle('Sales forecast')).getAttribute('src')).toBe('https://forecast.apps.example.org/')
    })

    describe('of an app someone else shared', () => {
      const shared = { name: 'forecast', displayName: 'Sales forecast', template: 'panel', kind: 'panel', phase: 'Running', url: 'https://forecast.apps.example.org/', owner: { id: 'bob-1', displayName: 'Bob Ruiz' }, via: 'Restricted' }
      const theirs = (settings: Record<string, unknown>) =>
        api({ body: view([{ ...block, settings: { app: 'bob-1/forecast', title: '', showTitle: true, ...settings } }], true) }, { 'GET /api/shared': { body: { items: [shared] } } })

      it('gives the frame no popups, downloads or clipboard', async () => {
        theirs({})
        renderApp('/')
        const region = await screen.findByRole('region', { name: 'Sales forecast' })
        await userEvent.click(await within(region).findByRole('button', { name: 'Show app' }))
        const frame = await screen.findByTitle('Sales forecast')
        expect(frame.getAttribute('sandbox')).toBe('allow-scripts allow-same-origin allow-forms')
        expect(frame.hasAttribute('allow')).toBe(false)
      })

      it('always says whose it is, even with the title bar turned off', async () => {
        theirs({ showTitle: false, title: 'Sign in' })
        renderApp('/')
        const region = await screen.findByRole('region', { name: 'Sign in' })
        expect(await within(region).findByRole('heading', { name: 'Sign in' })).toBeTruthy()
        expect(within(region).getByText('Shared by Bob Ruiz')).toBeTruthy()
        await userEvent.click(within(region).getByRole('button', { name: 'Show app' }))
        await screen.findByTitle('Sign in')
        expect(within(region).getByText('Shared by Bob Ruiz')).toBeTruthy()
      })
    })

    it('hides the title bar of your own app when it is turned off', async () => {
      api({ body: view([{ ...block, settings: { ...block.settings, showTitle: false } }], true) }, {}, [sales])
      renderApp('/')
      await screen.findByTitle('Sales dashboard')
      expect(screen.queryByRole('heading', { name: 'Sales dashboard' })).toBeNull()
    })

    it('shows no frame while Home is arranged', async () => {
      api({ body: view([block], true) }, {}, [sales])
      renderApp('/')
      await screen.findByTitle('Sales dashboard')
      await customize()
      expect(document.querySelector('iframe')).toBeNull()
    })
  })

  it('stacks the blocks on a narrow page, where Home is not arranged', async () => {
    pageWidth(600)
    api({ body: view([note({ y: 5 }), note({ id: 'top', y: 0, settings: { title: 'Top', text: 'x' } })]) })
    renderApp('/')
    await screen.findByRole('region', { name: 'Week 51' })
    expect(screen.getAllByRole('region').map((r) => r.getAttribute('aria-label')).filter(Boolean)).toEqual(['Top', 'Week 51'])
    expect(screen.queryByRole('button', { name: 'Customize' })).toBeNull()
  })
})
