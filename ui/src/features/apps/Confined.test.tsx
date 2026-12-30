import { screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { mockApi, renderApp } from '../../test/api'
import { allReady, me, ws } from '../../test/fixtures'

afterEach(() => vi.unstubAllGlobals())

const app = (confined: boolean) => ws('videos', 'Videos', 'Running', allReady(), { file: 'agents/videos/app.py', filePath: '/home/user/agents/videos/app.py', confined })

describe('An app held to its own folder', () => {
  it('says so on its page, and its owner lets it out there', async () => {
    let confined = true
    const api = mockApi({
      'GET /api/me': { body: me },
      'GET /api/workspaces/videos': () => ({ body: app(confined) }),
      'DELETE /api/workspaces/videos/confined': () => {
        confined = false
        return { body: app(false) }
      },
    })
    renderApp('/apps/videos')
    expect((await screen.findByText(/opens only its own folder/)).textContent).toContain('/home/user/agents/videos')
    await userEvent.click(screen.getByRole('button', { name: 'Let it open your home folder' }))
    await waitFor(() => expect(screen.queryByText(/opens only its own folder/)).toBeNull())
    expect(api.calls.filter((c) => c.method === 'DELETE')).toHaveLength(1)
  })

  it('is not said of any other app', async () => {
    mockApi({ 'GET /api/me': { body: me }, 'GET /api/workspaces/videos': { body: app(false) } })
    renderApp('/apps/videos')
    await screen.findByRole('heading', { name: 'Videos' })
    expect(screen.queryByText(/opens only its own folder/)).toBeNull()
  })
})
