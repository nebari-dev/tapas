import { screen, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { describe, expect, it } from 'vitest'
import { location, mockApi, renderApp } from '../../test/api'
import { me, plan } from '../../test/fixtures'

const hoursAgo = (h: number) => new Date(Date.now() - h * 3_600_000).toISOString()

function api() {
  mockApi({
    'GET /api/me': { body: me },
    'GET /api/plans': (call) => ({
      body: call.path.includes('state=decided')
          ? [plan({ id: 'd1', state: 'rejected', createdAt: hoursAgo(3), decidedAt: hoursAgo(2), requestedBy: { person: 'bo', personName: 'Bo Diaz' } })]
          : [],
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
  })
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

    await userEvent.click(within(feed).getByRole('radio', { name: 'Shared' }))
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
})
