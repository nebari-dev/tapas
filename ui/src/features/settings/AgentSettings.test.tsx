import { screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { mockApi, renderApp } from '../../test/api'
import { me } from '../../test/fixtures'
import { setDefaultChatModel } from '../chat/model'

afterEach(() => {
  vi.unstubAllGlobals()
  setDefaultChatModel('')
})

const status = { mode: 'login', template: 'pi', templateName: 'pi coding agent', available: true }

describe('Settings, Model', () => {
  it('stores the person’s own model and key, and shows only the end of the key', async () => {
    const calls = mockApi({
      'GET /api/me': { body: me },
      'GET /api/secrets': { body: [] },
      'GET /api/ai/agent': { body: status },
      'PUT /api/ai/agent/settings': { body: { ...status, mode: 'own', model: 'vendor/m1', baseURL: 'https://llm.example.com/v1', keyLast4: '9876' } },
    })
    renderApp('/settings/model')
    expect(await screen.findByText(/No model yet/)).toBeTruthy()
    await userEvent.type(screen.getByLabelText('API address'), 'https://llm.example.com/v1')
    await userEvent.type(screen.getByLabelText('Model id'), 'vendor/m1')
    await userEvent.type(screen.getByLabelText('API key'), 'sk-own-PLACEHOLDER-9876')
    await userEvent.click(screen.getByRole('button', { name: 'Save' }))
    await waitFor(() =>
      expect(calls.calls.find((c) => c.path === '/api/ai/agent/settings')?.body).toEqual({
        baseURL: 'https://llm.example.com/v1',
        model: 'vendor/m1',
        apiKey: 'sk-own-PLACEHOLDER-9876',
      }),
    )
    expect(await screen.findByText(/vendor\/m1, on your own key/)).toBeTruthy()
    expect(screen.getByText(/ending in 9876/)).toBeTruthy()
    expect((screen.getByLabelText('API key') as HTMLInputElement).value).toBe('')
  })

  it('asks for the key again when the address moves to another server', async () => {
    const own = { ...status, mode: 'own', model: 'vendor/m1', baseURL: 'https://llm.example.com/v1', keyLast4: '9876' }
    mockApi({ 'GET /api/me': { body: me }, 'GET /api/secrets': { body: [] }, 'GET /api/ai/agent': { body: own } })
    renderApp('/settings/model')
    const address = await screen.findByLabelText('API address')
    await userEvent.type(address, 'https://llm.example.com/v2')
    expect(screen.getByText(/ending in 9876\. Leave empty to keep it/)).toBeTruthy()
    await userEvent.clear(address)
    await userEvent.type(address, 'https://llm.example.net/v1')
    expect(screen.getByText(/another server.*Paste the key for it/)).toBeTruthy()
    expect(screen.queryByText(/Leave empty to keep it/)).toBeNull()
  })

  it('says when the admin’s model is in effect, with no form', async () => {
    mockApi({ 'GET /api/me': { body: me }, 'GET /api/secrets': { body: [] }, 'GET /api/ai/agent': { body: { ...status, mode: 'platform', model: 'admin/model' } } })
    renderApp('/settings/model')
    const line = await screen.findByText(/admin\/model, set by your admin/)
    // The model's mark comes first: a neutral icon here, for a provider with no logo.
    expect(line.querySelector('.logo')).not.toBeNull()
    expect(screen.queryByLabelText('API key')).toBeNull()
  })

  it('sets the model new chats start on, among those the admin allows, and goes back to the platform default', async () => {
    const platform = { ...status, mode: 'platform', model: 'anthropic/claude-sonnet-5.5', models: ['anthropic/claude-sonnet-5.5', 'anthropic/claude-opus-5.5'] }
    mockApi({ 'GET /api/me': { body: me }, 'GET /api/secrets': { body: [] }, 'GET /api/ai/agent': { body: platform } })
    renderApp('/settings/model')
    const select = await screen.findByRole('combobox', { name: 'Default model' })
    expect(select.textContent).toContain('Platform default (Sonnet 5.5)')
    expect(screen.getByText(/^The model that answers in your chats\./)).toBeTruthy()
    // The choice names the admin's model, so the line above it does not.
    expect(screen.queryByText(/set by your admin/)).toBeNull()
    await userEvent.click(select)
    await userEvent.click(await screen.findByRole('option', { name: 'Opus 5.5' }))
    await waitFor(() => expect(select.textContent).toContain('Opus 5.5'))
    expect(localStorage.getItem('tapas-chat-model')).toBe('anthropic/claude-opus-5.5')
    await userEvent.click(select)
    await userEvent.click(await screen.findByRole('option', { name: 'Platform default (Sonnet 5.5)' }))
    await waitFor(() => expect(localStorage.getItem('tapas-chat-model')).toBe(''))
  })

  it('offers no default where there is one model to use', async () => {
    mockApi({ 'GET /api/me': { body: me }, 'GET /api/secrets': { body: [] }, 'GET /api/ai/agent': { body: { ...status, mode: 'platform', model: 'admin/model', models: ['admin/model'] } } })
    renderApp('/settings/model')
    await screen.findByText(/admin\/model, set by your admin/)
    expect(screen.queryByRole('combobox', { name: 'Default model' })).toBeNull()
  })
})
