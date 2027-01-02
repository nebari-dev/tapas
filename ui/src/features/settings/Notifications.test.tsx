import { screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { mockApi, renderApp } from '../../test/api'
import { me } from '../../test/fixtures'

afterEach(() => vi.unstubAllGlobals())

const on = { mail: true, slackRuns: true }
const base = { 'GET /api/me': { body: me }, 'GET /api/info': { body: { apiDocs: false, tokenMaxDays: 0 } }, 'GET /api/notices/settings': { body: on } }
const MAIL = 'Email me what waits for me'
const SLACK = 'Tell me in Slack how my job runs ended'
const checked = (name: string) => screen.getByRole('switch', { name }).getAttribute('aria-checked')

describe('Settings, notifications', () => {
  it.each([
    [MAIL, SLACK, { mail: false, slackRuns: true }],
    [SLACK, MAIL, { mail: true, slackRuns: false }],
  ])('opens from the link in a mail and switches "%s" off alone', async (name, other, saved) => {
    const api = mockApi({ ...base, 'PUT /api/notices/settings': { body: saved } })
    renderApp('/settings/notifications')
    await userEvent.click(await screen.findByRole('switch', { name }))
    await waitFor(() => expect(checked(name)).toBe('false'))
    expect(checked(other)).toBe('true')
    expect(api.calls.find((c) => c.method === 'PUT')?.body).toEqual(saved)
  })

  it('says when it could not be saved, and stays on', async () => {
    mockApi({ ...base, 'PUT /api/notices/settings': { status: 500, body: { title: 'That did not work.' } } })
    renderApp('/settings/notifications')
    await userEvent.click(await screen.findByRole('switch', { name: MAIL }))
    expect(await screen.findByText(/That did not work/)).toBeTruthy()
    expect(checked(MAIL)).toBe('true')
  })
})
