import { screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { location, mockApi, renderApp } from '../../test/api'
import { bob, me } from '../../test/fixtures'

afterEach(() => vi.unstubAllGlobals())

const alice = { id: me.id, displayName: 'Alice' }
const bobParty = { id: bob.id, displayName: 'Bob' }
const at = '2026-12-15T09:00:00Z'
const noSteps = { rev: 0, items: [], acceptedBy: [] }

function talk(over: object = {}) {
  return { id: 't1', topic: 'Release date', starter: alice, invitee: bobParty, createdAt: at, updatedAt: at, steps: noSteps, ...over }
}

const msg = (seq: number, author: string, role: string, text: string) => ({ seq, author, role, text, createdAt: at })

describe('Talks', () => {
  // The new-chat screen needs the chat on and the person's lists; empty ones will do.
  const chatScreen = {
    'GET /api/me': { body: me },
    'GET /api/chat/status': { body: { enabled: true, template: 'chat' } },
    'GET /api/ai/agent': { body: { mode: 'platform' } },
    'GET /api/workspaces': { body: { items: [] } },
    'GET /api/connectors': { body: { items: [] } },
    'GET /api/jobs': { body: { items: [] } },
    'GET /api/files': { body: { path: '', entries: [] } },
  }

  it('is reached from the new-chat screen where talks are on, never from the sidebar', async () => {
    mockApi({ ...chatScreen, 'GET /api/talks': { body: { items: [] } } })
    renderApp('/chat')
    const link = await screen.findByRole('link', { name: /Talk it through with someone/ })
    expect(link.getAttribute('href')).toBe('/talks')
    expect(within(document.getElementById('side-nav')!).queryByRole('link', { name: /Talk/ })).toBeNull()
  })

  it('is not offered on the new-chat screen while talks are off', async () => {
    const api = mockApi({ ...chatScreen, 'GET /api/talks': { status: 404, body: { title: 'Talks are turned off on this platform.' } } })
    renderApp('/chat')
    await screen.findByRole('heading', { level: 1, name: 'How can I help?' })
    await waitFor(() => expect(api.count('GET', '/api/talks')).toBe(1))
    expect(screen.queryByRole('link', { name: /Talk it through/ })).toBeNull()
  })

  it('starts a talk with a person picked from the directory', async () => {
    const api = mockApi({
      'GET /api/me': { body: me },
      'GET /api/talks': { body: { items: [] } },
      'GET /api/directory': { body: { people: [{ id: bob.id, displayName: 'Bob', email: bob.email }], groups: [] } },
      'POST /api/talks': { status: 201, body: talk() },
      'GET /api/talks/t1': { body: { talk: talk(), messages: [] } },
    })
    renderApp('/talks')
    await userEvent.type(await screen.findByRole('combobox', { name: 'Talk with' }), 'bob')
    await userEvent.click(await screen.findByRole('option', { name: /Bob/ }))
    await userEvent.type(screen.getByLabelText('What about'), 'Release date')
    await userEvent.click(screen.getByRole('button', { name: 'Start talk' }))
    await waitFor(() => expect(location()).toBe('/talks/t1'))
    expect(api.calls.find((c) => c.method === 'POST')?.body).toEqual({ invitee: bob.id, topic: 'Release date' })
  })

  it('says what is missing when a talk is started too early, and sends nothing', async () => {
    const api = mockApi({ 'GET /api/me': { body: me }, 'GET /api/talks': { body: { items: [] } } })
    renderApp('/talks')
    await userEvent.click(await screen.findByRole('button', { name: 'Start talk' }))
    expect(await screen.findByText('Pick the person to talk with and say what the talk is about.')).toBeTruthy()
    expect(api.calls.some((c) => c.method === 'POST')).toBe(false)
  })

  it('lists the talks you are in, with the other person', async () => {
    mockApi({ 'GET /api/me': { body: me }, 'GET /api/talks': { body: { items: [talk()] } } })
    renderApp('/talks')
    const row = await screen.findByRole('link', { name: /Release date/ })
    expect(row.textContent).toContain('Bob')
    expect(row.getAttribute('href')).toBe('/talks/t1')
  })

  it('shows who said what and sends your message, with the facilitator reply', async () => {
    const reply = msg(3, '', 'facilitator', 'Alice, you want Friday. Bob, is that right?')
    const api = mockApi({
      'GET /api/me': { body: me },
      'GET /api/talks': { body: { items: [talk()] } },
      'GET /api/talks/t1': [
        { body: { talk: talk(), messages: [msg(1, bob.id, 'invitee', 'Friday is too early.')] } },
        { body: { talk: talk(), messages: [msg(1, bob.id, 'invitee', 'Friday is too early.'), msg(2, me.id, 'starter', 'I want Friday.'), reply] } },
      ],
      'POST /api/talks/t1/messages': { status: 201, body: { message: msg(2, me.id, 'starter', 'I want Friday.'), reply } },
    })
    renderApp('/talks/t1')
    const first = await screen.findByText('Friday is too early.')
    expect(first.closest('article')?.textContent).toContain('Bob')
    await userEvent.type(screen.getByLabelText('Your message'), 'I want Friday.')
    await userEvent.click(screen.getByRole('button', { name: 'Send' }))
    const answer = await screen.findByText('Alice, you want Friday. Bob, is that right?')
    expect(answer.closest('article')?.textContent).toContain('Facilitator (AI)')
    expect(api.calls.find((c) => c.method === 'POST')?.body).toEqual({ text: 'I want Friday.' })
  })

  it('says to write something when Send is pressed on an empty message, and sends nothing', async () => {
    const api = mockApi({ 'GET /api/me': { body: me }, 'GET /api/talks/t1': { body: { talk: talk(), messages: [] } } })
    renderApp('/talks/t1')
    await userEvent.click(await screen.findByRole('button', { name: 'Send' }))
    expect(await screen.findByText('Write your message first.')).toBeTruthy()
    expect(api.calls.some((c) => c.method === 'POST')).toBe(false)
  })

  it('shows the proposed next steps and accepts them', async () => {
    const steps = { rev: 2, items: [{ what: 'Fix the tests', owner: bobParty, due: '2026-12-18' }], acceptedBy: [bob.id] }
    const api = mockApi({
      'GET /api/me': { body: me },
      'GET /api/talks': { body: { items: [talk()] } },
      'GET /api/talks/t1': { body: { talk: talk({ steps }), messages: [] } },
      'POST /api/talks/t1/accept': { body: talk({ steps: { ...steps, acceptedBy: [bob.id, me.id] }, agreedAt: at }) },
    })
    renderApp('/talks/t1')
    const card = (await screen.findByRole('heading', { name: 'Next steps' })).closest('section') as HTMLElement
    expect(card.textContent).toContain('Fix the tests')
    expect(card.textContent).toContain('Bob')
    expect(card.textContent).toContain('2026-12-18')
    expect(card.textContent).toContain('Bob accepted')
    await userEvent.click(within(card).getByRole('button', { name: 'Accept next steps' }))
    await waitFor(() => expect(api.calls.find((c) => c.method === 'POST')?.body).toEqual({ rev: 2 }))
    expect(await screen.findByText(/You both accepted these next steps/)).toBeTruthy()
    expect(screen.queryByLabelText('Your message')).toBeNull()
  })
})
