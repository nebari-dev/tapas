import { QueryClientProvider } from '@tanstack/react-query'
import { render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, expect, it, vi } from 'vitest'
import type { Plan } from '../../api'
import { makeQueryClient } from '../../lib/queries'
import { mockApi } from '../../test/api'
import { plan } from '../../test/fixtures'
import { Together } from './Together'

afterEach(() => vi.unstubAllGlobals())

const send = (id: string, text: string) =>
  plan({
    id,
    source: 'mcp:pi',
    requestedBy: { app: 'chat', appName: 'Chat', appKind: 'pi' },
    createdAt: new Date().toISOString(),
    planned: {
      action: 'connector-call',
      target: 'gmail__send_message',
      targetName: 'Gmail',
      params: { arguments: `{"to":"bob@example.org","text":"${text}"}` },
      summary: 'Gmail: send_message',
      destructive: false,
      changes: [{ field: 'text', from: '', to: text }],
    },
  }) as Plan

// Only the requests listed when the person opened the list are approved: one
// that arrives while it is open is not added, and the list does not reopen
// on its own once closed.
it('approves only the requests it listed when opened', async () => {
  const [a, b, late] = [send('m1', 'one'), send('m2', 'two'), send('m3', 'late')]
  const calls = mockApi({
    'POST /api/plans/m1/approve': { body: { ...a, state: 'applied' } },
    'POST /api/plans/m2/approve': { body: { ...b, state: 'applied' } },
    'POST /api/plans/m3/approve': { body: { ...late, state: 'applied' } },
  })
  const client = makeQueryClient()
  const ui = (plans: Plan[]) => (
    <QueryClientProvider client={client}>
      <Together plans={plans} onDecided={() => {}} />
    </QueryClientProvider>
  )
  const { rerender } = render(ui([a, b]))
  await userEvent.click(screen.getByRole('button', { name: 'Approve 2 routine requests' }))
  rerender(ui([a, b, late]))
  const dialog = screen.getByRole('alertdialog', { name: 'Approve 2 routine requests?' })
  expect(within(dialog).getByText('two')).toBeTruthy()
  expect(within(dialog).queryByText('late')).toBeNull()
  await userEvent.click(within(dialog).getByRole('button', { name: 'Approve 2' }))
  await waitFor(() => expect(calls.count('POST', '/api/plans/m2/approve')).toBe(1))
  expect(calls.count('POST', '/api/plans/m3/approve')).toBe(0)
  await waitFor(() => expect(screen.queryByRole('alertdialog')).toBeNull())
})

// Only connector calls not marked as impossible to undo are routine: an app
// change and a call that cannot be undone stay card by card, so one routine
// call alone offers nothing to approve together.
it('counts only connector calls that can be undone', () => {
  const undoable = send('m1', 'one')
  const final = { ...send('m2', 'two'), planned: { ...send('m2', 'two').planned, destructive: true } } as Plan
  const restart = plan({ id: 'r1', planned: { action: 'restart', target: 'report', targetName: 'Report', summary: 'Restart Report', destructive: false, changes: [] } }) as Plan
  render(
    <QueryClientProvider client={makeQueryClient()}>
      <Together plans={[undoable, final, restart]} onDecided={() => {}} />
    </QueryClientProvider>,
  )
  expect(screen.queryByRole('button', { name: /routine requests/ })).toBeNull()
})

// Each request's values are all shown before any of them is approved.
it('approves nothing while a value of a request is out of view', async () => {
  const long = (id: string) => {
    const p = send(id, 'hi')
    const changes = Array.from({ length: 201 }, (_, i) => ({ field: `cells › #${i + 1}`, from: '', to: `${id} ${i + 1}` }))
    return { ...p, planned: { ...p.planned, changes } } as Plan
  }
  mockApi({})
  render(
    <QueryClientProvider client={makeQueryClient()}>
      <Together plans={[long('m1'), send('m2', 'two'), long('m3')]} onDecided={() => {}} />
    </QueryClientProvider>,
  )
  const open = () => userEvent.click(screen.getByRole('button', { name: 'Approve 3 routine requests' }))
  const approve = () => screen.getByRole('button', { name: 'Approve 3' })
  await open()
  for (let left = 2; left > 0; left--) {
    expect(approve()).toHaveProperty('disabled', true)
    expect(screen.getByText('To approve, first show all the values.')).toBeTruthy()
    await userEvent.click(screen.getAllByRole('button', { name: 'Show 1 more' })[0])
  }
  expect(approve()).toHaveProperty('disabled', false)
  // Opened again, the lists are short again.
  await userEvent.click(screen.getByRole('button', { name: 'Cancel' }))
  await open()
  expect(approve()).toHaveProperty('disabled', true)
})
