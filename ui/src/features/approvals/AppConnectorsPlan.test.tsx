import { screen, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { mockApi, renderApp } from '../../test/api'
import { appConnectorsPlan, me } from '../../test/fixtures'

afterEach(() => vi.unstubAllGlobals())

const ID = appConnectorsPlan.id
const QUESTION = 'Let the app Team board call Fake as the people using it?'

function open(over: Record<string, unknown> = {}) {
  const planned = { ...appConnectorsPlan.planned, app: { ...appConnectorsPlan.planned.app, ...over } }
  mockApi({ 'GET /api/me': { body: me }, [`GET /api/plans/${ID}`]: { body: { ...appConnectorsPlan, planned } } } as Parameters<typeof mockApi>[0])
  renderApp(`/approvals/${ID}`)
}

const items = (card: HTMLElement, name: string) => within(within(card).getByRole('list', { name })).getAllByRole('listitem')

describe('An app-connectors plan on its approval page', () => {
  it('asks to let the app call as each person, linked to its page', async () => {
    open()
    const card = await screen.findByRole('article', { name: QUESTION })
    expect(within(card).getByRole('link', { name: 'Team board' }).getAttribute('href')).toBe('/apps/board')
    expect(within(within(card).getByRole('list', { name: 'What happens' })).getByText('Runs as each person')).toBeTruthy()
    expect(within(card).getByRole('button', { name: 'Allow calls' })).toBeTruthy()
  })

  it('says a write no rule checks asks the person each time, not the job words', async () => {
    open()
    const card = await screen.findByRole('article', { name: QUESTION })
    const calls = items(card, 'Calls it may make')
    expect(calls[0].textContent).not.toContain('approves each call')
    expect(calls[1].textContent).toContain('No rule checks its arguments, so the person using the app approves each call.')
    expect(within(card).getByText('No rules. Each write is approved by the person using the app.')).toBeTruthy()
    expect(card.textContent).not.toMatch(/\bjob\b/i)
  })

  it('says when the approval ends', async () => {
    open({ until: '2027-01-31T18:00:00Z' })
    const group = within(await screen.findByRole('article', { name: QUESTION })).getByRole('group', { name: 'The app' })
    expect(within(group).getByText('Sun, 31 Jan 2027, 18:00 UTC')).toBeTruthy()
  })

  it('shows nothing of the internal parameters', async () => {
    open()
    const card = await screen.findByRole('article', { name: QUESTION })
    await userEvent.click(within(card).getByRole('button', { name: 'Details' }))
    expect(card.textContent).not.toContain('vninxkthhbqt6ql4')
    expect(card.textContent).not.toContain('connectorUrl')
    expect(card.textContent).not.toContain('runsDigest')
  })
})
