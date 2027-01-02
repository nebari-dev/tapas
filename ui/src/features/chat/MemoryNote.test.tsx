import { QueryClientProvider } from '@tanstack/react-query'
import { act, render, screen, waitFor } from '@testing-library/react'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { MemoryRouter } from 'react-router'
import type { MemoryView } from '../../api'
import { makeQueryClient } from '../../lib/queries'
import { mockApi } from '../../test/api'
import { MEMORY_WAIT_MS, MemoryNote } from './MemoryNote'

const agent = { mode: 'platform', template: 'pi', templateName: 'pi', available: true }
const polars: MemoryView = { id: 'm1', text: 'I prefer Polars over pandas', createdAt: '2026-12-03T09:00:00Z', updatedAt: '2026-12-03T09:00:00Z' }
const off = { status: 404, body: { title: 'Memory is off on this platform.', status: 404 } }

function show(props: { live: boolean; replied: boolean; said?: string }) {
  const client = makeQueryClient()
  const tree = (p: typeof props) => (
    <QueryClientProvider client={client}>
      <MemoryRouter>
        <MemoryNote said="I prefer Polars over pandas" {...p} />
      </MemoryRouter>
    </QueryClientProvider>
  )
  const view = render(tree(props))
  return { ...view, set: (p: typeof props) => view.rerender(tree(p)) }
}

describe('MemoryNote', () => {
  afterEach(() => vi.useRealTimers())

  it('says a save is under way while pi replies, then that it was saved once the memory is listed', async () => {
    mockApi({ 'GET /api/ai/agent': { body: agent }, 'GET /api/memories': [{ body: [] }, { body: [polars] }] })
    const view = show({ live: true, replied: false })
    expect(await screen.findByText('Saving to memory')).toBeTruthy()
    view.set({ live: true, replied: true })
    expect(await screen.findByText('Saved to memory', undefined, { timeout: 8000 })).toBeTruthy()
    expect(screen.getByRole('link', { name: 'View' }).getAttribute('href')).toBe('/knowledge/memories')
  }, 10_000)

  it('says the memory was not saved when it never appears', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true })
    mockApi({ 'GET /api/ai/agent': { body: agent }, 'GET /api/memories': { body: [] } })
    show({ live: true, replied: true })
    expect(await screen.findByText('Saving to memory')).toBeTruthy()
    await act(async () => {
      await vi.advanceTimersByTimeAsync(MEMORY_WAIT_MS + 100)
    })
    expect(await screen.findByText('Not saved to memory')).toBeTruthy()
    expect(screen.getByRole('link', { name: 'See your memories' }).getAttribute('href')).toBe('/knowledge/memories')
  })

  it('says at once that a text is too long to save, and does not wait for it', async () => {
    const api = mockApi({ 'GET /api/ai/agent': { body: agent }, 'GET /api/memories': { body: [polars] } })
    const view = show({ live: true, replied: false, said: 'x'.repeat(1240) })
    const note = 'Not saved to memory. A memory holds at most 1,000 characters, and this has 1,240.'
    expect(await screen.findByText(note)).toBeTruthy()
    const reads = api.count('GET', '/api/memories')
    view.set({ live: true, replied: true, said: 'x'.repeat(1240) })
    expect(screen.getByText(note)).toBeTruthy()
    expect(api.count('GET', '/api/memories')).toBe(reads)
  })

  it('counts a new memory whose wording the memory service changed', async () => {
    mockApi({
      'GET /api/ai/agent': { body: agent },
      'GET /api/memories': [{ body: [] }, { body: [{ ...polars, text: 'I prefer Polars over pandas.' }] }],
    })
    show({ live: true, replied: true })
    expect(await screen.findByText('Saved to memory')).toBeTruthy()
  })

  it('shows a saved conversation\'s message as saved only while its memory is still there', async () => {
    mockApi({ 'GET /api/ai/agent': { body: agent }, 'GET /api/memories': { body: [polars] } })
    const first = show({ live: false, replied: true })
    expect(await screen.findByText('Saved to memory')).toBeTruthy()
    first.unmount()

    const api = mockApi({ 'GET /api/ai/agent': { body: agent }, 'GET /api/memories': { body: [] } })
    show({ live: false, replied: true })
    await waitFor(() => expect(api.count('GET', '/api/memories')).toBeGreaterThan(0))
    await waitFor(() => expect(api.count('GET', '/api/ai/agent')).toBeGreaterThan(0))
    expect(screen.queryByRole('status')).toBeNull()
  })

  it('shows nothing when memory is off, or when pi runs on the person\'s own key', async () => {
    const api = mockApi({ 'GET /api/ai/agent': { body: agent }, 'GET /api/memories': off })
    const first = show({ live: true, replied: true })
    await waitFor(() => expect(api.count('GET', '/api/memories')).toBeGreaterThan(0))
    expect(screen.queryByRole('status')).toBeNull()
    first.unmount()

    const own = mockApi({ 'GET /api/ai/agent': { body: { ...agent, mode: 'own' } }, 'GET /api/memories': { body: [polars] } })
    show({ live: true, replied: true })
    await waitFor(() => expect(own.count('GET', '/api/ai/agent')).toBeGreaterThan(0))
    expect(screen.queryByRole('status')).toBeNull()
  })
})
