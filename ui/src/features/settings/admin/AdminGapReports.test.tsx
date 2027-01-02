import { screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, describe, expect, it, vi } from 'vitest'
import type { GapReportView } from '../../../api'
import { go, location, mockApi, renderApp } from '../../../test/api'
import { adminMe, me } from '../../../test/fixtures'
import { choose } from '../../../test/select'

afterEach(() => vi.unstubAllGlobals())

const PAGE = '/admin/feedback'

const bug: GapReportView = {
  id: 'r1',
  kind: 'bug',
  title: 'Saving a job fails',
  createdAt: '2026-12-15T09:00:00Z',
  reporter: { username: 'alice', displayName: 'Alice' },
  issue: { number: 7, url: 'https://github.com/acme/feedback/issues/7', state: 'open' },
}
const feature: GapReportView = {
  id: 'r2',
  kind: 'feature',
  title: 'Export to CSV',
  createdAt: '2026-12-14T09:00:00Z',
  reporter: { username: 'carol', displayName: 'Carol' },
  issue: { number: 5, url: 'https://github.com/acme/feedback/issues/5', state: 'closed' },
}
const unfiled: GapReportView = { id: 'r3', kind: 'bug', title: 'Chart is empty', createdAt: '2026-12-13T09:00:00Z', reporter: { username: 'dave' } }

function admin(routes: Parameters<typeof mockApi>[0] = {}) {
  return mockApi({
    'GET /api/me': { body: adminMe },
    'GET /api/info': { body: { apiDocs: false } },
    'GET /api/gaps/status': { body: { enabled: true, reviewer: true } },
    'GET /api/gaps/unseen': { body: [] },
    'GET /api/gaps': { body: [bug, feature, unfiled] },
    ...routes,
  })
}

const table = () => screen.findByRole('table', { name: 'Feedback' })
const titles = async () => within(await table()).getAllByRole('rowheader').map((h) => h.textContent)

describe('Admin, Feedback', () => {
  it('has a tab while Report a gap is on, and none while it is off', async () => {
    admin()
    const first = renderApp(PAGE)
    const tabs = await screen.findByRole('navigation', { name: 'Admin sections' })
    expect((await within(tabs).findByRole('link', { name: 'Feedback' })).getAttribute('href')).toBe(PAGE)
    first.unmount()
    vi.unstubAllGlobals()

    const off = 'Report a gap is not turned on.'
    const api = admin({ 'GET /api/gaps/status': { body: { enabled: false } }, 'GET /api/gaps': { status: 404, body: { title: 'Not Found', detail: off } } })
    renderApp(PAGE)
    // Its address still says why there is nothing to read.
    expect(await screen.findByText(off)).toBeTruthy()
    expect(api.count('GET', '/api/gaps/status')).toBeGreaterThan(0)
    expect(within(screen.getByRole('navigation', { name: 'Admin sections' })).queryByRole('link', { name: 'Feedback' })).toBeNull()
  })

  it('lists only the open reports until another issue filter is picked, and keeps that pick in its address', async () => {
    admin()
    renderApp(PAGE)
    expect(await titles()).toEqual(['Saving a job fails'])
    expect(screen.getByText('1 of 3 items')).toBeTruthy()
    expect(screen.getByRole('combobox', { name: 'Issue' }).textContent).toBe('Open')
    await choose(screen.getByRole('combobox', { name: 'Issue' }), 'Any issue')
    expect(await titles()).toHaveLength(3)
    expect(screen.getByText('3 items')).toBeTruthy()
    expect(location()).toBe(`${PAGE}?issue=any`)
  })

  it('lists every report while none was filed as an issue', async () => {
    admin({ 'GET /api/gaps': { body: [unfiled, { ...unfiled, id: 'r4', title: 'Menu is cut off' }] } })
    renderApp(PAGE)
    expect(await titles()).toEqual(['Chart is empty', 'Menu is cut off'])
    expect(screen.getByRole('combobox', { name: 'Issue' }).textContent).toBe('Any issue')
  })

  it("lists everyone's reports with who sent each, its kind and its issue, and says the list is audited", async () => {
    const api = admin()
    renderApp(`${PAGE}?issue=any`)
    expect(await titles()).toEqual(['Saving a job fails', 'Export to CSV', 'Chart is empty'])
    const row = (name: string) => screen.getByRole('link', { name }).closest('tr') as HTMLElement
    expect(screen.getByRole('link', { name: 'Saving a job fails' }).getAttribute('href')).toBe(`${PAGE}/r1`)
    expect(within(row('Saving a job fails')).getByText('Alice')).toBeTruthy()
    expect(within(row('Saving a job fails')).getByText('Open')).toBeTruthy()
    expect(within(row('Export to CSV')).getByText('Closed')).toBeTruthy()
    expect(within(row('Export to CSV')).getByText('Feature request')).toBeTruthy()
    expect(within(row('Chart is empty')).getByText('dave')).toBeTruthy()
    expect(within(row('Chart is empty')).getByText('Not filed')).toBeTruthy()
    expect(screen.getByText(/recorded in the audit log/)).toBeTruthy()
    expect(api.calls.filter((c) => c.path.startsWith('/api/gaps?')).map((c) => c.path)).toEqual(['/api/gaps?all=true'])
  })

  it('searches titles and senders, and filters by kind and issue, without listing the reports again', async () => {
    const api = admin()
    renderApp(`${PAGE}?issue=any`)
    await table()
    const search = screen.getByRole('searchbox', { name: 'Search feedback' })
    await userEvent.type(search, 'CAROL')
    expect(await titles()).toEqual(['Export to CSV'])
    expect(screen.getByText('1 of 3 items')).toBeTruthy()
    await userEvent.clear(search)
    await userEvent.type(search, 'chart')
    expect(await titles()).toEqual(['Chart is empty'])
    await userEvent.clear(search)

    await choose(screen.getByRole('combobox', { name: 'Kind' }), 'Bugs')
    expect(await titles()).toEqual(['Saving a job fails', 'Chart is empty'])
    await choose(screen.getByRole('combobox', { name: 'Issue' }), 'Not filed')
    expect(await titles()).toEqual(['Chart is empty'])
    await choose(screen.getByRole('combobox', { name: 'Issue' }), 'Closed')
    expect(await screen.findByText('No feedback matches')).toBeTruthy()
    await userEvent.click(screen.getByRole('button', { name: 'Clear filters' }))
    expect(await titles()).toHaveLength(3)
    // Each list is an event in the audit log, so filtering asks for nothing.
    expect(api.count('GET', '/api/gaps')).toBe(1)
  })

  it('keeps the filters in its address, so Back from a report returns to the same list', async () => {
    admin({ 'GET /api/gaps/r1': { body: bug } })
    renderApp(`${PAGE}?kind=bug&issue=open&q=job`)
    expect(await titles()).toEqual(['Saving a job fails'])
    await userEvent.click(screen.getByRole('link', { name: 'Saving a job fails' }))
    await screen.findByRole('heading', { name: 'Saving a job fails' })
    go(-1)
    expect(await titles()).toEqual(['Saving a job fails'])
    expect(location()).toBe(`${PAGE}?kind=bug&issue=open&q=job`)
  })

  it('opens a report and its chat under the Admin tabs, and leads back to the list as it was left', async () => {
    admin({
      'GET /api/gaps/r1': { body: { ...bug, happened: 'An error toast', chats: [{ id: 'k1', title: 'Saving a job', messages: 1 }] } },
      'GET /api/gaps/r1/chats/k1': { body: { id: 'k1', title: 'Saving a job', messages: [{ id: 'm1', role: 'user', parts: [{ type: 'text', text: 'Save my job' }] }] } },
    })
    const underTab = () => {
      expect(screen.getAllByRole('heading', { level: 1 }).map((h) => h.textContent)).toEqual(['Admin'])
      const tabs = screen.getByRole('navigation', { name: 'Admin sections' })
      expect(within(tabs).getByRole('link', { name: 'Feedback' }).className).toContain('active')
    }
    renderApp(`${PAGE}?kind=bug&q=job`)
    await userEvent.click(await screen.findByRole('link', { name: 'Saving a job fails' }))
    await screen.findByRole('heading', { name: 'Saving a job fails', level: 2 })
    expect(location()).toBe(`${PAGE}/r1`)
    underTab()
    await userEvent.click(screen.getByRole('link', { name: 'Saving a job, 1 message' }))
    await screen.findByText('Save my job')
    expect(location()).toBe(`${PAGE}/r1/chats/k1`)
    underTab()
    await userEvent.click(screen.getByRole('link', { name: 'The report' }))
    await screen.findByText('An error toast')
    await userEvent.click(screen.getByRole('link', { name: 'All feedback' }))
    expect(await titles()).toEqual(['Saving a job fails'])
    expect(location()).toBe(`${PAGE}?kind=bug&q=job`)
  })

  it('ignores a filter its address does not know', async () => {
    admin()
    renderApp(`${PAGE}?kind=rant&issue=lost`)
    expect(await titles()).toEqual(['Saving a job fails'])
  })

  it('says when there are no reports, and when they could not be read', async () => {
    admin({ 'GET /api/gaps': { body: [] } })
    const first = renderApp(PAGE)
    expect(await screen.findByText('No feedback yet')).toBeTruthy()
    first.unmount()
    vi.unstubAllGlobals()
    admin({ 'GET /api/gaps': { status: 403, body: { title: 'Forbidden', detail: 'Only reviewers list every report.' } } })
    renderApp(PAGE)
    expect(await screen.findByText('Only reviewers list every report.')).toBeTruthy()
  })

  it('says that only the newest 500 are shown once the list is full', async () => {
    admin({ 'GET /api/gaps': { body: Array.from({ length: 500 }, (_, i) => ({ ...unfiled, id: `r${i}`, title: `Report ${i}` })) } })
    renderApp(PAGE)
    expect(await screen.findByText(/newest 500 items/)).toBeTruthy()
  }, 20_000)

  it('is where a report someone else sent leads back to, for an admin', async () => {
    admin({ 'GET /api/gaps/r1': { body: bug }, 'GET /api/gaps/r4': { body: { ...bug, id: 'r4', title: 'Mine', reporter: { username: adminMe.username } } } })
    renderApp('/reports/r1')
    await screen.findByRole('heading', { name: 'Saving a job fails' })
    expect(screen.getByRole('link', { name: 'All feedback' }).getAttribute('href')).toBe(PAGE)
    go('/reports/r4')
    await screen.findByRole('heading', { name: 'Mine' })
    expect(screen.getByRole('link', { name: 'Your feedback' }).getAttribute('href')).toBe('/settings/feedback')
  })

  it('gives a reviewer who is not an admin the Feedback page alone, from the sidebar', async () => {
    admin({ 'GET /api/me': { body: me }, 'GET /api/gaps/r2': { body: feature } })
    renderApp('/reports/r2')
    await screen.findByRole('heading', { name: 'Export to CSV' })
    expect(screen.getByRole('link', { name: 'All feedback' }).getAttribute('href')).toBe(PAGE)
    const side = screen.getByRole('navigation', { name: 'Main' })
    expect(within(side).queryByRole('link', { name: 'Admin' })).toBeNull()
    await userEvent.click(within(side).getByRole('link', { name: 'Feedback' }))
    expect(await titles()).toEqual(['Saving a job fails'])
    expect(location()).toBe(PAGE)
    expect(screen.getByRole('heading', { level: 1 }).textContent).toBe('Feedback')
    expect(screen.queryByRole('navigation', { name: 'Admin sections' })).toBeNull()
    // The rest of Admin is not theirs.
    go('/admin/models')
    await waitFor(() => expect(location()).toBe(PAGE))
  })

  it('gives someone who is an auditor and a reviewer both pages', async () => {
    admin({
      'GET /api/me': { body: me },
      'GET /api/info': { body: { apiDocs: false, audit: true } },
      'GET /api/audit/access': { body: { show: true } },
    })
    renderApp(PAGE)
    expect(await titles()).toEqual(['Saving a job fails'])
    const side = screen.getByRole('navigation', { name: 'Main' })
    expect(await within(side).findByRole('link', { name: 'Audit' })).toBeTruthy()
    expect(within(side).getByRole('link', { name: 'Feedback' })).toBeTruthy()
    expect(location()).toBe(PAGE)
  })

  it('is asked for nothing when a member who is neither admin nor reviewer opens it', async () => {
    const api = admin({ 'GET /api/me': { body: me }, 'GET /api/gaps/status': { body: { enabled: true } } })
    renderApp(PAGE)
    expect(await screen.findByText('This area is for platform admins.')).toBeTruthy()
    expect(within(screen.getByRole('navigation', { name: 'Main' })).queryByRole('link', { name: 'Feedback' })).toBeNull()
    expect(api.count('GET', '/api/gaps')).toBe(0)
  })
})

describe('Reports in the command palette', () => {
  const find = async (words: string) => {
    renderApp('/files')
    await userEvent.click(await screen.findByRole('button', { name: 'Search' }))
    const dialog = await screen.findByRole('dialog', { name: 'Search and commands' })
    await userEvent.type(within(dialog).getByRole('combobox'), words)
    return dialog
  }

  it('leads anyone to the reports they sent while Report a gap is on', async () => {
    admin({ 'GET /api/me': { body: me }, 'GET /api/gaps/status': { body: { enabled: true } }, 'GET /api/gaps': { body: [] } })
    const dialog = await find('Your feedback')
    await userEvent.click(await within(dialog).findByRole('option', { name: /Your feedback/ }))
    await waitFor(() => expect(location()).toBe('/settings/feedback'))
  })

  it('has no reports to go to while it is off', async () => {
    admin({ 'GET /api/me': { body: me }, 'GET /api/gaps/status': { body: { enabled: false } } })
    const dialog = await find('Your feedback')
    expect(within(dialog).queryByRole('option', { name: /Your feedback/ })).toBeNull()
  })
})
