import { act, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { location, mockApi, renderApp } from '../../test/api'
import { adminMe, agentTemplate, allowance, allReady, allStopped, me, NOTICES, sizes, stepsAt, storageView, templates, withSince, ws } from '../../test/fixtures'

afterEach(() => {
  vi.restoreAllMocks()
  vi.unstubAllGlobals()
})

const running = ws('research-lab', 'Research lab', 'Running', allReady(), { kind: 'jupyterlab', template: 'jupyterlab', file: '' })
const stopped = ws('sales-app', 'Sales app', 'Stopped', allStopped())
const crashed = ws('churn', 'Churn dashboard', 'Failed', stepsAt(3, 'AppCrashed'))

function withApps(extra: Record<string, unknown> = {}) {
  return mockApi({
    'GET /api/me': { body: me },
    'GET /api/workspaces': { body: { items: [running, stopped, crashed] } },
    'GET /api/templates': { body: { items: templates } },
    ...extra,
  })
}

async function listView() {
  await userEvent.click(await screen.findByRole('button', { name: 'List' }))
  return screen.getByRole('table', { name: 'Apps' })
}

function cardOf(name: string): HTMLElement {
  return screen.getByRole('link', { name }).closest('.acard') as HTMLElement
}

function rowOf(name: string): HTMLElement {
  return screen.getByRole('link', { name }).closest('tr') as HTMLElement
}

describe('Apps', () => {
  it.each(['Cards', 'List'])('deletes an own app from its trash icon in the %s view after the confirmation, and shows no trash on a shared app', async (view) => {
    const api = withApps({
      'GET /api/shared': {
        body: { items: [{ name: 'kpis', displayName: 'Team KPIs', template: 'streamlit', kind: 'streamlit', phase: 'Running', url: 'https://apps.example.com/u/bob/kpis/', owner: { id: 'bob-bbbbbbbb', displayName: 'bob' }, via: 'user' }] },
      },
      'DELETE /api/workspaces/sales-app': { status: 204 },
    })
    renderApp('/apps')
    await screen.findByText('Team KPIs')
    await userEvent.click(screen.getByRole('button', { name: view }))
    expect(screen.queryByRole('button', { name: 'Delete Team KPIs' })).toBeNull()
    await userEvent.click(screen.getByRole('button', { name: 'Delete Sales app' }))
    const confirm = await screen.findByRole('alertdialog', { name: /Delete Sales app\?/ })
    expect(location()).toBe('/apps')
    await userEvent.click(within(confirm).getByRole('button', { name: 'Delete' }))
    await waitFor(() => expect(api.count('DELETE', '/api/workspaces/sales-app')).toBe(1))
    await waitFor(() => expect(screen.queryByRole('alertdialog')).toBeNull())
    expect(location()).toBe('/apps')
  })

  const carols = (phase: string) => ({
    name: 'sales',
    displayName: 'Sales',
    template: 'streamlit',
    kind: 'streamlit',
    phase,
    url: 'https://apps.example.com/u/carol/sales/',
    owner: { id: 'carol-cccccccc', displayName: 'Carol' },
    via: 'user',
  })

  it.each(['Cards', 'List'])('lets an admin start and delete a stopped shared app in the %s view, naming its owner', async (view) => {
    const api = mockApi({
      'GET /api/me': { body: adminMe },
      'GET /api/workspaces': { body: { items: [] } },
      'GET /api/templates': { body: { items: templates } },
      'GET /api/shared': { body: { items: [carols('Stopped')] } },
      'POST /api/workspaces/sales/start': { body: { ...stopped, name: 'sales', phase: 'Starting' } },
      'DELETE /api/workspaces/sales': { status: 204 },
    })
    renderApp('/apps')
    await screen.findByText('Sales')
    await userEvent.click(screen.getByRole('button', { name: view }))

    await userEvent.click(screen.getByRole('button', { name: 'Start Sales' }))
    const start = await screen.findByRole('alertdialog', { name: "Start Carol's app Sales?" })
    expect(within(start).getByText('Carol').className).toBe('confirm-owner')
    expect(start.textContent).toContain('It runs as Carol')
    await userEvent.click(within(start).getByRole('button', { name: 'Start' }))
    await waitFor(() => expect(api.calls.some((c) => c.method === 'POST' && c.path === '/api/workspaces/sales/start?owner=carol-cccccccc')).toBe(true))
    await waitFor(() => expect(screen.queryByRole('alertdialog')).toBeNull())

    await userEvent.click(screen.getByRole('button', { name: 'Delete Sales' }))
    const del = await screen.findByRole('alertdialog', { name: 'Delete Sales of Carol?' })
    expect(del.textContent).toContain('This app belongs to Carol (shared with you). Deleting it removes it for Carol and everyone it is shared with.')
    await userEvent.click(within(del).getByRole('button', { name: 'Delete' }))
    await waitFor(() => expect(api.calls.some((c) => c.method === 'DELETE' && c.path === '/api/workspaces/sales?owner=carol-cccccccc')).toBe(true))
  })

  it('lets an admin stop a running shared app, naming its owner', async () => {
    const api = mockApi({
      'GET /api/me': { body: adminMe },
      'GET /api/workspaces': { body: { items: [] } },
      'GET /api/templates': { body: { items: templates } },
      'GET /api/shared': { body: { items: [carols('Running')] } },
      'POST /api/workspaces/sales/stop': { body: { ...stopped, name: 'sales' } },
    })
    renderApp('/apps')
    await userEvent.click(await screen.findByRole('button', { name: 'Stop Sales' }))
    const stop = await screen.findByRole('alertdialog', { name: "Stop Carol's app Sales?" })
    await userEvent.click(within(stop).getByRole('button', { name: 'Stop' }))
    await waitFor(() => expect(api.calls.some((c) => c.method === 'POST' && c.path === '/api/workspaces/sales/stop?owner=carol-cccccccc')).toBe(true))
  })

  it.each(['Cards', 'List'])('offers someone who is not an admin only Open on a shared app in the %s view', async (view) => {
    mockApi({
      'GET /api/me': { body: me },
      'GET /api/workspaces': { body: { items: [] } },
      'GET /api/templates': { body: { items: templates } },
      'GET /api/shared': { body: { items: [carols('Stopped'), { ...carols('Running'), name: 'kpis', displayName: 'KPIs' }] } },
    })
    renderApp('/apps')
    await screen.findByText('Sales')
    await userEvent.click(screen.getByRole('button', { name: view }))
    for (const name of ['Start Sales', 'Delete Sales', 'Stop KPIs', 'Delete KPIs']) expect(screen.queryByRole('button', { name })).toBeNull()
  })

  it('offers no export or import of apps; those are in the CLI and API', async () => {
    withApps()
    renderApp('/apps')
    await screen.findByRole('link', { name: 'Research lab' })
    expect(screen.queryByRole('link', { name: 'Export' })).toBeNull()
    expect(screen.queryByRole('button', { name: 'Import' })).toBeNull()
  })

  it('has a single New app control, at the head of the page', async () => {
    mockApi({ 'GET /api/me': { body: me }, 'GET /api/workspaces': { body: { items: [] } } })
    renderApp('/apps')
    await screen.findByRole('heading', { name: 'No apps yet' })
    const controls = screen.queryAllByRole('button', { name: 'New app' })
    expect(controls).toHaveLength(1)
    expect(controls[0].closest('.page-top')).toBeTruthy()
  })

  it('shows an empty state that leads to creating the first app', async () => {
    mockApi({ 'GET /api/me': { body: me }, 'GET /api/workspaces': { body: { items: [] } } })
    renderApp('/apps')
    const heading = await screen.findByRole('heading', { name: 'No apps yet' })
    const empty = heading.closest('.empty-state') as HTMLElement
    expect(within(empty).getByText('Start JupyterLab, VS Code or a Streamlit app in a few clicks. Apps you create show up here.')).toBeTruthy()
    expect(within(empty).getByRole('link', { name: 'Create your first app' }).getAttribute('href')).toBe('/apps/new')
  })

  it.each(['Cards', 'List'])('shows an agent app\'s prompt under its name in the %s view, whole in its tooltip, instead of its type', async (view) => {
    const prompt = 'Create a Streamlit app that lets me explore stock prices by ticker and date range'
    const agent = ws('stocks', 'Streamlit app to explore stock prices', 'Running', allReady(), { template: 'claude-code', kind: 'claude-code', file: '', agentPrompt: prompt })
    withApps({
      'GET /api/workspaces': { body: { items: [agent, stopped] } },
      'GET /api/templates': { body: { items: [...templates, agentTemplate] } },
      'GET /api/shared': {
        body: { items: [{ name: 'kpis', displayName: 'Team KPIs', template: 'claude-code', kind: 'claude-code', phase: 'Running', url: 'https://apps.example.com/u/bob/kpis/', owner: { id: 'bob-bbbbbbbb', displayName: 'bob' }, via: 'user', agentPrompt: 'Track the team KPIs' }] },
      },
    })
    renderApp('/apps')
    await screen.findByText('Team KPIs')
    if (view === 'List') await listView()
    const own = view === 'List' ? rowOf('Streamlit app to explore stock prices') : cardOf('Streamlit app to explore stock prices')
    const line = within(own).getByText(prompt)
    expect(line.getAttribute('title')).toBe(prompt)
    const shared = screen.getByText('Track the team KPIs')
    expect(shared.getAttribute('title')).toBe('Track the team KPIs')
    if (view === 'Cards') expect(within(own).queryByText('Claude Code')).toBeNull()
    else await waitFor(() => expect(within(own).getByText('Claude Code')).toBeTruthy())
    expect(within(view === 'List' ? rowOf('Sales app') : cardOf('Sales app')).queryByTitle(prompt)).toBeNull()
  })

  it('shows cards by default and switches to a list that persists', async () => {
    withApps()
    const first = renderApp('/apps')
    const cards = await screen.findByRole('button', { name: 'Cards' })
    expect(cards.getAttribute('aria-pressed')).toBe('true')
    expect(screen.queryByRole('table')).toBeNull()
    await listView()
    expect(screen.getByRole('button', { name: 'List' }).getAttribute('aria-pressed')).toBe('true')
    first.unmount()
    renderApp('/apps')
    expect(await screen.findByRole('table', { name: 'Apps' })).toBeTruthy()
    await userEvent.click(screen.getByRole('button', { name: 'Cards' }))
    expect(screen.queryByRole('table')).toBeNull()
  })

  it('lists one row per app with name, type and status, and no address text', async () => {
    withApps()
    renderApp('/apps')
    const table = await listView()
    expect(within(table).getAllByRole('row')).toHaveLength(4)
    const row = rowOf('Research lab')
    expect(within(row).getByRole('link', { name: 'Research lab' }).getAttribute('href')).toBe('/apps/research-lab')
    await waitFor(() => expect(within(row).getByText('JupyterLab')).toBeTruthy())
    expect(within(row).getByText('Running')).toBeTruthy()
    expect(row.textContent).not.toContain('/u/alice/research-lab/')
    expect(within(table).queryByRole('columnheader', { name: 'Link' })).toBeNull()
    expect(within(rowOf('Sales app')).getByText('sales/app.py')).toBeTruthy()
  })

  it('shows how long a running app has been up on its card and row, and nothing for a stopped one', async () => {
    const ready = new Date(Date.now() - (3 * 86400 + 4 * 3600 + 60) * 1000).toISOString()
    const up = { ...running, steps: withSince(allReady(), ready, [0, 0, 0, 0, 0]) }
    withApps({ 'GET /api/workspaces': { body: { items: [up, stopped] } } })
    renderApp('/apps')
    expect(await screen.findByText('3 d 4 h')).toBeTruthy()
    const table = await listView()
    expect(within(rowOf('Research lab')).getByText('3 d 4 h')).toBeTruthy()
    expect(rowOf('Sales app').querySelector('time')).toBeNull()
    expect(within(table).getAllByText(/^\d+ (s|min|h|d)/)).toHaveLength(1)
  })

  it('opens running apps and starts stopped ones from the row', async () => {
    const api = withApps({ 'POST /api/workspaces/sales-app/start': { body: ws('sales-app', 'Sales app', 'Pending', stepsAt(0, 'Starting')) } })
    renderApp('/apps')
    await listView()
    expect(within(rowOf('Research lab')).getByRole('link', { name: 'Open' }).getAttribute('href')).toBe('/u/alice/research-lab/')
    // An app opens in its own tab, leaving this page where it was.
    expect(within(rowOf('Research lab')).getByRole('link', { name: 'Open' }).getAttribute('target')).toBe('_blank')
    expect(within(rowOf('Research lab')).queryByRole('button', { name: 'Start' })).toBeNull()
    await userEvent.click(within(rowOf('Sales app')).getByRole('button', { name: 'Start' }))
    await waitFor(() => expect(api.count('POST', '/api/workspaces/sales-app/start')).toBe(1))
    const failed = rowOf('Churn dashboard')
    expect(within(failed).getByRole('button', { name: 'Stop retrying' })).toBeTruthy()
    expect(within(failed).queryByRole('link', { name: 'Open' })).toBeNull()
  })

  it('shows each card status as a named icon, not a text pill', async () => {
    const starting = ws('etl', 'ETL notebook', 'Starting', stepsAt(2, 'Starting'))
    const stopping = ws('report', 'Weekly report', 'Stopping', allReady())
    withApps({ 'GET /api/workspaces': { body: { items: [running, stopped, crashed, starting, stopping] } } })
    renderApp('/apps')
    await screen.findByRole('link', { name: 'Research lab' })
    const expected: Record<string, string> = {
      'Research lab': 'Running',
      'Sales app': 'Stopped',
      'Churn dashboard': 'Failed',
      'ETL notebook': 'Starting',
      'Weekly report': 'Stopping',
    }
    for (const [app, status] of Object.entries(expected)) {
      const card = cardOf(app)
      const icon = within(card).getByRole('img', { name: status })
      expect(icon.getAttribute('title')).toBe(status)
      expect(card.querySelector('.pill')).toBeNull()
    }
  })

  it('shows the app size on its card, and not its file', async () => {
    const custom = ws('plots', 'Plots', 'Stopped', allStopped(), { resources: { cpu: 0.5, memory: 2 ** 30 } })
    withApps({
      'GET /api/workspaces': { body: { items: [stopped, custom] } },
      'GET /api/sizes': { body: { items: sizes, custom: allowance } },
    })
    renderApp('/apps')
    await screen.findByRole('link', { name: 'Sales app' })
    await waitFor(() => expect(within(cardOf('Sales app')).getByText('1 CPU · 2 GB')).toBeTruthy())
    expect(within(cardOf('Plots')).getByText('0.5 CPU · 1 GB')).toBeTruthy()
    expect(cardOf('Sales app').textContent).not.toContain('sales/app.py')
  })

  it('shows a failed app reason under its name', async () => {
    withApps()
    renderApp('/apps')
    await listView()
    expect(within(rowOf('Churn dashboard')).getByText('App crashed on start')).toBeTruthy()
  })

  it('falls back to cards when storage throws', async () => {
    vi.spyOn(Storage.prototype, 'getItem').mockImplementation(() => {
      throw new Error('blocked')
    })
    vi.spyOn(Storage.prototype, 'setItem').mockImplementation(() => {
      throw new Error('blocked')
    })
    withApps()
    renderApp('/apps')
    expect((await screen.findByRole('button', { name: 'Cards' })).getAttribute('aria-pressed')).toBe('true')
    expect(await listView()).toBeTruthy()
  })

  it('shows the storage notice above the apps', async () => {
    withApps({ 'GET /api/storage': { body: storageView({ notices: [NOTICES.MigrationScheduled] as never }) } })
    renderApp('/apps')
    expect(await screen.findByText('Your files are moving')).toBeTruthy()
  })
})

describe('Start and stop from the apps list', () => {
  function card(name: string): HTMLElement {
    return screen.getByRole('link', { name }).closest('.acard') as HTMLElement
  }

  it('stops a running app from its card after asking, without opening the app', async () => {
    const api = withApps({ 'POST /api/workspaces/research-lab/stop': { body: ws('research-lab', 'Research lab', 'Stopping', allReady()) } })
    renderApp('/apps')
    await screen.findByRole('link', { name: 'Research lab' })
    await userEvent.click(within(card('Research lab')).getByRole('button', { name: 'Stop' }))
    expect(api.count('POST', '/api/workspaces/research-lab/stop')).toBe(0)
    const dialog = screen.getByRole('alertdialog', { name: 'Stop Research lab?' })
    await userEvent.click(within(dialog).getByRole('button', { name: 'Stop' }))
    await waitFor(() => expect(api.count('POST', '/api/workspaces/research-lab/stop')).toBe(1))
    expect(location()).toBe('/apps')
  })

  it('starts a stopped app from its card, and a failed one offers Stop retrying', async () => {
    const api = withApps({ 'POST /api/workspaces/sales-app/start': { body: ws('sales-app', 'Sales app', 'Pending', stepsAt(0, 'Starting')) } })
    renderApp('/apps')
    await screen.findByRole('link', { name: 'Sales app' })
    expect(within(card('Churn dashboard')).getByRole('button', { name: 'Stop retrying' })).toBeTruthy()
    await userEvent.click(within(card('Sales app')).getByRole('button', { name: 'Start' }))
    await waitFor(() => expect(api.count('POST', '/api/workspaces/sales-app/start')).toBe(1))
  })

  it('stops a running app from its row in the list view', async () => {
    const api = withApps({ 'POST /api/workspaces/research-lab/stop': { body: ws('research-lab', 'Research lab', 'Stopping', allReady()) } })
    renderApp('/apps')
    await listView()
    await userEvent.click(within(rowOf('Research lab')).getByRole('button', { name: 'Stop' }))
    await userEvent.click(within(screen.getByRole('alertdialog')).getByRole('button', { name: 'Stop' }))
    await waitFor(() => expect(api.count('POST', '/api/workspaces/research-lab/stop')).toBe(1))
  })
})

describe('the Apps page holds what Home used to', () => {
  const chatTpl = { ...templates[0], name: 'chat', displayName: 'pi chat', kind: 'chat', category: 'agents', hidden: true, sample: { title: 'Starter project', file: 'samples/pi', command: '' } }
  const chatApp = ws('pi-chat', 'pi chat', 'Running', allReady(), { kind: 'chat', template: 'chat' })

  it('heads the page with the running count and what needs attention, then the apps', async () => {
    withApps()
    renderApp('/apps')
    expect(await screen.findByText(/^1 app running\./)).toBeTruthy()
    const attn = await screen.findByRole('region', { name: 'Needs your attention' })
    expect(within(attn).getByText('Churn dashboard')).toBeTruthy()
    // The sidebar's Apps item counts it, so a failure is seen on sign-in.
    const nav = screen.getByRole('navigation', { name: 'Main' })
    expect(within(nav).getByRole('link', { name: 'Apps, 1 waiting' })).toBeTruthy()
  })

  it('shows Try a sample after the apps, and first of all while there are none', async () => {
    withApps()
    const { unmount } = renderApp('/apps')
    const samples = await screen.findByRole('region', { name: 'Try a sample' })
    const apps = await screen.findByText('Research lab')
    expect(apps.compareDocumentPosition(samples) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
    unmount()
    withApps({ 'GET /api/workspaces': { body: { items: [] } }, 'GET /api/shared': { body: { items: [] } } })
    renderApp('/apps')
    const first = await screen.findByRole('region', { name: 'Try a sample' })
    const head = screen.getByRole('heading', { level: 1, name: 'Apps' })
    expect(head.compareDocumentPosition(first) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
  })

  it('offers no sample of the hidden chat template, and no Open for a chat app', async () => {
    withApps({ 'GET /api/workspaces': { body: { items: [running, chatApp] } }, 'GET /api/templates': { body: { items: [...templates, chatTpl] } } })
    renderApp('/apps')
    const samples = await screen.findByRole('region', { name: 'Try a sample' })
    expect(within(samples).queryByText('pi chat')).toBeNull()
    const chat = cardOf('pi chat')
    expect(within(chat).queryByRole('link', { name: /Open/ })).toBeNull()
    expect(within(cardOf('Research lab')).getByRole('link', { name: /Open/ })).toBeTruthy()
  })

  it('leaves the hidden chat template out of the template list and New app', async () => {
    withApps({ 'GET /api/templates': { body: { items: [...templates, chatTpl] } } })
    const { unmount } = renderApp('/templates')
    await screen.findByText('JupyterLab')
    expect(screen.queryByText('pi chat')).toBeNull()
    unmount()
    renderApp('/apps/new')
    await screen.findByText('JupyterLab')
    expect(screen.queryByText('pi chat')).toBeNull()
  })
})

// Moved with the page from the old Home.
describe('the Apps page keeps up with its apps', () => {
  const starting = ws('sales-app', 'Sales app', 'Starting', stepsAt(2, 'Starting'))
  const pulled = ws('model', 'Model trainer', 'Failed', stepsAt(2, 'ImagePullFailed'))
  const queued = ws('report', 'Weekly report', 'Starting', stepsAt(0, 'NoCapacity'))
  const homeBusy = ws('etl', 'ETL notebook', 'Starting', stepsAt(1, 'HomeBusy'))

  afterEach(() => vi.useRealTimers())

  it('shows two items that need attention and the rest behind Show N more', async () => {
    withApps({ 'GET /api/workspaces': { body: { items: [running, crashed, pulled, queued, homeBusy] } } })
    renderApp('/apps')
    const attn = await screen.findByRole('region', { name: 'Needs your attention' })
    expect(within(attn).getByText('App crashed on start')).toBeTruthy()
    expect(within(attn).getByText('Image cannot be downloaded')).toBeTruthy()
    expect(within(attn).queryByText('No machine has room')).toBeNull()
    await userEvent.click(within(attn).getByRole('button', { name: 'Show 2 more items' }))
    expect(within(attn).getByRole('button', { name: 'Hide 2 items' })).toBeTruthy()
    expect(within(attn).getByText('No machine has room')).toBeTruthy()
    expect(within(attn).getByText('Home folder is busy')).toBeTruthy()
    expect(within(attn).queryByText('Research lab')).toBeNull()
  })

  it('polls every 2 s while an app is starting and stops once none is', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true })
    const api = withApps({
      'GET /api/workspaces': [{ body: { items: [starting] } }, { body: { items: [{ ...starting, phase: 'Running', steps: allReady() }] } }],
    })
    renderApp('/apps')
    await screen.findByRole('img', { name: 'Starting' })
    const first = api.count('GET', '/api/workspaces')
    await act(() => vi.advanceTimersByTimeAsync(2000))
    await waitFor(() => expect(screen.getByRole('img', { name: 'Running' })).toBeTruthy())
    expect(api.count('GET', '/api/workspaces')).toBe(first + 1)
    await act(() => vi.advanceTimersByTimeAsync(6000))
    expect(api.count('GET', '/api/workspaces')).toBe(first + 1)
  })

  it('sends the person to sign in when the session ends during polling', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true })
    withApps({ 'GET /api/workspaces': [{ body: { items: [starting] } }, { status: 401, body: { title: 'Sign in required', status: 401 } }] })
    renderApp('/apps')
    await screen.findByText('Sales app')
    await act(() => vi.advanceTimersByTimeAsync(2000))
    await waitFor(() => expect(location()).toBe('/login?next=%2Fapps'))
    expect(screen.getByText('Your session ended. Sign in again.')).toBeTruthy()
  })

  it.each([
    ['answers 204', { status: 204 }],
    ['answers 401', { status: 401, body: { title: 'Sign in required', status: 401 } }],
  ])('signs out to the sign-in page when logout %s, without saying the session ended', async (_, logout) => {
    const api = withApps({ 'POST /api/auth/logout': logout })
    renderApp('/apps')
    await screen.findByText('Research lab')
    await userEvent.click(screen.getByRole('button', { name: /^Account: / }))
    await userEvent.click(screen.getByRole('menuitem', { name: 'Sign out' }))
    await waitFor(() => expect(location()).toBe('/login?signedOut=1'))
    expect(api.count('POST', '/api/auth/logout')).toBe(1)
    expect(screen.queryByText('Your session ended. Sign in again.')).toBeNull()
  })
})
