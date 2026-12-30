import { screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { describe, expect, it } from 'vitest'
import { mockApi, renderApp } from '../../test/api'
import { allReady, me, templates, ws } from '../../test/fixtures'
import type { Workspace } from '../../api'

const TOOLS = {
  tools: [
    { name: 'app-abcdefghij__lookup', description: 'Finds a note', readOnly: true },
    { name: 'app-abcdefghij__save', description: 'Saves a note', readOnly: false },
  ],
}

describe('App page tools', () => {
  function open(over: Partial<Workspace>, routes: Record<string, { status?: number; body: object }> = {}) {
    const app = ws('notes', 'Notes', 'Running', allReady(), over)
    return mockApi({
      'GET /api/me': { body: me },
      'GET /api/sizes': { body: { items: [] } },
      'GET /api/templates': { body: { items: templates } },
      'GET /api/workspaces/notes': { body: app },
      ...routes,
    })
  }

  it('offers the tools at a path, then lists them', async () => {
    const api = open(
      { toolsAvailable: true },
      {
        'PUT /api/workspaces/notes/tools': { body: ws('notes', 'Notes', 'Running', allReady(), { toolsAvailable: true, toolsPath: '/mcp' }) },
        'GET /api/workspaces/notes/tools': { body: TOOLS },
      },
    )
    renderApp('/apps/notes')
    await userEvent.click(await screen.findByRole('button', { name: 'Offer tools' }))
    await userEvent.type(screen.getByLabelText('Tools path'), '/mcp')
    await userEvent.click(screen.getByRole('button', { name: 'Save tools path' }))
    await waitFor(() => expect(api.calls.find((c) => c.method === 'PUT')?.body).toEqual({ path: '/mcp' }))
    expect(await screen.findByText('lookup')).toBeTruthy()
    expect(screen.getByText('app-abcdefghij__')).toBeTruthy()
    expect(screen.getByText('Read only')).toBeTruthy()
    expect(screen.getByText('Asks first')).toBeTruthy()
  })

  it('stops offering them', async () => {
    const api = open(
      { toolsAvailable: true, toolsPath: '/mcp' },
      {
        'GET /api/workspaces/notes/tools': { body: TOOLS },
        'PUT /api/workspaces/notes/tools': { body: ws('notes', 'Notes', 'Running', allReady(), { toolsAvailable: true }) },
      },
    )
    renderApp('/apps/notes')
    await userEvent.click(await screen.findByRole('button', { name: 'Stop offering tools' }))
    await waitFor(() => expect(api.calls.find((c) => c.method === 'PUT')?.body).toEqual({ path: '' }))
    expect(await screen.findByRole('button', { name: 'Offer tools' })).toBeTruthy()
  })

  it('says why the list is not there', async () => {
    open(
      { toolsAvailable: true, toolsPath: '/mcp' },
      {
        'GET /api/workspaces/notes/tools': {
          status: 409,
          body: { title: 'Notes is not running, so the call was not made. Ask its owner to start it, then try again.', status: 409 },
        },
      },
    )
    renderApp('/apps/notes')
    expect(await screen.findByText(/Notes is not running/)).toBeTruthy()
  })

  it('asks a stopped app nothing and says to start it', async () => {
    const api = open({ toolsAvailable: true, toolsPath: '/mcp', phase: 'Stopped' })
    renderApp('/apps/notes')
    expect(await screen.findByText('Start the app to see its tools.')).toBeTruthy()
    expect(api.count('GET', '/api/workspaces/notes/tools')).toBe(0)
  })

  it('shows nothing where apps cannot offer tools', async () => {
    open({ toolsAvailable: false })
    renderApp('/apps/notes')
    expect(await screen.findByText('What you asked for')).toBeTruthy()
    expect(screen.queryByRole('button', { name: 'Offer tools' })).toBeNull()
  })
})
