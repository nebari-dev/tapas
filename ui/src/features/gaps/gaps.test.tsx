import { screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { go, location, mockApi, renderApp } from '../../test/api'
import { me } from '../../test/fixtures'

afterEach(() => vi.unstubAllGlobals())

const ON = { 'GET /api/me': { body: me }, 'GET /api/gaps/status': { body: { enabled: true } } }

const MINE = '/settings/feedback'

const bug = {
  id: 'r1',
  kind: 'bug',
  title: 'Saving a job fails',
  happened: 'An error toast',
  expected: 'The job is saved',
  steps: '1. Open a job',
  createdAt: '2026-12-15T09:00:00Z',
}

describe('Report a gap', () => {
  it('is never in the sidebar, and has no form page: people report a gap from the chat', async () => {
    mockApi(ON)
    renderApp('/jobs')
    const side = await screen.findByRole('navigation', { name: 'Main' })
    await screen.findByRole('heading', { name: 'Workflows' })
    expect(within(side).queryByRole('link', { name: /Report a gap/ })).toBeNull()
    go('/report')
    expect(await screen.findByRole('heading', { name: 'Page not found' })).toBeTruthy()
  })
  it('shows the screenshots and, to a reviewer, who sent the report', async () => {
    const withFiles = { ...bug, files: [{ id: 'f1', name: 'one.png', contentType: 'image/png', size: 10 }], reporter: { username: 'alice', displayName: 'Alice', email: 'alice@example.com' } }
    mockApi({ ...ON, 'GET /api/gaps/r1': { body: withFiles } })
    renderApp('/reports/r1')
    const img = await screen.findByRole('img', { name: 'one.png' })
    expect(img.getAttribute('src')).toBe('/api/gaps/r1/files/f1')
    expect(screen.getByText(/Alice \(alice@example.com\)/)).toBeTruthy()
  })

  it('shows an attached chat as it was sent', async () => {
    mockApi({
      ...ON,
      'GET /api/gaps/r1': { body: { ...bug, chats: [{ id: 'k1', title: 'Saving a job', messages: 2 }] } },
      'GET /api/gaps/r1/chats/k1': {
        body: {
          id: 'k1',
          title: 'Saving a job',
          messages: [
            { id: 'm1', role: 'user', parts: [{ type: 'text', text: 'Save my job' }] },
            { id: 'm2', role: 'assistant', parts: [{ type: 'dynamic-tool', toolName: 'bash', state: 'output-available', input: { cmd: 'ls' }, output: 'denied' }, { type: 'text', text: 'Permission denied.' }] },
          ],
        },
      },
    })
    renderApp('/reports/r1')
    await userEvent.click(await screen.findByRole('link', { name: 'Saving a job, 2 messages' }))
    expect(await screen.findByText('Permission denied.')).toBeTruthy()
    expect(screen.getByText('Save my job')).toBeTruthy()
    expect(screen.getByText('Tool: bash')).toBeTruthy()
  })

  it('starts a report in a new chat from the list of their own', async () => {
    mockApi({ ...ON, 'GET /api/gaps': { body: [] } })
    renderApp(MINE)
    expect(await screen.findByText('No feedback yet')).toBeTruthy()
    await userEvent.click(screen.getByRole('link', { name: 'Report a gap' }))
    expect(location()).toBe('/chat?prompt=%2Freport%20')
    expect(screen.queryByRole('dialog', { name: 'Settings' })).toBeNull()
  })

  it('lists under Settings only the reports the person sent, a reviewer included, each opening in the dialog', async () => {
    const api = mockApi({
      ...ON,
      'GET /api/gaps/status': { body: { enabled: true, reviewer: true } },
      'GET /api/gaps': { body: [bug, { ...bug, id: 'r2', kind: 'feature', title: 'Export to CSV' }] },
      'GET /api/gaps/r1': { body: { ...bug, reporter: { username: me.username }, chats: [{ id: 'k1', title: 'Saving a job', messages: 1 }] } },
      'GET /api/gaps/r1/chats/k1': { body: { id: 'k1', title: 'Saving a job', messages: [{ id: 'm1', role: 'user', parts: [{ type: 'text', text: 'Save my job' }] }] } },
      'GET /api/gaps/unseen': { body: [{ id: 'r1', title: bug.title, updates: 2 }] },
    })
    renderApp('/files')
    await screen.findByRole('navigation', { name: 'Main' })
    go(MINE)
    const d = await screen.findByRole('dialog', { name: 'Settings' })
    expect((await within(d).findByRole('link', { name: 'Export to CSV' })).getAttribute('href')).toBe(`${MINE}/r2`)
    const link = within(d).getByRole('link', { name: bug.title })
    expect(await within(link.closest('tr') as HTMLElement).findByText('2 new')).toBeTruthy()
    expect(api.calls.some((c) => c.path.includes('all=true'))).toBe(false)
    await userEvent.click(link)
    expect(await within(d).findByRole('heading', { level: 3, name: bug.title })).toBeTruthy()
    expect(location()).toBe(`${MINE}/r1`)
    expect(document.activeElement).toBe(within(d).getByRole('heading', { level: 2, name: 'Your feedback' }))
    await userEvent.click(within(d).getByRole('link', { name: 'Saving a job, 1 message' }))
    expect(await within(d).findByText('Save my job')).toBeTruthy()
    expect(location()).toBe(`${MINE}/r1/chats/k1`)
    await userEvent.click(within(d).getByRole('link', { name: 'The report' }))
    await within(d).findByRole('heading', { level: 3, name: bug.title })
    const back = within(within(d).getByRole('region', { name: 'Gap report' })).getByRole('link', { name: 'All your feedback' })
    expect(back.getAttribute('href')).toBe(MINE)
    // Closing leads to the page Settings was opened over, not to the report.
    await userEvent.click(within(d).getByRole('button', { name: 'Close' }))
    await waitFor(() => expect(screen.queryByRole('dialog', { name: 'Settings' })).toBeNull())
    expect(location()).toBe('/files')
  })

  it('says so under Settings while it is off, and does not list the entry', async () => {
    const api = mockApi({ ...ON, 'GET /api/gaps/status': { body: { enabled: false } } })
    renderApp(MINE)
    const d = await screen.findByRole('dialog', { name: 'Settings' })
    expect(await within(d).findByText('Report a gap is not turned on for this platform.')).toBeTruthy()
    expect(within(d).queryByRole('link', { name: 'Your feedback' })).toBeNull()
    expect(api.count('GET', '/api/gaps')).toBeLessThanOrEqual(1)
  })

  // /reports was a page. Settings is drawn over the last page, which must not be the one that opens Settings.
  it('sends /reports to Settings, which closes without opening again', async () => {
    mockApi({ ...ON, 'GET /api/gaps': { body: [bug] } })
    renderApp('/reports')
    const d = await screen.findByRole('dialog', { name: 'Settings' })
    expect(location()).toBe(MINE)
    await userEvent.click(within(d).getByRole('button', { name: 'Close' }))
    await waitFor(() => expect(screen.queryByRole('dialog', { name: 'Settings' })).toBeNull())
    expect(location()).toBe('/')
  })

  it("sends the old address of everyone's reports to Admin", async () => {
    mockApi({ ...ON, 'GET /api/gaps/status': { body: { enabled: true, reviewer: true } }, 'GET /api/gaps': { body: [bug] } })
    renderApp('/reports?tab=all')
    await waitFor(() => expect(location()).toBe('/admin/feedback'))
  })

  it('links the issue a report was filed as, and says whether it is open', async () => {
    const issue = { number: 7, url: 'https://github.com/acme/feedback/issues/7', state: 'closed' }
    mockApi({ ...ON, 'GET /api/gaps': { body: [{ ...bug, issue }] }, 'GET /api/gaps/r1': { body: { ...bug, issue } } })
    renderApp(MINE)
    const link = await screen.findByRole('link', { name: 'Issue #7' })
    expect(link.getAttribute('href')).toBe(issue.url)
    expect(within(link.closest('tr') as HTMLElement).getByText('Closed')).toBeTruthy()
    go('/reports/r1')
    expect((await screen.findByRole('link', { name: 'issue #7' })).getAttribute('href')).toBe(issue.url)
  })

  it("lists the updates on the person's reports under Needs your attention, never in the sidebar", async () => {
    mockApi({ ...ON, 'GET /api/gaps/unseen': { body: [{ id: 'r1', title: 'Saving a job fails', updates: 2 }] }, 'GET /api/workspaces': { body: { items: [] } } })
    renderApp('/apps')
    const item = await screen.findByRole('link', { name: /Saving a job fails/ })
    expect(item.getAttribute('href')).toBe('/reports/r1')
    expect(item.textContent).toContain('2 updates on its issue')
    expect(within(screen.getByRole('navigation', { name: 'Main' })).queryByRole('link', { name: /Report a gap/ })).toBeNull()
  })

  it('shows what happened on the issue and marks it seen for the reporter', async () => {
    const withUpdates = {
      ...bug,
      reporter: { username: me.username, displayName: 'Alice' },
      issue: { number: 7, url: 'https://github.com/acme/feedback/issues/7', state: 'closed' },
      updates: [
        { kind: 'comment', author: 'octo', text: 'Fixed in the next release', at: '2026-12-15T10:00:00Z', seen: false },
        { kind: 'closed', text: 'completed', at: '2026-12-15T10:01:00Z', seen: false },
        { kind: 'labels', text: 'fixed', at: '2026-12-15T10:01:00Z', seen: false },
      ],
    }
    const api = mockApi({ ...ON, 'GET /api/gaps/r1': { body: withUpdates }, 'POST /api/gaps/r1/seen': { status: 204 } })
    renderApp('/reports/r1')
    expect(await screen.findByText('Fixed in the next release')).toBeTruthy()
    expect(screen.getByText('Closed as completed')).toBeTruthy()
    expect(screen.getByText('Labels: fixed')).toBeTruthy()
    await waitFor(() => expect(api.count('POST', '/api/gaps/r1/seen')).toBe(1))
  })

})
