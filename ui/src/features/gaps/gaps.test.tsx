import { screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { go, location, mockApi, renderApp } from '../../test/api'
import { me } from '../../test/fixtures'

afterEach(() => vi.unstubAllGlobals())

const ON = { 'GET /api/me': { body: me }, 'GET /api/gaps/status': { body: { enabled: true } } }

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

  it('starts a report in a new chat, from the header and from the empty list', async () => {
    mockApi({ ...ON, 'GET /api/gaps': { body: [] } })
    renderApp('/reports')
    await userEvent.click(await screen.findByRole('link', { name: 'Report a gap' }))
    expect(location()).toBe('/chat?prompt=%2Freport%20')
    go('/reports')
    const buttons = await screen.findAllByRole('link', { name: 'Report a gap' })
    expect(buttons.map((b) => b.getAttribute('href'))).toEqual(['/chat?prompt=%2Freport%20', '/chat?prompt=%2Freport%20'])
  })

  it('shows a reviewer every report, with who sent it, and nobody else', async () => {
    const api = mockApi({
      'GET /api/me': { body: me },
      'GET /api/gaps/status': { body: { enabled: true, reviewer: true } },
      'GET /api/gaps': (c) =>
        c.path.includes('all=true') ? { body: [{ ...bug, id: 'r9', title: 'Export to CSV', reporter: { username: 'bob', displayName: 'Bob' } }, bug] } : { body: [bug] },
    })
    renderApp('/reports')
    await userEvent.click(await screen.findByRole('tab', { name: 'All reports' }))
    const row = (await screen.findByRole('link', { name: 'Export to CSV' })).closest('tr') as HTMLElement
    expect(within(row).getByText('Bob')).toBeTruthy()
    expect(api.calls.some((c) => c.path === '/api/gaps?all=true')).toBe(true)
  })

  it('offers no other tab to someone who reads only their own reports', async () => {
    const api = mockApi({ ...ON, 'GET /api/gaps': { body: [bug] } })
    renderApp('/reports')
    await screen.findByRole('link', { name: bug.title })
    expect(screen.queryByRole('tab', { name: 'All reports' })).toBeNull()
    expect(api.calls.some((c) => c.path.includes('all=true'))).toBe(false)
  })

  it('lists the reports the person sent, each linking to its page', async () => {
    mockApi({ ...ON, 'GET /api/gaps': { body: [bug, { ...bug, id: 'r2', kind: 'feature', title: 'Export to CSV' }] } })
    renderApp('/reports')
    const link = await screen.findByRole('link', { name: 'Export to CSV' })
    expect(link.getAttribute('href')).toBe('/reports/r2')
    expect(screen.getByRole('link', { name: 'Saving a job fails' }).getAttribute('href')).toBe('/reports/r1')
  })

  it('links the issue a report was filed as', async () => {
    mockApi({
      'GET /api/me': { body: me },
      'GET /api/gaps/status': { body: { enabled: true, repository: 'acme/feedback' } },
      'GET /api/gaps': { body: [{ ...bug, issue: { number: 7, url: 'https://github.com/acme/feedback/issues/7' } }] },
      'GET /api/gaps/r1': { body: { ...bug, issue: { number: 7, url: 'https://github.com/acme/feedback/issues/7' } } },
    })
    renderApp('/reports')
    expect((await screen.findByRole('link', { name: 'Issue #7' })).getAttribute('href')).toBe('https://github.com/acme/feedback/issues/7')
    go('/reports/r1')
    expect((await screen.findByRole('link', { name: 'issue #7' })).getAttribute('href')).toBe('https://github.com/acme/feedback/issues/7')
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
