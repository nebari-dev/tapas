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

function cardOf(name: string): HTMLElement {
  return screen.getByRole('link', { name }).closest('.acard') as HTMLElement
}

describe('Apps', () => {
  it('offers Open or Start on an own card and nothing else; Stop and Delete are on the app page', async () => {
    withApps()
    renderApp('/apps')
    await screen.findByRole('link', { name: 'Research lab' })
    expect(within(cardOf('Research lab')).getByRole('link', { name: /Open/ })).toBeTruthy()
    expect(within(cardOf('Research lab')).queryAllByRole('button')).toHaveLength(0)
    expect(within(cardOf('Sales app')).getAllByRole('button').map((b) => b.textContent)).toEqual(['Start'])
    expect(within(cardOf('Churn dashboard')).queryAllByRole('button')).toHaveLength(0)
    expect(screen.queryByRole('button', { name: /^Delete / })).toBeNull()
  })

  it('has no cards and list switch, and no table', async () => {
    withApps()
    renderApp('/apps')
    await screen.findByRole('link', { name: 'Research lab' })
    expect(screen.queryByRole('button', { name: 'List' })).toBeNull()
    expect(screen.queryByRole('table')).toBeNull()
  })

  it('opens on Yours, and Discover is kept in the address', async () => {
    withApps()
    renderApp('/apps')
    await screen.findByRole('link', { name: 'Research lab' })
    const tabs = within(screen.getByRole('tablist', { name: 'Apps' }))
    expect(tabs.getByRole('tab', { name: 'Yours' }).getAttribute('aria-selected')).toBe('true')
    await userEvent.click(tabs.getByRole('tab', { name: 'Discover' }))
    expect(location()).toBe('/apps?tab=discover')
    expect(screen.queryByRole('link', { name: 'Research lab' })).toBeNull()
    expect(await screen.findByRole('region', { name: 'Samples' })).toBeTruthy()
    expect(screen.queryByRole('region', { name: 'Needs your attention' })).toBeNull()
  })

  it('searches the apps by name, type and prompt, and says when nothing matches', async () => {
    withApps()
    renderApp('/apps')
    await screen.findByRole('link', { name: 'Research lab' })
    const box = screen.getByRole('searchbox', { name: 'Search apps' })
    await userEvent.type(box, 'jupyter')
    const yours = within(screen.getByRole('region', { name: /^Yours/ }))
    expect(yours.getByRole('link', { name: 'Research lab' })).toBeTruthy()
    expect(yours.queryByRole('link', { name: 'Sales app' })).toBeNull()
    expect(screen.queryByRole('tablist')).toBeNull()
    await userEvent.clear(box)
    await userEvent.type(box, 'zzz')
    expect(screen.getByRole('heading', { name: 'Nothing for “zzz” yet' })).toBeTruthy()
    expect(screen.getByText('No apps match “zzz”')).toBeTruthy()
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

  it('lets an admin start and delete a stopped shared app from its card, naming its owner', async () => {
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

  it('offers someone who is not an admin only Open on a shared app', async () => {
    mockApi({
      'GET /api/me': { body: me },
      'GET /api/workspaces': { body: { items: [] } },
      'GET /api/templates': { body: { items: templates } },
      'GET /api/shared': { body: { items: [carols('Stopped'), { ...carols('Running'), name: 'kpis', displayName: 'KPIs' }] } },
    })
    renderApp('/apps')
    await screen.findByText('Sales')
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

  it('sends New app to a new chat where chat is on, and /new there too', async () => {
    mockApi({ 'GET /api/me': { body: me }, 'GET /api/workspaces': { body: { items: [] } }, 'GET /api/chat/status': { body: { enabled: true, template: 'chat' } } })
    renderApp('/apps')
    const heading = await screen.findByRole('heading', { name: 'No apps yet' })
    const first = within(heading.closest('.empty-state') as HTMLElement).getByRole('link', { name: 'Create your first app' })
    await waitFor(() => expect(first.getAttribute('href')).toBe('/chat'))
    await userEvent.click(screen.getByRole('button', { name: 'New app' }))
    expect(location()).toBe('/chat')
  })

  it('goes from /new to a new chat', async () => {
    mockApi({ 'GET /api/me': { body: me }, 'GET /api/workspaces': { body: { items: [] } }, 'GET /api/chat/status': { body: { enabled: true, template: 'chat' } } })
    renderApp('/new')
    await waitFor(() => expect(location()).toBe('/chat'))
  })

  it('shows an empty state that leads to creating the first app', async () => {
    mockApi({ 'GET /api/me': { body: me }, 'GET /api/workspaces': { body: { items: [] } } })
    renderApp('/apps')
    const heading = await screen.findByRole('heading', { name: 'No apps yet' })
    const empty = heading.closest('.empty-state') as HTMLElement
    expect(within(empty).getByText('Start JupyterLab, VS Code or a Streamlit app in a few clicks. Apps you create show up here.')).toBeTruthy()
    expect(within(empty).getByRole('link', { name: 'Create your first app' }).getAttribute('href')).toBe('/apps/new')
  })

  it('shows an agent app\'s prompt on its card, whole in its tooltip, instead of its type', async () => {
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
    const own = cardOf('Streamlit app to explore stock prices')
    const line = within(own).getByText(prompt)
    expect(line.getAttribute('title')).toBe(prompt)
    const shared = screen.getByText('Track the team KPIs')
    expect(shared.getAttribute('title')).toBe('Track the team KPIs')
    expect(within(own).queryByText('Claude Code')).toBeNull()
    await waitFor(() => expect(within(cardOf('Sales app')).getByText('Streamlit')).toBeTruthy())
    expect(within(cardOf('Sales app')).queryByTitle(prompt)).toBeNull()
  })

  it('shows how long a running app has been up on its card, and nothing for a stopped one', async () => {
    const ready = new Date(Date.now() - (3 * 86400 + 4 * 3600 + 60) * 1000).toISOString()
    const up = { ...running, steps: withSince(allReady(), ready, [0, 0, 0, 0, 0]) }
    withApps({ 'GET /api/workspaces': { body: { items: [up, stopped] } } })
    renderApp('/apps')
    expect(await screen.findByText('3 d 4 h')).toBeTruthy()
    expect(within(cardOf('Research lab')).getByText('3 d 4 h')).toBeTruthy()
    expect(cardOf('Sales app').querySelector('time')).toBeNull()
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

  it('shows neither the app size nor its file on its card', async () => {
    withApps({
      'GET /api/workspaces': { body: { items: [stopped] } },
      'GET /api/sizes': { body: { items: sizes, custom: allowance } },
    })
    renderApp('/apps')
    await screen.findByRole('link', { name: 'Sales app' })
    await waitFor(() => expect(within(cardOf('Sales app')).getByText('Streamlit')).toBeTruthy())
    expect(cardOf('Sales app').textContent).not.toContain('CPU')
    expect(cardOf('Sales app').textContent).not.toContain('sales/app.py')
  })

  it('shows a failed app reason on its card', async () => {
    withApps()
    renderApp('/apps')
    await screen.findByRole('link', { name: 'Churn dashboard' })
    expect(within(cardOf('Churn dashboard')).getByText('App crashed on start')).toBeTruthy()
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

  it('opens a running app in its own tab from its card', async () => {
    withApps()
    renderApp('/apps')
    await screen.findByRole('link', { name: 'Research lab' })
    const open = within(card('Research lab')).getByRole('link', { name: /Open/ })
    expect(open.getAttribute('href')).toBe('/u/alice/research-lab/')
    // An app opens in its own tab, leaving this page where it was.
    expect(open.getAttribute('target')).toBe('_blank')
  })

  it('starts a stopped app from its card', async () => {
    const api = withApps({ 'POST /api/workspaces/sales-app/start': { body: ws('sales-app', 'Sales app', 'Pending', stepsAt(0, 'Starting')) } })
    renderApp('/apps')
    await screen.findByRole('link', { name: 'Sales app' })
    await userEvent.click(within(card('Sales app')).getByRole('button', { name: 'Start' }))
    await waitFor(() => expect(api.count('POST', '/api/workspaces/sales-app/start')).toBe(1))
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

  it('keeps the samples off Yours; they are on Discover', async () => {
    withApps()
    renderApp('/apps')
    await screen.findByText('Research lab')
    expect(screen.queryByRole('region', { name: 'Try a sample' })).toBeNull()
    expect(screen.queryByRole('region', { name: 'Samples' })).toBeNull()
  })

  it('offers no sample of the hidden chat template, and no Open for a chat app', async () => {
    withApps({ 'GET /api/workspaces': { body: { items: [running, chatApp] } }, 'GET /api/templates': { body: { items: [...templates, chatTpl] } } })
    renderApp('/apps')
    await screen.findByText('Research lab')
    const chat = cardOf('pi chat')
    expect(within(chat).queryByRole('link', { name: /Open/ })).toBeNull()
    expect(within(cardOf('Research lab')).getByRole('link', { name: /Open/ })).toBeTruthy()
    await userEvent.click(screen.getByRole('tab', { name: 'Discover' }))
    const samples = await screen.findByRole('region', { name: 'Samples' })
    expect(within(samples).queryByText('pi chat')).toBeNull()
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
    expect(await screen.findByText('Your session ended. Sign in again.')).toBeTruthy()
  })

  it.each([
    ['answers 204', { status: 204 }],
    ['answers 401', { status: 401, body: { title: 'Sign in required', status: 401 } }],
  ])('signs out to the sign-in page when logout %s, without saying the session ended', async (_, logout) => {
    const api = withApps({ 'POST /api/auth/logout': logout })
    renderApp('/apps')
    await screen.findByText('Research lab')
    await userEvent.click(screen.getByRole('button', { name: /^Account: / }))
    await userEvent.click(await screen.findByRole('menuitem', { name: 'Sign out' }))
    await waitFor(() => expect(location()).toBe('/login?signedOut=1'))
    expect(api.count('POST', '/api/auth/logout')).toBe(1)
    expect(screen.queryByText('Your session ended. Sign in again.')).toBeNull()
  })
})
