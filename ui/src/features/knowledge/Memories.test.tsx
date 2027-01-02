import { screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { describe, expect, it } from 'vitest'
import type { MemoryView } from '../../api'
import { mockApi, renderApp } from '../../test/api'
import { me } from '../../test/fixtures'

const likesGo: MemoryView = { id: 'm1', text: 'Prefers Go over Python for services', createdAt: '2026-11-27T09:00:00Z', updatedAt: '2026-11-27T09:00:00Z' }
const staging: MemoryView = { id: 'm2', text: 'Deploys go to the staging cluster first', createdAt: '2026-11-20T09:00:00Z', updatedAt: '2026-11-21T09:00:00Z' }

function setup(routes: Parameters<typeof mockApi>[0] = {}) {
  return mockApi({
    'GET /api/me': { body: me },
    'GET /api/memories': { body: [likesGo, staging] },
    ...routes,
  })
}

describe('Knowledge, Memories', () => {
  it('lists what is remembered with the day each memory was saved', async () => {
    setup()
    renderApp('/knowledge/memories')
    const list = await screen.findByRole('list', { name: 'Memories' })
    const rows = within(list).getAllByRole('listitem')
    expect(rows).toHaveLength(2)
    expect(within(rows[0]).getByText('Prefers Go over Python for services')).toBeTruthy()
    expect(within(rows[0]).getByText('27 Nov 2026')).toBeTruthy()
    expect(within(rows[1]).getByText('Deploys go to the staging cluster first')).toBeTruthy()
    expect(screen.getByText(/What the chat and your coding agents remember about you/)).toBeTruthy()
  })

  it('says nothing is remembered yet and how to add a memory', async () => {
    setup({ 'GET /api/memories': { body: [] } })
    renderApp('/knowledge/memories')
    expect(await screen.findByText('Nothing remembered yet.')).toBeTruthy()
    expect(screen.getAllByText(/remember that/).length).toBeGreaterThan(0)
    expect(screen.queryByRole('list', { name: 'Memories' })).toBeNull()
  })

  it('shows a banner and no list when memory is off on the platform', async () => {
    setup({ 'GET /api/memories': { status: 404, body: { title: 'Memory is off on this platform.', status: 404 } } })
    renderApp('/knowledge/memories')
    expect(await screen.findByText('Memory is off on this platform.')).toBeTruthy()
    expect(screen.queryByRole('list', { name: 'Memories' })).toBeNull()
  })

  it('shows the off state as information, not as an error', async () => {
    setup({ 'GET /api/memories': { status: 404, body: { title: 'Memory is off on this platform.', status: 404 } } })
    renderApp('/knowledge/memories')
    const banner = (await screen.findByText('Memory is off on this platform.')).closest('.banner')
    expect(banner?.classList.contains('info')).toBe(true)
    expect(banner?.classList.contains('err')).toBe(false)
  })

  it('still shows other failures as errors', async () => {
    setup({ 'GET /api/memories': { status: 502, body: { title: 'Memory could not be reached; try again later.', status: 502 } } })
    renderApp('/knowledge/memories')
    const banner = (await screen.findByText('Memory could not be reached; try again later.')).closest('.banner')
    expect(banner?.classList.contains('err')).toBe(true)
  })

  it('deletes a memory after confirming and drops its row', async () => {
    const api = setup({
      'DELETE /api/memories/m1': { status: 204 },
      'GET /api/memories': [{ body: [likesGo, staging] }, { body: [staging] }],
    })
    renderApp('/knowledge/memories')
    const list = await screen.findByRole('list', { name: 'Memories' })
    await userEvent.click(within(list).getAllByRole('button', { name: /^Delete/ })[0])
    await userEvent.click(within(screen.getByRole('alertdialog')).getByRole('button', { name: 'Delete' }))
    await waitFor(() => expect(screen.queryByText('Prefers Go over Python for services')).toBeNull())
    expect(api.calls.some((c) => c.method === 'DELETE' && c.path === '/api/memories/m1')).toBe(true)
    expect(screen.getByText('Deploys go to the staging cluster first')).toBeTruthy()
  })

  it('says how many memories there are, and when one was last changed', async () => {
    setup()
    renderApp('/knowledge/memories')
    const list = await screen.findByRole('list', { name: 'Memories' })
    expect(screen.getByText('2 memories')).toBeTruthy()
    const rows = within(list).getAllByRole('listitem')
    expect(within(rows[0]).queryByText('Updated')).toBeNull()
    expect(within(rows[1]).getByText('Updated')).toBeTruthy()
    expect(within(rows[1]).getByText('21 Nov 2026')).toBeTruthy()
  })

  it('searches a short list too, and the clear button brings every memory back', async () => {
    setup()
    renderApp('/knowledge/memories')
    const box = await screen.findByRole('searchbox', { name: 'Search memories' })
    await userEvent.type(box, 'staging')
    expect(within(screen.getByRole('list', { name: 'Memories' })).getAllByRole('listitem')).toHaveLength(1)
    expect(screen.getByText('1 of 2 memories')).toBeTruthy()
    await userEvent.click(screen.getByRole('button', { name: 'Clear search' }))
    expect(within(screen.getByRole('list', { name: 'Memories' })).getAllByRole('listitem')).toHaveLength(2)
    expect(document.activeElement).toBe(box)
  })

  it('has no search when nothing is remembered', async () => {
    setup({ 'GET /api/memories': { body: [] } })
    renderApp('/knowledge/memories')
    await screen.findByText('Nothing remembered yet.')
    expect(screen.queryByRole('searchbox', { name: 'Search memories' })).toBeNull()
  })

  it('searches a long list by its text, and says when nothing matches', async () => {
    const many: MemoryView[] = Array.from({ length: 8 }, (_, i) => ({ ...likesGo, id: `x${i}`, text: i === 3 ? 'Uses Polars for data frames' : `Fact number ${i}` }))
    setup({ 'GET /api/memories': { body: many } })
    renderApp('/knowledge/memories')
    const box = await screen.findByRole('searchbox', { name: 'Search memories' })
    expect(screen.getByText('8 memories')).toBeTruthy()
    await userEvent.type(box, 'polars')
    expect(within(screen.getByRole('list', { name: 'Memories' })).getAllByRole('listitem')).toHaveLength(1)
    expect(screen.getByText('1 of 8 memories')).toBeTruthy()
    await userEvent.clear(box)
    await userEvent.type(box, 'zzz')
    expect(screen.getByText('No memory matches "zzz".')).toBeTruthy()
    expect(screen.queryByRole('list', { name: 'Memories' })).toBeNull()
  })

  it('has no pages for 10 memories or fewer', async () => {
    const ten: MemoryView[] = Array.from({ length: 10 }, (_, i) => ({ ...likesGo, id: `x${i}`, text: `Fact number ${i}` }))
    setup({ 'GET /api/memories': { body: ten } })
    renderApp('/knowledge/memories')
    const list = await screen.findByRole('list', { name: 'Memories' })
    expect(within(list).getAllByRole('listitem')).toHaveLength(10)
    expect(screen.queryByRole('navigation', { name: 'Memory pages' })).toBeNull()
  })

  it('shows 10 memories a page past 10, and pages through them', async () => {
    const many: MemoryView[] = Array.from({ length: 23 }, (_, i) => ({ ...likesGo, id: `x${i}`, text: `Fact number ${i}` }))
    setup({ 'GET /api/memories': { body: many } })
    renderApp('/knowledge/memories')
    const list = await screen.findByRole('list', { name: 'Memories' })
    expect(within(list).getAllByRole('listitem')).toHaveLength(10)
    expect(screen.getByText('1–10 of 23 memories')).toBeTruthy()
    const pages = screen.getByRole('navigation', { name: 'Memory pages' })
    expect(within(pages).getByText('Page 1 of 3')).toBeTruthy()
    expect((within(pages).getByRole('button', { name: 'Previous page' }) as HTMLButtonElement).disabled).toBe(true)
    await userEvent.click(within(pages).getByRole('button', { name: 'Next page' }))
    await userEvent.click(within(pages).getByRole('button', { name: 'Next page' }))
    const last = within(screen.getByRole('list', { name: 'Memories' })).getAllByRole('listitem')
    expect(last).toHaveLength(3)
    expect(within(last[0]).getByText('Fact number 20')).toBeTruthy()
    expect(screen.getByText('21–23 of 23 memories')).toBeTruthy()
    expect((within(pages).getByRole('button', { name: 'Next page' }) as HTMLButtonElement).disabled).toBe(true)
  })

  it('goes back to the first page when the search changes', async () => {
    const many: MemoryView[] = Array.from({ length: 23 }, (_, i) => ({ ...likesGo, id: `x${i}`, text: `Fact number ${i}` }))
    setup({ 'GET /api/memories': { body: many } })
    renderApp('/knowledge/memories')
    await screen.findByRole('list', { name: 'Memories' })
    await userEvent.click(screen.getByRole('button', { name: 'Next page' }))
    await userEvent.type(screen.getByRole('searchbox', { name: 'Search memories' }), 'number 1')
    // "number 1" and "number 10" to "number 19": 11 matches, two pages.
    expect(screen.getByText('1–10 of 11 matching, 23 memories')).toBeTruthy()
    expect(screen.getByText('Page 1 of 2')).toBeTruthy()
  })

  it('tells a person on their own key that their agents do not use memories', async () => {
    setup({ 'GET /api/ai/agent': { body: { mode: 'own', template: 'pi', templateName: 'pi', available: true, model: 'gpt-5' } } })
    renderApp('/knowledge/memories')
    expect(await screen.findByText('Your agents run on your own key, so they do not use or add memories.')).toBeTruthy()
  })

  it('says in the confirmation that the memory can be recalled for a couple of minutes more', async () => {
    setup()
    renderApp('/knowledge/memories')
    const list = await screen.findByRole('list', { name: 'Memories' })
    await userEvent.click(within(list).getAllByRole('button', { name: /^Delete/ })[0])
    expect(within(screen.getByRole('alertdialog')).getByText(/within 2 minutes/)).toBeTruthy()
  })
})
