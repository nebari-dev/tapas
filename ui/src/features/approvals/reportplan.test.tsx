import { screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, describe, expect, it, vi } from 'vitest'
import type { Plan } from '../../api'
import { location, mockApi, renderApp } from '../../test/api'
import { me, plan } from '../../test/fixtures'
import { describe as describePlan } from './copy'

afterEach(() => vi.unstubAllGlobals())

const report = (over: object = {}) =>
  plan({
    id: 'p9',
    source: 'mcp:pi',
    requestedBy: { app: 'pi-chat', appName: 'Chat', appKind: 'chat' },
    createdAt: new Date().toISOString(),
    planned: {
      action: 'report-gap',
      target: 'report',
      params: { kind: 'bug', title: 'The chart is empty' },
      summary: 'Report a bug: The chart is empty',
      destructive: false,
      changes: [
        { field: 'Title', from: '', to: 'The chart is empty' },
        { field: 'What happened', from: '', to: 'true' },
        { field: 'What you expected', from: '', to: 'A line chart' },
        { field: 'Attached chat', from: '', to: 'Chart sales' },
        { field: 'Attached chat', from: '', to: 'Chart costs' },
      ],
    },
    ...over,
  })

describe('A report-gap request', () => {
  it('shows what the report says before it is sent, then says it was and where to follow it', async () => {
    mockApi({
      'GET /api/me': { body: me },
      'GET /api/plans/p9': { body: report() },
      'GET /api/plans': { body: [report()] },
      'POST /api/plans/p9/approve': { body: report({ state: 'applied' }) },
      'GET /api/gaps/status': { body: { enabled: true } },
      'GET /api/gaps': { body: [{ id: 'r1', kind: 'bug', title: 'The chart is empty', createdAt: '2026-12-15T09:00:00Z' }] },
    })
    renderApp('/approvals/p9')
    const card = await screen.findByRole('article', { name: 'Send this bug report to the team?' })
    // The text as it is, not read as JSON ("true" is not "Yes"), in the report's order.
    const sent = within(card).getByRole('group', { name: 'Values sent' })
    expect(Array.from(sent.querySelectorAll('dd')).map((d) => d.textContent)).toEqual(['The chart is empty', 'true', 'A line chart', 'Chart sales', 'Chart costs'])
    await userEvent.click(within(card).getByRole('button', { name: 'Send report' }))
    const link = await screen.findByRole('link', { name: 'Your feedback' })
    expect(link.closest('p')?.textContent).toBe('Sent to the team. Follow it in Your feedback.')
    await userEvent.click(link)
    const d = await screen.findByRole('dialog', { name: 'Settings' })
    expect(await within(d).findByRole('link', { name: 'The chart is empty' })).toBeTruthy()
    await waitFor(() => expect(location()).toBe('/settings/feedback'))
  })

  it('names a feature request, and says that a report that failed was not sent', () => {
    const p = report() as Plan
    p.planned.params = { kind: 'feature', title: 'Export to CSV' }
    const r = describePlan(p)
    expect(r.questionText).toBe('Send this feature request to the team?')
    expect(r.toast).toBe('Sent to the team.')
    expect(r.afterFailure).toBe('It was not sent.')
  })
})
