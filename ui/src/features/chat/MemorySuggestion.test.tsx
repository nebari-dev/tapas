import { QueryClientProvider } from '@tanstack/react-query'
import { render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { describe, expect, it } from 'vitest'
import { MemoryRouter } from 'react-router'
import type { MemoryView } from '../../api'
import { makeQueryClient } from '../../lib/queries'
import { mockApi } from '../../test/api'
import { MemorySuggestion } from './MemorySuggestion'

const agent = { mode: 'platform', template: 'pi', templateName: 'pi', available: true }
const tea: MemoryView = { id: 'm1', text: 'Likes tea.', createdAt: '2026-12-03T09:00:00Z', updatedAt: '2026-12-03T09:00:00Z' }
const emea = 'Is the sales lead for the EMEA region.'
const typed = "I'm the sales lead for the EMEA region, can you draft a forecast?"

function show(props: Partial<{ messageId: string; live: boolean; replied: boolean }> = {}) {
  const client = makeQueryClient()
  return render(
    <QueryClientProvider client={client}>
      <MemoryRouter>
        <MemorySuggestion messageId="msg-1" text={typed} live replied {...props} />
      </MemoryRouter>
    </QueryClientProvider>,
  )
}

function routes(memory: string, extra: Record<string, unknown> = {}) {
  return mockApi({
    'GET /api/ai/agent': { body: agent },
    'GET /api/memories': { body: [tea] },
    'POST /api/ai/memory/suggest': { body: { memory } },
    'POST /api/memories': (call) => ({ status: 201, body: [{ ...tea, id: 'm2', text: (call.body as { text: string }).text }] }),
    ...extra,
  })
}

describe('MemorySuggestion', () => {
  it('shows what the model suggests remembering, asked once with the message', async () => {
    const api = routes(emea)
    show()
    expect(await screen.findByText('Remember this in future chats?')).toBeTruthy()
    expect((screen.getByLabelText('Memory') as HTMLTextAreaElement).value).toBe(emea)
    expect(api.calls.filter((c) => c.path === '/api/ai/memory/suggest').map((c) => c.body)).toEqual([{ text: typed }])
    expect(api.count('POST', '/api/memories')).toBe(0)
  })

  it('shows nothing when the model finds nothing worth remembering', async () => {
    const api = routes('')
    show()
    await waitFor(() => expect(api.count('POST', '/api/ai/memory/suggest')).toBe(1))
    expect(screen.queryByText('Remember this in future chats?')).toBeNull()
  })

  it('asks nothing for a message from the saved conversation, or before the reply ends', async () => {
    const api = routes(emea)
    show({ live: false })
    show({ messageId: 'msg-2', replied: false })
    await waitFor(() => expect(api.count('GET', '/api/memories')).toBeGreaterThan(0))
    expect(api.count('POST', '/api/ai/memory/suggest')).toBe(0)
  })

  it('asks nothing when pi runs on the person’s own key or memory is off', async () => {
    const own = mockApi({
      'GET /api/ai/agent': { body: { ...agent, mode: 'own' } },
      'GET /api/memories': { body: [] },
      'POST /api/ai/memory/suggest': { body: { memory: emea } },
    })
    show()
    await waitFor(() => expect(own.count('GET', '/api/memories')).toBeGreaterThan(0))
    expect(own.count('POST', '/api/ai/memory/suggest')).toBe(0)

    const off = mockApi({
      'GET /api/ai/agent': { body: agent },
      'GET /api/memories': { status: 404, body: { title: 'Memory is off on this platform.', status: 404 } },
      'POST /api/ai/memory/suggest': { body: { memory: emea } },
    })
    show({ messageId: 'msg-3' })
    await waitFor(() => expect(off.count('GET', '/api/memories')).toBeGreaterThan(0))
    expect(off.count('POST', '/api/ai/memory/suggest')).toBe(0)
  })

  it('does not suggest a memory the person already has', async () => {
    const api = routes('likes  TEA')
    show()
    await waitFor(() => expect(api.count('POST', '/api/ai/memory/suggest')).toBe(1))
    expect(screen.queryByText('Remember this in future chats?')).toBeNull()
  })

  it('saves the suggestion and links to the memories', async () => {
    const api = routes(emea)
    show()
    await userEvent.click(await screen.findByRole('button', { name: 'Save' }))
    expect(await screen.findByText('Saved to memory')).toBeTruthy()
    expect(screen.getByRole('link', { name: 'View' }).getAttribute('href')).toBe('/settings/memories')
    expect(api.calls.filter((c) => c.method === 'POST' && c.path === '/api/memories').map((c) => c.body)).toEqual([{ text: emea }])
  })

  it('saves the text as the person edited it', async () => {
    const api = routes(emea)
    show()
    const box = await screen.findByLabelText('Memory')
    await userEvent.clear(box)
    await userEvent.type(box, '  Leads sales for EMEA and APAC.  ')
    await userEvent.click(screen.getByRole('button', { name: 'Save' }))
    expect(await screen.findByText('Saved to memory')).toBeTruthy()
    expect(api.calls.filter((c) => c.method === 'POST' && c.path === '/api/memories').map((c) => c.body)).toEqual([{ text: 'Leads sales for EMEA and APAC.' }])
  })

  it('cannot save an empty memory', async () => {
    routes(emea)
    show()
    await userEvent.clear(await screen.findByLabelText('Memory'))
    expect((screen.getByRole('button', { name: 'Save' }) as HTMLButtonElement).disabled).toBe(true)
  })

  it('says why a save failed and keeps the suggestion', async () => {
    routes(emea, {
      'POST /api/memories': { status: 422, body: { title: "This can't be saved to memory because it holds a Social Security number.", status: 422 } },
    })
    show()
    await userEvent.click(await screen.findByRole('button', { name: 'Save' }))
    expect((await screen.findByRole('alert')).textContent).toContain('Social Security number')
    expect(screen.getByLabelText('Memory')).toBeTruthy()
  })

  it('hides a dismissed suggestion and does not bring it back', async () => {
    const api = routes(emea)
    const first = show()
    await userEvent.click(await screen.findByRole('button', { name: 'Dismiss' }))
    expect(screen.queryByText('Remember this in future chats?')).toBeNull()
    expect(api.count('POST', '/api/memories')).toBe(0)
    first.unmount()

    // The same message, and the same suggestion for another message, stay hidden.
    show()
    show({ messageId: 'msg-9' })
    await waitFor(() => expect(api.count('POST', '/api/ai/memory/suggest')).toBe(2))
    expect(screen.queryByText('Remember this in future chats?')).toBeNull()
  })
})
