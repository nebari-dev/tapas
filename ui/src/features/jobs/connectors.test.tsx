import { screen, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { mockApi, renderApp } from '../../test/api'
import { engines, me, sizes, weeklyDetail, weeklyView } from '../../test/fixtures'

afterEach(() => {
  vi.unstubAllGlobals()
})

const chatGrant = { connector: 'chat', name: 'Team chat', tools: ['list_channels', 'search'], status: 'active' }
const docsGrant = { connector: 'docs', name: 'Docs', tools: ['read_page'], status: 'needs_reauth' }

const myChat = {
  id: 'c-1',
  catalogId: '',
  slug: 'chat',
  name: 'Team chat',
  connected: true,
  status: 'active',
  connectUrl: 'https://tapas.example.org/settings/connections',
  tools: [
    { name: 'chat__list_channels', mode: 'read' },
    { name: 'chat__search', mode: 'read' },
    { name: 'chat__post_message', mode: 'write' },
  ],
}
const myTickets = { ...myChat, id: 'c-2', slug: 'tickets', name: 'Tickets', tools: [{ name: 'tickets__list', mode: 'read' }] }
const myWiki = { ...myChat, id: 'c-3', slug: 'wiki', name: 'Wiki', connected: false, status: undefined, tools: [{ name: 'wiki__find', mode: 'read' }] }

function base(detail: object, extra: Record<string, unknown> = {}) {
  return mockApi({
    'GET /api/me': { body: me },
    'GET /api/engines': { body: { items: engines } },
    'GET /api/sizes': { body: { items: sizes } },
    'GET /api/jobs': { body: { items: [weeklyView] } },
    'GET /api/jobs/weekly-report': { body: { ...weeklyDetail, ...detail } },
    ...extra,
  })
}

const section = async () => (await screen.findByRole('region', { name: 'Connectors' })) as HTMLElement

describe('Job page connectors', () => {
  it('lists each granted connector with its tools and its connection', async () => {
    base({ connectors: [chatGrant, docsGrant] })
    renderApp('/jobs/weekly-report')
    const s = await section()
    const chat = within(s).getByRole('listitem', { name: 'Team chat' })
    expect(within(chat).getByText('list_channels, search')).toBeTruthy()
    expect(within(chat).getByText('Connected')).toBeTruthy()
    const docs = within(s).getByRole('listitem', { name: 'Docs' })
    expect(within(docs).getByText('Needs reconnecting')).toBeTruthy()
  })

  it('warns when a granted connector is not usable, with a link to reconnect', async () => {
    base({ connectors: [chatGrant, { ...docsGrant, status: 'not_connected' }] })
    renderApp('/jobs/weekly-report')
    const warn = await screen.findByRole('status', { name: /Docs is not connected/ })
    expect(within(warn).getByText(/Runs that call it fail/)).toBeTruthy()
    expect(within(warn).getByRole('link', { name: 'Reconnect' }).getAttribute('href')).toBe('/settings/connections')
  })

  it('shows no warning when every connector is connected', async () => {
    base({ connectors: [chatGrant] })
    renderApp('/jobs/weekly-report')
    await section()
    expect(screen.queryByRole('link', { name: 'Reconnect' })).toBeNull()
  })

  it('says when the job may call no connector', async () => {
    base({ connectors: null })
    renderApp('/jobs/weekly-report')
    expect(within(await section()).getByText('None')).toBeTruthy()
  })
})

describe('Job page run connector calls', () => {
  const failed = {
    id: 'run-9',
    trigger: 'schedule',
    outcome: 'Failed',
    reason: 'ConnectorNotConnected',
    title: 'Connected account needed',
    startTime: '2026-10-26T05:00:00Z',
    finishTime: '2026-10-26T05:01:00Z',
    outputs: [],
    connectorCalls: [
      { connector: 'chat', tool: 'search', outcome: 'ok', calls: 3 },
      { connector: 'docs', tool: 'read_page', outcome: 'not_connected', calls: 1 },
    ],
  }

  it('lists the tools each run called with counts, and marks calls that found no connection', async () => {
    base({ connectors: [chatGrant, { ...docsGrant, status: 'not_connected' }], runs: [failed] })
    renderApp('/jobs/weekly-report')
    const calls = await screen.findByRole('list', { name: 'Connector calls' })
    const items = within(calls).getAllByRole('listitem')
    expect(items.map((i) => i.textContent)).toEqual(['Team chat search: 3 calls', 'Docs read_page: 1 call, not connected'])
    expect(items[1].className).toContain('errmsg')
  })

  it('offers Reconnect on a run that failed for a missing connection', async () => {
    base({ connectors: [chatGrant], runs: [failed] })
    renderApp('/jobs/weekly-report')
    const row = (await screen.findByText('Connected account needed')).closest('tr') as HTMLElement
    expect(within(row).getByRole('link', { name: 'Reconnect' }).getAttribute('href')).toBe('/settings/connections')
  })

  it('offers Reconnect in the problem of a job whose last run found no connection', async () => {
    const problem = { reason: 'ConnectorNotConnected', title: 'Connected account needed', what: 'w', todo: 't', blame: 'b', who: 'x' }
    base({ connectors: [chatGrant], runs: [failed], lastRun: failed, problem })
    renderApp('/jobs/weekly-report')
    const alert = await screen.findByRole('alert')
    expect(within(alert).getByRole('link', { name: 'Reconnect' }).getAttribute('href')).toBe('/settings/connections')
  })

  it('lists no calls for a run that made none', async () => {
    base({ connectors: [chatGrant] })
    renderApp('/jobs/weekly-report')
    await section()
    expect(screen.queryByRole('list', { name: 'Connector calls' })).toBeNull()
  })
})

describe('Job page connector grant', () => {
  it('changes the grant to read tools of connected connectors', async () => {
    const api = base(
      { connectors: [chatGrant] },
      {
        'GET /api/connectors': { body: { items: [myChat, myTickets, myWiki] } },
        'PUT /api/jobs/weekly-report/connectors': {
          body: { ...weeklyDetail, connectors: [{ ...chatGrant, tools: ['search'] }, { connector: 'tickets', name: 'Tickets', tools: ['list'], status: 'active' }] },
        },
      },
    )
    renderApp('/jobs/weekly-report')
    await userEvent.click(within(await section()).getByRole('button', { name: 'Change connectors' }))
    const chat = await screen.findByRole('group', { name: 'Team chat' })
    expect((within(chat).getByRole('checkbox', { name: 'search' }) as HTMLInputElement).checked).toBe(true)
    // Write tools never run from a job, and a connector not connected cannot be picked.
    expect(within(chat).queryByRole('checkbox', { name: 'post_message' })).toBeNull()
    expect(screen.queryByRole('group', { name: 'Wiki' })).toBeNull()
    await userEvent.click(within(chat).getByRole('checkbox', { name: 'list_channels' }))
    await userEvent.click(within(screen.getByRole('group', { name: 'Tickets' })).getByRole('checkbox', { name: 'list' }))
    await userEvent.click(screen.getByRole('button', { name: 'Save connectors' }))
    expect(await within(await section()).findByRole('listitem', { name: 'Tickets' })).toBeTruthy()
    expect(api.calls.find((c) => c.method === 'PUT')?.body).toEqual({
      connectors: [
        { connector: 'chat', tools: ['search'] },
        { connector: 'tickets', tools: ['list'] },
      ],
    })
    expect(screen.queryByRole('button', { name: 'Save connectors' })).toBeNull()
  })

  it('shows why the grant was not saved', async () => {
    base(
      { connectors: [chatGrant] },
      {
        'GET /api/connectors': { body: { items: [myChat] } },
        'PUT /api/jobs/weekly-report/connectors': { status: 403, body: { status: 403, title: 'Only the job owner can change its connectors.' } },
      },
    )
    renderApp('/jobs/weekly-report')
    await userEvent.click(within(await section()).getByRole('button', { name: 'Change connectors' }))
    await userEvent.click(within(await screen.findByRole('group', { name: 'Team chat' })).getByRole('checkbox', { name: 'search' }))
    await userEvent.click(screen.getByRole('button', { name: 'Save connectors' }))
    expect(await screen.findByText('Only the job owner can change its connectors.')).toBeTruthy()
  })
})
