import { screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { mockApi, renderApp } from '../../test/api'
import { me } from '../../test/fixtures'

afterEach(() => vi.unstubAllGlobals())

const ask = {
  app: { id: 'a-1', name: 'board', displayName: 'Team board', owner: 'alice-e8cedb8d', ownerName: 'Alice' },
  plan: 'plan-7',
  calls: [
    { tool: 'fake__echo', connector: 'fake', connectorName: 'Fake', mode: 'read' },
    { tool: 'fake__post', connector: 'fake', connectorName: 'Fake', mode: 'write' },
    { tool: 'fake__merge', connector: 'fake', connectorName: 'Fake', mode: 'write' },
  ],
  rules: [{ tool: 'fake__merge', title: 'Limits on fake__merge', description: 'Only to repository "docs".' }],
  agreed: false,
}

function api(routes: Parameters<typeof mockApi>[0] = {}) {
  return mockApi({
    'GET /api/me': { body: me },
    'GET /api/connectors': { body: { items: [] } },
    'GET /api/app-calls/consents': { body: [] },
    ...routes,
  })
}

describe('An app asking to use your accounts', () => {
  it('names the app and its owner and says what each call may do', async () => {
    api({ 'GET /api/app-calls/apps/a-1': { body: ask } })
    renderApp('/settings/connections?app=a-1')
    const card = await screen.findByRole('region', { name: 'Team board wants to use your accounts' })
    expect(card.textContent).toContain('Alice made this app')
    expect(card.textContent).toContain('The app gets what it reads as you, and can keep it and show it to others.')
    expect(card.textContent).toContain("The app's code can change after you allow it, and you may not be asked again.")
    const calls = within(within(card).getByRole('list', { name: 'What it may do as you' })).getAllByRole('listitem')
    expect(calls.map((li) => li.textContent)).toEqual([
      'Read with echo in Fake',
      'Change things with post in Fake. You approve each change.',
      'Change things with merge in Fake without asking you each time, only within its limits: Only to repository "docs".',
    ])
    expect(within(card).getByRole('button', { name: 'Allow' })).toBeTruthy()
    expect(card.textContent).not.toMatch(/Tapas/)
  })

  it('agrees to the list it showed, and says so', async () => {
    const calls = api({
      'GET /api/app-calls/apps/a-1': [{ body: ask }, { body: { ...ask, agreed: true, agreedAt: '2027-01-04T09:00:00Z' } }],
      'PUT /api/app-calls/apps/a-1/consent': { body: { ...ask, agreed: true, agreedAt: '2027-01-04T09:00:00Z' } },
    })
    renderApp('/settings/connections?app=a-1')
    const card = await screen.findByRole('region', { name: 'Team board wants to use your accounts' })
    await userEvent.click(within(card).getByRole('button', { name: 'Allow' }))
    await waitFor(() => expect(calls.calls.find((c) => c.method === 'PUT')?.body).toEqual({ plan: 'plan-7' }))
    expect(await within(card).findByText(/You allowed this on 4 Jan 2027/)).toBeTruthy()
    expect(within(card).getByRole('button', { name: 'Take back' })).toBeTruthy()
  })

  it('says when the app is not there to agree to', async () => {
    api({ 'GET /api/app-calls/apps/a-1': { status: 404, body: { title: 'App not found.' } } })
    renderApp('/settings/connections?app=a-1')
    expect(await screen.findByText('This app is not available to you, or its owner has not approved what it may do.')).toBeTruthy()
  })
})

describe('Apps that use your accounts', () => {
  it('lists each app you allowed, and takes one back', async () => {
    const calls = api({
      'GET /api/app-calls/consents': { body: [{ ...ask, agreed: true, agreedAt: '2027-01-04T09:00:00Z' }] },
      'DELETE /api/app-calls/apps/a-1/consent': { status: 204 },
    })
    renderApp('/settings/connections')
    const list = await screen.findByRole('list', { name: 'Apps that use your accounts' })
    const row = within(list).getByRole('listitem', { name: 'Team board' })
    expect(row.textContent).toContain('By Alice')
    await userEvent.click(within(row).getByRole('button', { name: 'Take back Team board' }))
    await userEvent.click(await screen.findByRole('button', { name: 'Take back' }))
    await waitFor(() => expect(calls.count('DELETE', '/api/app-calls/apps/a-1/consent')).toBe(1))
  })

  it('lists an app that is not available now, and takes it back', async () => {
    const gone = { app: ask.app, plan: 'plan-7', calls: [], rules: [], agreed: true, agreedAt: '2027-01-04T09:00:00Z', unavailable: true }
    const calls = api({ 'GET /api/app-calls/consents': { body: [gone] }, 'DELETE /api/app-calls/apps/a-1/consent': { status: 204 } })
    renderApp('/settings/connections')
    const row = within(await screen.findByRole('list', { name: 'Apps that use your accounts' })).getByRole('listitem', { name: 'Team board' })
    expect(row.textContent).toContain('By Alice. Allowed since 4 Jan 2027. It cannot use your accounts now, but may again later unless you take it back.')
    await userEvent.click(within(row).getByRole('button', { name: 'Take back Team board' }))
    await userEvent.click(await screen.findByRole('button', { name: 'Take back' }))
    await waitFor(() => expect(calls.count('DELETE', '/api/app-calls/apps/a-1/consent')).toBe(1))
  })

  it('shows nothing of apps where they cannot use accounts', async () => {
    mockApi({ 'GET /api/me': { body: me }, 'GET /api/connectors': { body: { items: [] } } })
    renderApp('/settings/connections')
    await screen.findByText('No connectors yet')
    expect(screen.queryByRole('list', { name: 'Apps that use your accounts' })).toBeNull()
  })
})
