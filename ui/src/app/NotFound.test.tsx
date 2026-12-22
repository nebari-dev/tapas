import { screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { location, mockApi, renderApp } from '../test/api'
import { me } from '../test/fixtures'

afterEach(() => vi.unstubAllGlobals())

describe('an address the web UI has no page for', () => {
  it.each(['/workflows', '/no-such-page', '/apps/demo/extra'])('says %s was not found and links Home', async (path) => {
    mockApi({ 'GET /api/me': { body: me } })
    renderApp(path)
    expect(await screen.findByRole('heading', { name: 'Page not found' })).toBeTruthy()
    await userEvent.click(screen.getByRole('link', { name: 'Go to Home' }))
    await waitFor(() => expect(location()).toBe('/'))
  })
})
