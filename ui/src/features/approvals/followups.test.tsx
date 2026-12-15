import { screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { mockApi, renderApp } from '../../test/api'
import { me } from '../../test/fixtures'

afterEach(() => vi.unstubAllGlobals())

const item = (over: Record<string, unknown> = {}) => ({
  id: 'f-1',
  title: 'Open the PR for the parser',
  owner: 'bob',
  due: '2020-01-02',
  meeting: 'Weekly sync',
  state: 'open',
  addedBy: { app: 'chat' },
  createdAt: '2020-01-01T09:00:00Z',
  ...over,
})

describe('Follow-ups on the Approvals page', () => {
  it('lists open follow-ups with owner, due date and meeting, and marks one done', async () => {
    const calls = mockApi({
      'GET /api/me': { body: me },
      'GET /api/plans': { body: [] },
      'GET /api/follow-ups': [{ body: [item(), item({ id: 'f-2', title: 'Old', state: 'done', doneAt: '2020-01-03T00:00:00Z' })] }, { body: [] }],
      'POST /api/follow-ups/f-1/done': { body: item({ state: 'done' }) },
    })
    renderApp('/approvals')
    const list = await screen.findByRole('list', { name: 'Follow-ups' })
    const rows = within(list).getAllByRole('listitem')
    expect(rows).toHaveLength(1)
    expect(rows[0].textContent).toContain('Open the PR for the parser')
    expect(rows[0].textContent).toContain('bob')
    expect(rows[0].textContent).toContain('Overdue')
    expect(rows[0].textContent).toContain('From Weekly sync, added by chat')
    await userEvent.click(within(rows[0]).getByRole('button', { name: 'Mark Open the PR for the parser done' }))
    await waitFor(() => expect(calls.count('POST', '/api/follow-ups/f-1/done')).toBe(1))
    expect(await screen.findByText('No open follow-ups.')).toBeTruthy()
  })

  it('shows nothing of follow-ups while they are off', async () => {
    mockApi({
      'GET /api/me': { body: me },
      'GET /api/plans': { body: [] },
      'GET /api/follow-ups': { status: 404, body: { title: 'Meeting follow-ups are off on this platform.', status: 404 } },
    })
    renderApp('/approvals')
    expect(await screen.findByText('No approvals waiting')).toBeTruthy()
    expect(screen.queryByRole('heading', { name: 'Follow-ups' })).toBeNull()
    expect(screen.queryByText(/follow-ups are off/)).toBeNull()
  })
})
