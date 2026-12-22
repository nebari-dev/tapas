import { screen, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { describe, expect, it } from 'vitest'
import type { PersonQuestion } from '../../api'
import { mockApi, renderApp } from '../../test/api'
import { me } from '../../test/fixtures'

const asked: PersonQuestion = {
  id: 'q1',
  workflow: 'Talk',
  owner: 'Alice',
  ownerIsYou: false,
  question: 'What is your view on the release date?',
  context: 'Alice wants Friday.',
  choices: ['Friday', 'Monday'],
  state: 'open',
  askedAt: new Date().toISOString(),
}

function api(more: Record<string, unknown> = {}) {
  return mockApi({
    'GET /api/me': { body: me },
    'GET /api/questions': { body: { items: [asked] } },
    'GET /api/workspaces': { body: { items: [] } },
    'GET /api/jobs': { body: { items: [] } },
    'GET /api/job-runs': { body: { items: [] } },
    'GET /api/shared': { body: { items: [] } },
    'POST /api/questions/q1/answer': { body: { ...asked, state: 'answered', answer: 'Friday' } },
    'POST /api/questions/q1/decline': { body: { ...asked, state: 'declined' } },
    ...more,
  } as Parameters<typeof mockApi>[0])
}

describe('Questions on Activity', () => {
  it('shows each as one line, with the workflow and its owner, linking to its thread', async () => {
    api()
    renderApp('/activity')
    const waiting = await screen.findByRole('region', { name: 'Waiting on you' })
    const link = await within(waiting).findByRole('link', { name: "Alice's workflow Talk asks: What is your view on the release date?" })
    expect(link.getAttribute('href')).toBe('/questions/q1')
    expect(screen.getByText(/1 question waits on your answer/)).toBeTruthy()
  })

  it('answers by picking a choice', async () => {
    const m = api()
    renderApp('/activity')
    await userEvent.click(await screen.findByRole('button', { name: 'Answer' }))
    const dialog = await screen.findByRole('alertdialog')
    expect(within(dialog).getByText('Alice wants Friday.')).toBeTruthy()
    expect((within(dialog).getByRole('button', { name: 'Send answer' }) as HTMLButtonElement).disabled).toBe(true)
    await userEvent.click(within(dialog).getByRole('button', { name: 'Friday' }))
    await userEvent.click(within(dialog).getByRole('button', { name: 'Send answer' }))
    await screen.findByText(/Nothing waits on you|Waiting on you/)
    expect(m.calls.find((c) => c.method === 'POST' && c.path === '/api/questions/q1/answer')?.body).toEqual({ answer: 'Friday' })
  })

  it('declines after asking', async () => {
    const m = api()
    renderApp('/activity')
    await userEvent.click(await screen.findByRole('button', { name: 'Decline' }))
    const dialog = await screen.findByRole('alertdialog')
    expect(within(dialog).getByText("Alice's workflow Talk is told you declined, and nothing else.")).toBeTruthy()
    await userEvent.click(within(dialog).getByRole('button', { name: 'Decline' }))
    expect(m.count('POST', '/api/questions/q1/decline')).toBe(1)
  })
})

describe('What a workflow tells you', () => {
  it('shows in the recent list, not as waiting on you, with no buttons', async () => {
    api({
      'GET /api/questions': { body: { items: [] } },
      'GET /api/notices': {
        body: {
          items: [
            { id: 'n1', workflow: 'Talk', owner: 'Alice', ownerIsYou: false, text: 'The talk has ended. Both accepted the next steps.', link: '/files/Workflows/talk', sentAt: new Date().toISOString() },
            { id: 'n2', workflow: 'Talk', owner: 'Alice', ownerIsYou: false, text: 'A line with no link.', sentAt: new Date(Date.now() - 60_000).toISOString() },
          ],
        },
      },
    })
    renderApp('/activity')
    const feed = await screen.findByRole('region', { name: 'Last 30 days' })
    const link = await within(feed).findByRole('link', { name: 'The talk has ended. Both accepted the next steps.' })
    expect(link.getAttribute('href')).toBe('/files/Workflows/talk')
    expect(within(feed).getByText('A line with no link.').closest('a')).toBeNull()
    expect(within(feed).getAllByText("From Alice's workflow Talk")).toHaveLength(2)
    const waiting = screen.getByRole('region', { name: 'Waiting on you' })
    expect(within(waiting).queryByText(/The talk has ended/)).toBeNull()
    expect(screen.queryByRole('button', { name: 'Answer' })).toBeNull()
  })
})

describe('A question thread', () => {
  it('shows the question and the workflow’s other questions to the person, with their answers', async () => {
    const earlier: PersonQuestion = { ...asked, id: 'q0', question: 'Can we talk this week?', state: 'answered', answer: 'Yes, Thursday.', choices: [], context: '' }
    api({ 'GET /api/questions/q1': { body: { question: asked, thread: [asked, earlier] } } })
    renderApp('/questions/q1')
    expect(await screen.findByRole('heading', { level: 1, name: "Alice's workflow Talk asks" })).toBeTruthy()
    expect(screen.getByText('Can we talk this week?')).toBeTruthy()
    expect(screen.getByText('Yes, Thursday.')).toBeTruthy()
    expect(screen.getByRole('button', { name: 'Answer' })).toBeTruthy()
    expect(screen.getByRole('link', { name: 'Back to your activity' })).toBeTruthy()
  })

  it('says why when the question cannot be read, with a way back', async () => {
    api({ 'GET /api/questions/q9': { status: 404, body: { title: 'No such question.' } } })
    renderApp('/questions/q9')
    expect(await screen.findByText(/No such question\./)).toBeTruthy()
    expect(screen.getByRole('link', { name: 'See your activity' })).toBeTruthy()
  })
})
