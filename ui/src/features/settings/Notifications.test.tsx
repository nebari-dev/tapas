import { screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { mockApi, renderApp } from '../../test/api'
import { me } from '../../test/fixtures'

afterEach(() => vi.unstubAllGlobals())

const base = { 'GET /api/me': { body: me }, 'GET /api/info': { body: { apiDocs: false, tokenMaxDays: 0 } } }
const NAME = 'Email me what waits for me'

describe('Settings, notifications', () => {
  it('opens from the link in a mail and switches the mails off', async () => {
    const api = mockApi({ ...base, 'GET /api/notices/mail': { body: { on: true } }, 'PUT /api/notices/mail': { body: { on: false } } })
    renderApp('/settings/notifications')
    const mail = await screen.findByRole('switch', { name: NAME })
    expect(mail.getAttribute('aria-checked')).toBe('true')
    await userEvent.click(mail)
    await waitFor(() => expect(screen.getByRole('switch', { name: NAME }).getAttribute('aria-checked')).toBe('false'))
    expect(api.count('PUT', '/api/notices/mail')).toBe(1)
  })

  it('says when it could not be saved, and stays on', async () => {
    mockApi({ ...base, 'GET /api/notices/mail': { body: { on: true } }, 'PUT /api/notices/mail': { status: 500, body: { title: 'That did not work.' } } })
    renderApp('/settings/notifications')
    await userEvent.click(await screen.findByRole('switch', { name: NAME }))
    expect(await screen.findByText(/That did not work/)).toBeTruthy()
    expect(screen.getByRole('switch', { name: NAME }).getAttribute('aria-checked')).toBe('true')
  })
})
