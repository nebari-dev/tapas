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
      changes: [{ field: 'text', from: '', to: `"${text}"` }],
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
