import { screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { describe, expect, it } from 'vitest'
import { mockApi, renderApp } from '../../test/api'
import { allReady, me, templates, ws } from '../../test/fixtures'
import type { Workspace } from '../../api'

const SPENDS = /Its model calls count as yours, whoever uses the app/

describe('App page model access', () => {
  function open(over: Partial<Workspace>, put?: { status?: number; body: object }) {
    const app = ws('approvals', 'Approvals', 'Running', allReady(), { apiAccess: 'ReadWrite', ...over })
    return mockApi({
      'GET /api/me': { body: me },
      'GET /api/sizes': { body: { items: [] } },
      'GET /api/templates': { body: { items: templates } },
      'GET /api/workspaces/approvals': { body: app },
      ...(put ? { 'PUT /api/workspaces/approvals/model-access': put } : {}),
    })
  }

  it('turns model access on, saying whose calls they are', async () => {
    const api = open(
      { modelAccess: false, modelAccessAvailable: true },
      { body: ws('approvals', 'Approvals', 'Running', allReady(), { apiAccess: 'ReadWrite', modelAccess: true, modelAccessAvailable: true }) },
    )
    renderApp('/apps/approvals')
    expect(await screen.findByText('Model access')).toBeTruthy()
    expect(screen.getByText(SPENDS)).toBeTruthy()
    await userEvent.click(screen.getByRole('button', { name: 'Turn on model access' }))
    await waitFor(() => expect(api.calls.find((c) => c.method === 'PUT')?.body).toEqual({ modelAccess: true }))
    expect(await screen.findByRole('button', { name: 'Turn off model access' })).toBeTruthy()
  })

  it('says that an app without API access restarts for its own token, and one with access does not', async () => {
    open({ modelAccess: false, modelAccessAvailable: true, apiAccess: 'None' })
    const { unmount } = renderApp('/apps/approvals')
    expect(await screen.findByText(/its token can only call the model, and turning this on or off restarts the app/)).toBeTruthy()
    unmount()
    open({ modelAccess: false, modelAccessAvailable: true })
    renderApp('/apps/approvals')
    expect(await screen.findByText(SPENDS)).toBeTruthy()
    expect(screen.queryByText(/restarts the app/)).toBeNull()
  })

  it('says what turning it on ends before the owner does so', async () => {
    const notice = 'The agent in a Slack channel made this app.'
    open({ modelAccess: false, modelAccessAvailable: true, modelAccessNotice: notice })
    renderApp('/apps/approvals')
    const button = await screen.findByRole('button', { name: 'Turn on model access' })
    expect(screen.getByText(notice).compareDocumentPosition(button) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
  })

  it('turns it off', async () => {
    const api = open(
      { modelAccess: true, modelAccessAvailable: true },
      { body: ws('approvals', 'Approvals', 'Running', allReady(), { apiAccess: 'ReadWrite', modelAccess: false, modelAccessAvailable: true }) },
    )
    renderApp('/apps/approvals')
    await userEvent.click(await screen.findByRole('button', { name: 'Turn off model access' }))
    await waitFor(() => expect(api.calls.find((c) => c.method === 'PUT')?.body).toEqual({ modelAccess: false }))
    expect(await screen.findByRole('button', { name: 'Turn on model access' })).toBeTruthy()
  })

  it('shows why it cannot be turned on', async () => {
    open(
      { modelAccess: false, modelAccessAvailable: true },
      {
        status: 422,
        body: {
          title: 'Unprocessable Entity',
          status: 422,
          errors: [{ location: 'body.modelAccess', message: 'An app other people edit cannot call the model as you.' }],
        },
      },
    )
    renderApp('/apps/approvals')
    await userEvent.click(await screen.findByRole('button', { name: 'Turn on model access' }))
    expect(await screen.findByText(/An app other people edit cannot call the model as you/)).toBeTruthy()
  })

  it('is not offered where the platform or the template does not allow it', async () => {
    open({ modelAccess: false, modelAccessAvailable: false })
    renderApp('/apps/approvals')
    await screen.findByText('API access')
    expect(screen.queryByText('Model access')).toBeNull()
  })

  it('says what is missing and who can change it, instead of the button', async () => {
    open({ modelAccess: false, modelAccessAvailable: false, modelAccessRefusal: 'Your admin has not turned on model access for apps.' })
    renderApp('/apps/approvals')
    expect(await screen.findByText('Model access')).toBeTruthy()
    expect(screen.getByText('Your admin has not turned on model access for apps.')).toBeTruthy()
    expect(screen.queryByRole('button', { name: 'Turn on model access' })).toBeNull()
  })

  it('says when it is on but no longer allowed, and still turns it off', async () => {
    open(
      { modelAccess: true, modelAccessAvailable: false, modelAccessRefusal: 'A public app cannot call the model. Share it with fewer people to turn it on.' },
      { body: ws('approvals', 'Approvals', 'Running', allReady(), { apiAccess: 'ReadWrite', modelAccess: false, modelAccessAvailable: false }) },
    )
    renderApp('/apps/approvals')
    expect(await screen.findByText(/On, but its model calls are refused/)).toBeTruthy()
    expect(screen.getByText(/A public app cannot call the model/)).toBeTruthy()
    await userEvent.click(screen.getByRole('button', { name: 'Turn off model access' }))
    await waitFor(() => expect(screen.queryByText('Model access')).toBeNull())
  })
})
