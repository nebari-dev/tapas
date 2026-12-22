import { screen, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { location, mockApi, renderApp } from '../../test/api'
import { me, plan } from '../../test/fixtures'

const hoursAgo = (h: number) => new Date(Date.now() - h * 3_600_000).toISOString()

// Local noon, so a few hours ago is still Today wherever and whenever the tests run.
beforeEach(() => {
  vi.useFakeTimers({ toFake: ['Date'] })
  vi.setSystemTime(new Date(2026, 11, 16, 12))
})
afterEach(() => vi.useRealTimers())

function api(pending: unknown[] = [], more: Record<string, unknown> = {}) {
  mockApi({
    'GET /api/me': { body: me },
    'GET /api/plans': (call) => ({
      body: call.path.includes('state=decided')
          ? [plan({ id: 'd1', state: 'rejected', createdAt: hoursAgo(3), decidedAt: hoursAgo(2), requestedBy: { person: 'bo', personName: 'Bo Diaz' } })]
          : pending,
    }),
    'GET /api/workspaces': { body: { items: [] } },
    'GET /api/jobs': { body: { items: [{ name: 'brief', displayName: 'Daily brief', engine: 'workflow', source: '', template: 'workflow', phase: 'Ready', nextRuns: [], recent: [] }] } },
    'GET /api/job-runs': {
      body: { items: [{ job: 'brief', moreScheduled: false, scheduled: [], runs: [{ id: 'r1', trigger: 'schedule', outcome: 'Succeeded', finishTime: hoursAgo(1), outputs: ['a.html'] }] }] },
    },
    'GET /api/jobs/brief': { body: { name: 'brief', displayName: 'Daily brief' } },
    'GET /api/jobs/brief/runs/r1/agent': { body: { messages: [] } },
    'GET /api/shared': {
      body: { items: [{ name: 'deals', displayName: 'Deal tracker', kind: 'streamlit', template: 'streamlit', phase: 'Stopped', url: '/u/ana/deals/', owner: { id: 'ana', displayName: 'Ana Lima' }, via: 'user', createdAt: hoursAgo(50) }] },
    },
    ...more,
  } as Parameters<typeof mockApi>[0])
}

describe('Activity', () => {
  it('lists the last 30 days by day, newest first, and filters by kind', async () => {
    api()
    renderApp('/activity')
    const feed = await screen.findByRole('region', { name: 'Last 30 days' })
    await within(feed).findByText('Daily brief')
    const titles = () => within(feed).getAllByRole('link').map((a) => a.textContent)
    expect(titles()).toEqual(['Daily brief', 'Declined: Restart the sales-app app', 'Deal tracker'])
    expect(within(feed).getByText('Finished with 1 file.')).toBeTruthy()
    expect(within(feed).getByText('Asked by Bo Diaz.')).toBeTruthy()
    expect(within(feed).getByRole('heading', { level: 3, name: 'Today' })).toBeTruthy()

    await userEvent.click(screen.getByRole('radio', { name: 'Shared' }))
    expect(titles()).toEqual(['Deal tracker'])
    expect(location()).toContain('show=shared')
  })

  it('opens on the kind named in the address', async () => {
    api()
    renderApp('/activity?show=approval')
    const feed = await screen.findByRole('region', { name: 'Last 30 days' })
    await within(feed).findByText(/^Declined:/)
    expect(within(feed).queryByText('Daily brief')).toBeNull()
  })

  it('keeps approvals that wait on the person at the top whatever the filter', async () => {
    api([plan({ id: 'p9', createdAt: hoursAgo(1) })])
    renderApp('/activity?show=shared')
    const waiting = await screen.findByRole('region', { name: 'Waiting on you' })
    expect(await within(waiting).findByRole('article')).toBeTruthy()
    const regions = screen.getAllByRole('region').map((r) => r.getAttribute('aria-labelledby') && r.querySelector('h2')?.textContent)
    expect(regions.indexOf('Waiting on you')).toBeLessThan(regions.indexOf('Last 30 days'))
  })

  it('searches what waits and what happened, in two groups with counts, as Apps does', async () => {
    api([plan({ id: 'p9', createdAt: hoursAgo(1) })])
    renderApp('/activity')
    await screen.findByText('Daily brief')
    await userEvent.type(screen.getByRole('searchbox', { name: 'Search activity' }), 'sales')
    // The pending plan restarts sales-app and the decided one did too; the run and the shared app do not match.
    expect(screen.getByText('2 items match “sales”', { selector: '[role=status]' })).toBeTruthy()
    const groups = screen.getAllByRole('heading', { level: 2 }).map((h) => h.textContent)
    expect(groups).toEqual(expect.arrayContaining(['Waiting on you1', 'Last 30 days1']))
    expect(screen.queryByText('Daily brief')).toBeNull()

    await userEvent.clear(screen.getByRole('searchbox', { name: 'Search activity' }))
    await userEvent.type(screen.getByRole('searchbox', { name: 'Search activity' }), 'nothing like it')
    expect(screen.getByRole('heading', { name: 'Nothing for “nothing like it” in the last 30 days' })).toBeTruthy()
    expect(screen.getByRole('link', { name: 'See your workflows' }).getAttribute('href')).toBe('/jobs')
  })

  it('finds the people an update is about', async () => {
    api()
    renderApp('/activity')
    await screen.findByText('Daily brief')
    await userEvent.type(screen.getByRole('searchbox', { name: 'Search activity' }), 'ana')
    expect(screen.getByText('Deal tracker')).toBeTruthy()
    expect(screen.queryByText('Daily brief')).toBeNull()
  })

  it('says when part of the activity could not be read, and shows the rest', async () => {
    api([], { 'GET /api/shared': { status: 403, body: { title: 'Not allowed' } } })
    renderApp('/activity')
    const feed = await screen.findByRole('region', { name: 'Last 30 days' })
    expect(await within(feed).findByText('Daily brief')).toBeTruthy()
    expect(within(feed).getByText(/^Some activity could not be read/)).toBeTruthy()
    expect(within(feed).queryByText('Nothing happened in the last 30 days.')).toBeNull()
  })

  it("says when a workflow's older runs are no longer kept", async () => {
    api([], {
      'GET /api/job-runs': {
        body: { items: [{ job: 'brief', moreScheduled: false, scheduled: [], runsFrom: hoursAgo(5), runs: [{ id: 'r1', trigger: 'schedule', outcome: 'Succeeded', finishTime: hoursAgo(1), outputs: ['a.html'] }] }] },
      },
    })
    renderApp('/activity')
    const feed = await screen.findByRole('region', { name: 'Last 30 days' })
    expect(await within(feed).findByText('Older runs of Daily brief are no longer kept: a workflow keeps only its newest runs.')).toBeTruthy()
  })

  it('does not make each day a landmark', async () => {
    api()
    renderApp('/activity')
    const feed = await screen.findByRole('region', { name: 'Last 30 days' })
    await within(feed).findByText('Daily brief')
    expect(screen.queryByRole('region', { name: 'Today' })).toBeNull()
  })
})
