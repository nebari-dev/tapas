import { screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { location, mockApi, renderApp } from '../../test/api'
import { engines, me, weeklyDetail } from '../../test/fixtures'
import { choose } from '../../test/select'

afterEach(() => vi.unstubAllGlobals())

const workflow = {
  id: 'w-1',
  name: 'weekly-report',
  displayName: 'Weekly report',
  description: 'Sums the week by region.',
  publisher: 'bob-bbbbbbbb',
  latest: 2,
  updatedAt: '2026-12-10T09:00:00Z',
}
const versions = [
  { version: 2, notes: 'Adds totals', publishedAt: '2026-12-10T09:00:00Z', template: 'lab', engine: 'papermill', sourceName: 'report.ipynb' },
  { version: 1, notes: '', publishedAt: '2026-12-01T09:00:00Z', template: 'lab', engine: 'papermill', sourceName: 'report.ipynb' },
]
const installed = { ...weeklyDetail, installed: { workflow: 'w-1', version: 1 } }

function base(extra: Record<string, unknown> = {}) {
  return mockApi({
    'GET /api/me': { body: me },
    'GET /api/engines': { body: { items: engines } },
    'GET /api/jobs': { body: { items: [] } },
    'GET /api/workflows': { body: { items: [workflow] } },
    'GET /api/workflows/w-1': { body: { ...workflow, versions } },
    ...extra,
  })
}

describe('Shared workflows', () => {
  it('shows the file and who runs it before installing, then opens the copy', async () => {
    const api = base({
      'GET /api/workflows/w-1/versions/2': { body: { ...versions[0], source: 'print("totals")' } },
      'POST /api/workflows/w-1/install': { status: 201, body: installed },
      'GET /api/jobs/weekly-report': { body: installed },
    })
    renderApp('/jobs')
    await userEvent.click(await screen.findByRole('link', { name: 'Shared workflows' }))
    const row = (await screen.findByText('Weekly report')).closest('li') as HTMLElement
    expect(within(row).getByText('Sums the week by region.')).toBeTruthy()
    await userEvent.click(within(row).getByRole('button', { name: 'Install' }))
    const dialog = await screen.findByRole('alertdialog', { name: 'Install Weekly report?' })
    expect(await within(dialog).findByText('print("totals")')).toBeTruthy()
    expect(within(dialog).getByText(/runs as you/)).toBeTruthy()
    await userEvent.click(within(dialog).getByRole('button', { name: 'Install version 2' }))
    await waitFor(() => expect(location()).toBe('/jobs/weekly-report'))
    expect(api.calls.find((c) => c.method === 'POST' && c.path === '/api/workflows/w-1/install')?.body).toEqual({ version: 2 })
  })

  it('is not offered while sharing is off', async () => {
    base({
      'GET /api/workflows': { status: 404, body: { title: 'Sharing workflows is not turned on on this install.' } },
      'GET /api/jobs/weekly-report': { body: weeklyDetail },
    })
    renderApp('/jobs/weekly-report')
    expect(await screen.findByRole('heading', { name: weeklyDetail.displayName })).toBeTruthy()
    await waitFor(() => expect(screen.queryByRole('button', { name: 'Publish' })).toBeNull())
    expect(screen.queryByRole('link', { name: 'Shared workflows' })).toBeNull()
  })
})

describe('Job page: sharing', () => {
  it('publishes the job with what it does and what changed', async () => {
    const api = base({
      'GET /api/jobs/weekly-report': { body: weeklyDetail },
      'POST /api/jobs/weekly-report/publish': { status: 201, body: { ...workflow, latest: 3 } },
    })
    renderApp('/jobs/weekly-report')
    await userEvent.click(await screen.findByRole('button', { name: 'Publish' }))
    const dialog = await screen.findByRole('alertdialog', { name: `Publish ${weeklyDetail.displayName}?` })
    expect(within(dialog).getByText(/never its variables or secrets/)).toBeTruthy()
    await userEvent.type(within(dialog).getByLabelText('What it does'), 'Sums the week.')
    await userEvent.type(within(dialog).getByLabelText('What changed'), 'Adds totals')
    await userEvent.click(within(dialog).getByRole('button', { name: 'Publish' }))
    expect(await screen.findByText('Published as version 3.')).toBeTruthy()
    expect(api.calls.find((c) => c.method === 'POST' && c.path === '/api/jobs/weekly-report/publish')?.body).toEqual({
      description: 'Sums the week.',
      notes: 'Adds totals',
    })
  })

  it('moves an installed copy to the version its owner picks', async () => {
    const api = base({
      'GET /api/jobs/weekly-report': { body: installed },
      'PUT /api/jobs/weekly-report/workflow-version': { body: { ...installed, installed: { workflow: 'w-1', version: 2 } } },
    })
    renderApp('/jobs/weekly-report')
    const card = await screen.findByRole('region', { name: 'Installed workflow' })
    expect(await within(card).findByText(/Weekly report, version 1, published by bob-bbbbbbbb/)).toBeTruthy()
    expect(within(card).getByText('Version 2 is out.')).toBeTruthy()
    await choose(within(card).getByLabelText('Version'), 'Version 2: Adds totals')
    await userEvent.click(within(card).getByRole('button', { name: 'Run this version' }))
    await waitFor(() =>
      expect(api.calls.find((c) => c.method === 'PUT' && c.path === '/api/jobs/weekly-report/workflow-version')?.body).toEqual({ version: 2 }),
    )
  })
})

describe('Withdrawing a workflow', () => {
  it('lets its publisher withdraw it from Shared workflows', async () => {
    const api = base({
      'GET /api/workflows': { body: { items: [{ ...workflow, publisher: me.id }] } },
      'DELETE /api/workflows/w-1': { status: 204 },
    })
    renderApp('/jobs/shared')
    const row = (await screen.findByText('Weekly report')).closest('li') as HTMLElement
    await userEvent.click(within(row).getByRole('button', { name: 'Withdraw' }))
    const dialog = await screen.findByRole('alertdialog', { name: 'Withdraw Weekly report?' })
    expect(within(dialog).getByText(/Copies already installed stay/)).toBeTruthy()
    await userEvent.click(within(dialog).getByRole('button', { name: 'Withdraw' }))
    await waitFor(() => expect(api.count('DELETE', '/api/workflows/w-1')).toBe(1))
  })

  it('offers no Withdraw on what others published', async () => {
    base()
    renderApp('/jobs/shared')
    const row = (await screen.findByText('Weekly report')).closest('li') as HTMLElement
    expect(within(row).queryByRole('button', { name: 'Withdraw' })).toBeNull()
  })

  it('tells the owner of a copy that its workflow was withdrawn', async () => {
    base({
      'GET /api/jobs/weekly-report': { body: installed },
      'GET /api/workflows/w-1': { status: 404, body: { title: 'No workflow or version with that id.' } },
    })
    renderApp('/jobs/weekly-report')
    const card = await screen.findByRole('region', { name: 'Installed workflow' })
    expect(await within(card).findByText('Its publisher withdrew this workflow. Your copy keeps running version 1.')).toBeTruthy()
  })
})
