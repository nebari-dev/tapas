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
  it('is in the sidebar while it is on, and not while it is off', async () => {
    mockApi(ON)
    const { unmount } = renderApp('/jobs')
    const side = await screen.findByRole('navigation', { name: 'Main' })
    expect(await within(side).findByRole('link', { name: 'Report a gap' })).toBeTruthy()
    unmount()
    vi.unstubAllGlobals()
    mockApi({ 'GET /api/me': { body: me }, 'GET /api/gaps/status': { body: { enabled: false } }, 'GET /api/jobs': { body: [] } })
    renderApp('/jobs')
    await screen.findByRole('heading', { name: 'Workflows' })
    expect(within(screen.getByRole('navigation', { name: 'Main' })).queryByRole('link', { name: 'Report a gap' })).toBeNull()
  })

  it('sends a bug with what happened, what was expected and the steps, then shows it', async () => {
    const api = mockApi({ ...ON, 'POST /api/gaps': { status: 201, body: bug }, 'GET /api/gaps/r1': { body: bug } })
    renderApp('/report?kind=bug')
    await userEvent.type(await screen.findByLabelText('Title'), 'Saving a job fails')
    await userEvent.type(screen.getByLabelText('What happened'), 'An error toast')
    await userEvent.type(screen.getByLabelText('What you expected'), 'The job is saved')
    await userEvent.type(screen.getByLabelText(/Steps to reproduce/), '1. Open a job')
    await userEvent.click(screen.getByRole('button', { name: 'Send report' }))
    await waitFor(() => expect(location()).toBe('/reports/r1'))
    expect(api.calls.find((c) => c.method === 'POST')?.body).toEqual({
      kind: 'bug',
      title: 'Saving a job fails',
      happened: 'An error toast',
      expected: 'The job is saved',
      steps: '1. Open a job',
    })
    expect(await screen.findByRole('heading', { name: 'Saving a job fails' })).toBeTruthy()
    expect(screen.getByText('The job is saved')).toBeTruthy()
  })

  it('asks a feature request for the problem, the solution and more context', async () => {
    const api = mockApi({ ...ON, 'POST /api/gaps': { status: 201, body: { ...bug, kind: 'feature' } }, 'GET /api/gaps/r1': { body: bug } })
    renderApp('/report')
    await userEvent.click(await screen.findByRole('radio', { name: 'Feature request' }))
    expect(screen.queryByLabelText('What happened')).toBeNull()
    await userEvent.type(screen.getByLabelText('Title'), 'Export to CSV')
    await userEvent.type(screen.getByLabelText('The problem'), 'I copy rows by hand')
    await userEvent.type(screen.getByLabelText(/Proposed solution/), 'A CSV button')
    await userEvent.click(screen.getByRole('button', { name: 'Send report' }))
    await waitFor(() => expect(api.count('POST', '/api/gaps')).toBe(1))
    expect(api.calls.find((c) => c.method === 'POST')?.body).toEqual({ kind: 'feature', title: 'Export to CSV', problem: 'I copy rows by hand', solution: 'A CSV button' })
  })

  it('uploads screenshots as they are picked and sends them with the report', async () => {
    const api = mockApi({
      ...ON,
      'PUT /api/gaps/files': [
        { status: 201, body: { id: 'f1', name: 'one.png', contentType: 'image/png', size: 10 } },
        { status: 201, body: { id: 'f2', name: 'two.png', contentType: 'image/png', size: 10 } },
      ],
      'POST /api/gaps': { status: 201, body: bug },
      'GET /api/gaps/r1': { body: bug },
    })
    renderApp('/report?kind=bug')
    const png = (name: string) => new File(['png'], name, { type: 'image/png' })
    // Picked with a button like the rest of the app's, not the browser's own file control.
    expect(await screen.findByRole('button', { name: 'Add screenshots' })).toBeTruthy()
    await userEvent.upload(screen.getByLabelText('Screenshots'), [png('one.png'), png('two.png')])
    expect(await screen.findByText('two.png')).toBeTruthy()
    await userEvent.click(screen.getByRole('button', { name: 'Remove one.png' }))
    await userEvent.type(screen.getByLabelText('Title'), 'Saving fails')
    await userEvent.type(screen.getByLabelText('What happened'), 'An error')
    await userEvent.type(screen.getByLabelText('What you expected'), 'Saved')
    await userEvent.click(screen.getByRole('button', { name: 'Send report' }))
    await waitFor(() => expect(location()).toBe('/reports/r1'))
    expect(api.calls.filter((c) => c.method === 'PUT').map((c) => c.path)).toEqual(['/api/gaps/files?name=one.png', '/api/gaps/files?name=two.png'])
    expect((api.calls.find((c) => c.method === 'POST')?.body as { files?: string[] }).files).toEqual(['f2'])
  })

  it('shows the screenshots and, to a reviewer, who sent the report', async () => {
    const withFiles = { ...bug, files: [{ id: 'f1', name: 'one.png', contentType: 'image/png', size: 10 }], reporter: { username: 'alice', displayName: 'Alice', email: 'alice@example.com' } }
    mockApi({ ...ON, 'GET /api/gaps/r1': { body: withFiles } })
    renderApp('/reports/r1')
    const img = await screen.findByRole('img', { name: 'one.png' })
    expect(img.getAttribute('src')).toBe('/api/gaps/r1/files/f1')
    expect(screen.getByText(/Alice \(alice@example.com\)/)).toBeTruthy()
  })

  it('attaches whole conversations picked from the list', async () => {
    const api = mockApi({
      ...ON,
      'GET /api/chat/status': { body: { enabled: true, template: 'chat', app: { name: 'pi-chat', phase: 'Running' } } },
      'GET /api/chat/conversations': { body: { items: [{ id: 'c1', title: 'Saving a job', createdAt: '2026-12-15T09:00:00Z', updatedAt: '2026-12-15T09:00:00Z' }] } },
      'POST /api/gaps': { status: 201, body: bug },
      'GET /api/gaps/r1': { body: bug },
    })
    renderApp('/report?kind=bug')
    await userEvent.click(await screen.findByRole('checkbox', { name: 'Saving a job' }))
    // What tools were given and gave back goes only when the reporter says so.
    await userEvent.click(screen.getByRole('checkbox', { name: /Also attach the commands the assistant ran/ }))
    await userEvent.type(screen.getByLabelText('Title'), 'Saving fails')
    await userEvent.type(screen.getByLabelText('What happened'), 'An error')
    await userEvent.type(screen.getByLabelText('What you expected'), 'Saved')
    await userEvent.click(screen.getByRole('button', { name: 'Send report' }))
    await waitFor(() => expect(api.count('POST', '/api/gaps')).toBe(1))
    expect((api.calls.find((c) => c.method === 'POST')?.body as { chats?: unknown }).chats).toEqual([{ conversation: 'c1', title: 'Saving a job', tools: true }])
  })

  it('opens with the reply it was reported from attached', async () => {
    const api = mockApi({
      ...ON,
      'GET /api/chat/status': { body: { enabled: true, template: 'chat', app: { name: 'pi-chat', phase: 'Running' } } },
      'GET /api/chat/conversations': { body: { items: [{ id: 'c1', title: 'Saving a job', createdAt: '2026-12-15T09:00:00Z', updatedAt: '2026-12-15T09:00:00Z' }] } },
      'POST /api/gaps': { status: 201, body: bug },
      'GET /api/gaps/r1': { body: bug },
    })
    renderApp('/report?kind=bug&chat=c1&message=m2')
    expect(await screen.findByText('A reply from Saving a job')).toBeTruthy()
    await userEvent.type(screen.getByLabelText('Title'), 'Saving fails')
    await userEvent.type(screen.getByLabelText('What happened'), 'An error')
    await userEvent.type(screen.getByLabelText('What you expected'), 'Saved')
    await userEvent.click(screen.getByRole('button', { name: 'Send report' }))
    await waitFor(() => expect(api.count('POST', '/api/gaps')).toBe(1))
    expect((api.calls.find((c) => c.method === 'POST')?.body as { chats?: unknown }).chats).toEqual([{ conversation: 'c1', title: 'Saving a job', messages: ['m2'] }])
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

  it("shows the server's words next to the field it refused", async () => {
    mockApi({
      ...ON,
      'POST /api/gaps': { status: 422, body: { title: 'Check the form.', errors: [{ location: 'body.expected', message: 'Fill this in.' }] } },
    })
    renderApp('/report?kind=bug')
    await userEvent.type(await screen.findByLabelText('Title'), 'Saving fails')
    await userEvent.type(screen.getByLabelText('What happened'), 'An error')
    await userEvent.type(screen.getByLabelText('What you expected'), ' ')
    await userEvent.click(screen.getByRole('button', { name: 'Send report' }))
    expect(await screen.findByText('Fill this in.')).toBeTruthy()
    expect(screen.getByLabelText('What you expected').getAttribute('aria-invalid')).toBe('true')
  })

  it('lists the reports the person sent, each linking to its page', async () => {
    mockApi({ ...ON, 'GET /api/gaps': { body: [bug, { ...bug, id: 'r2', kind: 'feature', title: 'Export to CSV' }] } })
    renderApp('/reports')
    const link = await screen.findByRole('link', { name: 'Export to CSV' })
    expect(link.getAttribute('href')).toBe('/reports/r2')
    expect(screen.getByRole('link', { name: 'Saving a job fails' }).getAttribute('href')).toBe('/reports/r1')
  })

  it('says what goes to GitHub, and links the issue a report was filed as', async () => {
    mockApi({
      'GET /api/me': { body: me },
      'GET /api/gaps/status': { body: { enabled: true, repository: 'acme/feedback' } },
      'GET /api/gaps': { body: [{ ...bug, issue: { number: 7, url: 'https://github.com/acme/feedback/issues/7' } }] },
      'GET /api/gaps/r1': { body: { ...bug, issue: { number: 7, url: 'https://github.com/acme/feedback/issues/7' } } },
    })
    renderApp('/report')
    expect(await screen.findByText(/filed as an issue in the GitHub repository acme\/feedback/)).toBeTruthy()
    go('/reports')
    expect((await screen.findByRole('link', { name: 'Issue #7' })).getAttribute('href')).toBe('https://github.com/acme/feedback/issues/7')
    go('/reports/r1')
    expect((await screen.findByRole('link', { name: 'issue #7' })).getAttribute('href')).toBe('https://github.com/acme/feedback/issues/7')
  })

  it("counts the updates on the person's reports in the sidebar and under Needs your attention", async () => {
    mockApi({ ...ON, 'GET /api/gaps/unseen': { body: [{ id: 'r1', title: 'Saving a job fails', updates: 2 }] }, 'GET /api/workspaces': { body: { items: [] } } })
    renderApp('/apps')
    expect(await screen.findByRole('link', { name: 'Report a gap, 2 waiting' })).toBeTruthy()
    const item = await screen.findByRole('link', { name: /Saving a job fails/ })
    expect(item.getAttribute('href')).toBe('/reports/r1')
    expect(item.textContent).toContain('2 updates on its issue')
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

  it('says so on the form when Report a gap is off', async () => {
    mockApi({ 'GET /api/me': { body: me }, 'GET /api/gaps/status': { body: { enabled: false } } })
    renderApp('/report')
    expect(await screen.findByText('Reporting a gap is off on this platform.')).toBeTruthy()
    // No dead end: it says who turns it on and how, and offers no list that would answer 404.
    expect(screen.getByText('A platform admin turns it on with the chart value gapReports.enabled.')).toBeTruthy()
    expect(screen.queryByRole('button', { name: 'Send report' })).toBeNull()
    expect(screen.queryByRole('link', { name: 'Your reports' })).toBeNull()
  })
})
