import { screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { mockApi, renderApp, type Call } from '../../../test/api'
import { adminMe, me } from '../../../test/fixtures'
import { choose } from '../../../test/select'

afterEach(() => {
  vi.unstubAllGlobals()
})

const fromConfig = {
  enabled: true,
  overridden: false,
  provider: 'anthropic',
  baseURL: '',
  model: 'claude-opus-5-5',
  keyStored: false,
  keyFrom: 'config',
  config: { provider: 'anthropic', baseURL: '', model: 'claude-opus-5-5', key: true },
}

const saved = {
  ...fromConfig,
  overridden: true,
  provider: 'openai',
  baseURL: 'https://router.example.com/api/v1',
  model: 'vendor/model-a',
  keyStored: true,
  keyLast4: '4321',
  keyFrom: 'settings',
  updatedAt: '2026-11-02T10:00:00Z',
}

/** Opens the provider form, which is in a dialog over the page. */
async function openForm() {
  await userEvent.click(await screen.findByRole('button', { name: 'Change provider' }))
  return screen.findByRole('dialog', { name: 'AI provider' })
}

const closed = () => waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())

async function pick(field: string, option: string) {
  await choose(screen.getByRole('combobox', { name: field }), option)
}

function api(view: object, put: (c: Call) => object = () => saved) {
  return mockApi({
    'GET /api/me': { body: adminMe },
    'GET /api/admin/ai': { body: view },
    'PUT /api/admin/ai': (c) => ({ body: put(c) }),
    'DELETE /api/admin/ai': { status: 204 },
  })
}

describe('AI settings', () => {
  describe('in person mode', () => {
    const person = { ...fromConfig, identity: 'person', provider: 'openai', model: 'gpt-4o', keyFrom: 'none', config: { provider: 'openai', baseURL: '', model: 'gpt-4o', key: false } }

    it('shows the identity and only the model field', async () => {
      api(person)
      renderApp('/settings/ai')
      expect(await screen.findByText(/Identity: each person/)).toBeTruthy()
      expect(screen.getByText(/Model from the platform config: gpt-4o\./)).toBeTruthy()
      expect((screen.getByLabelText('Model id') as HTMLInputElement).value).toBe('gpt-4o')
      expect(screen.queryByLabelText('Provider')).toBeNull()
      expect(screen.queryByLabelText('API address')).toBeNull()
      expect(screen.queryByLabelText('API key')).toBeNull()
      expect(screen.queryByRole('button', { name: 'Remove key' })).toBeNull()
      expect(screen.getAllByRole('textbox')).toHaveLength(1)
    })

    it('saves the model alone, then can go back to the platform config', async () => {
      const m = api(person, () => ({ ...person, overridden: true, model: 'openrouter/anthropic/claude-sonnet:beta', updatedAt: '2026-12-11T10:00:00Z' }))
      renderApp('/settings/ai')
      const model = await screen.findByLabelText('Model id')
      await userEvent.clear(model)
      await userEvent.type(model, 'openrouter/anthropic/claude-sonnet:beta')
      await userEvent.click(screen.getByRole('button', { name: 'Save' }))
      expect(await screen.findByText(/Model set here: openrouter\/anthropic\/claude-sonnet:beta\./)).toBeTruthy()
      expect(m.calls.find((c) => c.method === 'PUT')?.body).toEqual({ model: 'openrouter/anthropic/claude-sonnet:beta' })
      await userEvent.click(screen.getByRole('button', { name: 'Use the platform config' }))
      await vi.waitFor(() => expect(m.count('DELETE', '/api/admin/ai')).toBe(1))
    })

    it("shows the server's refusal of a field it does not offer", async () => {
      mockApi({
        'GET /api/me': { body: adminMe },
        'GET /api/admin/ai': { body: person },
        'PUT /api/admin/ai': { status: 422, body: { status: 422, title: 'Unprocessable Entity', errors: [{ location: 'body.model', message: 'The model gateway has no such model.' }] } },
      })
      renderApp('/settings/ai')
      await userEvent.click(await screen.findByRole('button', { name: 'Save' }))
      expect(await screen.findByText('The model gateway has no such model.')).toBeTruthy()
    })
  })

  it('fills the address and model from a provider, then shows only the key end', async () => {
    const m = api(fromConfig)
    renderApp('/admin/models')
    expect(await screen.findByText(/From the platform config/)).toBeTruthy()
    await openForm()
    await pick('Provider', 'OpenRouter')
    expect((screen.getByLabelText('API address') as HTMLInputElement).value).toBe('https://openrouter.ai/api/v1')
    await pick('Model', 'anthropic/claude-sonnet-5.5')
    await userEvent.type(screen.getByLabelText('API key'), 'sk-test-4321')
    await userEvent.click(screen.getByRole('button', { name: 'Save' }))
    await closed()
    expect(await screen.findByText(/ending in 4321/)).toBeTruthy()
    const put = m.calls.find((c) => c.method === 'PUT')
    expect(put?.body).toEqual({ baseURL: 'https://openrouter.ai/api/v1', model: 'anthropic/claude-sonnet-5.5', apiKey: 'sk-test-4321' })
    await openForm()
    expect((screen.getByLabelText('API key') as HTMLInputElement).value).toBe('')
    expect(document.body.textContent).not.toContain('sk-test-4321')
  })

  it('takes any address and model id with Custom', async () => {
    const m = api(fromConfig)
    renderApp('/admin/models')
    await screen.findByText(/From the platform config/)
    await openForm()
    await pick('Provider', 'Custom')
    const url = screen.getByLabelText('API address')
    await userEvent.clear(url)
    await userEvent.type(url, 'https://router.example.com/api/v1')
    const id = screen.getByLabelText('Model id')
    await userEvent.clear(id)
    await userEvent.type(id, 'vendor/model-a')
    await userEvent.click(screen.getByRole('button', { name: 'Save' }))
    await vi.waitFor(() => expect(m.count('PUT', '/api/admin/ai')).toBe(1))
    expect(m.calls.find((c) => c.method === 'PUT')?.body).toEqual({ baseURL: 'https://router.example.com/api/v1', model: 'vendor/model-a' })
  })

  it("starts an anthropic platform config at Anthropic's OpenAI-compatible address", async () => {
    const m = api(fromConfig)
    renderApp('/admin/models')
    await screen.findByText(/From the platform config/)
    await openForm()
    expect(screen.getByRole('combobox', { name: 'Provider' }).textContent).toContain('Anthropic')
    expect(screen.getByRole('combobox', { name: 'Model' }).textContent).toBe('claude-opus-5-5')
    await pick('Model', 'claude-sonnet-5-5')
    await userEvent.click(screen.getByRole('button', { name: 'Save' }))
    await vi.waitFor(() => expect(m.count('PUT', '/api/admin/ai')).toBe(1))
    expect(m.calls.find((c) => c.method === 'PUT')?.body).toEqual({ baseURL: 'https://api.anthropic.com/v1/', model: 'claude-sonnet-5-5' })
  })

  it('asks for the key again when the address moves to another server', async () => {
    api(saved)
    renderApp('/admin/models')
    await openForm()
    expect(await screen.findByText(/ending in 4321\. Leave empty to keep it/)).toBeTruthy()
    await pick('Provider', 'OpenRouter')
    expect(screen.getByText(/another server.*ending in 4321.*Paste the key for it/)).toBeTruthy()
    expect(screen.queryByText(/Leave empty to keep it/)).toBeNull()
  })

  it('keeps the stored key when it is left empty, and replaces it when one is typed', async () => {
    const m = api(saved)
    renderApp('/admin/models')
    expect(await screen.findByText(/ending in 4321/)).toBeTruthy()
    await openForm()
    expect((screen.getByLabelText('API address') as HTMLInputElement).value).toBe('https://router.example.com/api/v1')
    const model = screen.getByLabelText('Model id')
    await userEvent.clear(model)
    await userEvent.type(model, 'vendor/model-b')
    await userEvent.click(screen.getByRole('button', { name: 'Save' }))
    await vi.waitFor(() => expect(m.count('PUT', '/api/admin/ai')).toBe(1))
    expect(m.calls.find((c) => c.method === 'PUT')?.body).toEqual({ baseURL: 'https://router.example.com/api/v1', model: 'vendor/model-b' })
    await closed()

    await openForm()
    await userEvent.type(screen.getByLabelText('API key'), 'sk-new-9999')
    await userEvent.click(screen.getByRole('button', { name: 'Save' }))
    await vi.waitFor(() => expect(m.count('PUT', '/api/admin/ai')).toBe(2))
    expect((m.calls.filter((c) => c.method === 'PUT')[1].body as { apiKey?: string }).apiKey).toBe('sk-new-9999')
  })

  it('removes the stored key', async () => {
    const m = api(saved, () => ({ ...saved, keyStored: false, keyLast4: '', keyFrom: 'none' }))
    renderApp('/admin/models')
    await openForm()
    await userEvent.click(await screen.findByRole('button', { name: 'Remove key' }))
    await vi.waitFor(() => expect(m.count('PUT', '/api/admin/ai')).toBe(1))
    const body = m.calls.find((c) => c.method === 'PUT')?.body as Record<string, unknown>
    expect(body.removeKey).toBe(true)
    expect(body.apiKey).toBeUndefined()
    expect(await screen.findByText(/No key is sent/)).toBeTruthy()
    expect(screen.queryByRole('button', { name: 'Remove key' })).toBeNull()
  })

  it('goes back to the platform config', async () => {
    const m = api(saved)
    renderApp('/admin/models')
    await openForm()
    await userEvent.click(await screen.findByRole('button', { name: 'Use the platform config' }))
    await vi.waitFor(() => expect(m.count('DELETE', '/api/admin/ai')).toBe(1))
    await closed()
  })

  it('shows the provider in force on the page, and changes it only in the dialog', async () => {
    const m = api(saved)
    renderApp('/admin/models')
    const summary = await screen.findByRole('region', { name: 'AI provider' })
    expect(within(summary).getByText('Custom')).toBeTruthy()
    expect(within(summary).getByText('https://router.example.com/api/v1')).toBeTruthy()
    expect(within(summary).getByText('vendor/model-a')).toBeTruthy()
    expect(within(summary).getByText(/Stored encrypted, ending in 4321/)).toBeTruthy()
    expect(screen.queryByLabelText('API address')).toBeNull()
    // Escape leaves the form without saving.
    const dialog = await openForm()
    await userEvent.clear(within(dialog).getByLabelText('Model id'))
    await userEvent.keyboard('{Escape}')
    await closed()
    expect(m.count('PUT', '/api/admin/ai')).toBe(0)
    expect(within(summary).getByText('vendor/model-a')).toBeTruthy()
  })

  it('shows the field the server refused', async () => {
    mockApi({
      'GET /api/me': { body: adminMe },
      'GET /api/admin/ai': { body: fromConfig },
      'PUT /api/admin/ai': {
        status: 422,
        body: { title: 'Invalid', status: 422, errors: [{ location: 'body.baseURL', message: 'Give the https address of the provider.' }] },
      },
    })
    renderApp('/admin/models')
    await openForm()
    const url = await screen.findByLabelText('API address')
    await userEvent.clear(url)
    await userEvent.type(url, 'http://llm.example.com')
    await userEvent.click(screen.getByRole('button', { name: 'Save' }))
    expect(await screen.findByText('Give the https address of the provider.')).toBeTruthy()
    expect(screen.getByRole('dialog', { name: 'AI provider' })).toBeTruthy()
  })

  const agent = (over: object = {}) => ({
    models: ['anthropic/claude-opus-5.5', 'moonshotai/kimi-k3'],
    imageModels: ['anthropic/claude-opus-5.5'],
    overridden: false,
    config: { models: ['anthropic/claude-opus-5.5', 'moonshotai/kimi-k3'], imageModels: ['anthropic/claude-opus-5.5'] },
    ...over,
  })
  const listed = {
    models: [
      { id: 'anthropic/claude-opus-5.5', images: true },
      { id: 'anthropic/claude-sonnet-5.5', images: true },
      { id: 'local/coder' },
      { id: 'moonshotai/kimi-k3', images: true },
    ],
  }
  function modelsApi(view: object, models: object = listed) {
    return mockApi({
      'GET /api/me': { body: adminMe },
      'GET /api/admin/ai': { body: view },
      'GET /api/admin/ai/models': { body: models },
      'PUT /api/admin/ai/agent': (c) => ({ body: { ...view, agent: agent({ overridden: true, models: [(c.body as { model: string }).model] }) } }),
      'DELETE /api/admin/ai/agent': { status: 204 },
    })
  }
  const rows = (list: HTMLElement) => Array.from(list.querySelectorAll('li')).map((li) => li.getAttribute('data-model'))

  it("lists the chat models with the provider's word on images, and saves a new default and model", async () => {
    const m = modelsApi({ ...fromConfig, agent: agent() })
    renderApp('/admin/models')
    const list = await screen.findByRole('list', { name: 'Chat models' })
    expect(rows(list)).toEqual(['anthropic/claude-opus-5.5', 'moonshotai/kimi-k3'])
    // Each model has its provider's logo before it.
    for (const li of list.querySelectorAll('li')) expect(li.querySelector('.logo .mark')).not.toBeNull()
    // The provider says both take images: no box to tick.
    expect(await within(list).findAllByText('Sees images')).toHaveLength(2)
    expect(within(list).queryByRole('checkbox')).toBeNull()
    await choose(screen.getByRole('combobox', { name: 'Add a model' }), 'local/coder')
    // The provider says nothing of this one: the admin says.
    await userEvent.click(within(list).getByRole('checkbox', { name: 'local/coder sees images' }))
    await userEvent.click(within(list).getByRole('radio', { name: 'Make moonshotai/kimi-k3 the default' }))
    await userEvent.click(within(list).getByRole('button', { name: 'Remove anthropic/claude-opus-5.5' }))
    await userEvent.click(screen.getByRole('button', { name: 'Save models' }))
    await waitFor(() => expect(m.calls.some((c) => c.method === 'PUT')).toBe(true))
    expect(m.calls.find((c) => c.method === 'PUT')?.body).toEqual({
      model: 'moonshotai/kimi-k3',
      models: ['local/coder'],
      imageModels: ['moonshotai/kimi-k3', 'local/coder'],
    })
    expect(screen.getByText(/Agent apps use a change when they restart/)).toBeTruthy()
  })

  it('takes a typed model id when the provider does not list its models', async () => {
    const m = modelsApi({ ...fromConfig, agent: agent() }, { models: [], error: 'The provider did not list its models. Type a model id instead.' })
    renderApp('/admin/models')
    expect(await screen.findByText('The provider did not list its models. Type a model id instead.')).toBeTruthy()
    await userEvent.type(screen.getByLabelText('Model id to add'), 'vendor/new')
    await userEvent.click(screen.getByRole('button', { name: 'Add' }))
    const list = screen.getByRole('list', { name: 'Chat models' })
    expect(rows(list)).toEqual(['anthropic/claude-opus-5.5', 'moonshotai/kimi-k3', 'vendor/new'])
    // Without the provider's word, each model has a box, ticked as saved.
    expect((within(list).getByRole('checkbox', { name: 'anthropic/claude-opus-5.5 sees images' }) as HTMLInputElement).checked).toBe(true)
    expect((within(list).getByRole('checkbox', { name: 'vendor/new sees images' }) as HTMLInputElement).checked).toBe(false)
    await userEvent.click(screen.getByRole('button', { name: 'Save models' }))
    await waitFor(() => expect(m.calls.find((c) => c.method === 'PUT')?.body).toEqual({
      model: 'anthropic/claude-opus-5.5',
      models: ['moonshotai/kimi-k3', 'vendor/new'],
      imageModels: ['anthropic/claude-opus-5.5'],
    }))
  })

  it("goes back to the platform config's models", async () => {
    const m = modelsApi({ ...fromConfig, agent: agent({ overridden: true, models: ['vendor/a'], imageModels: [] }) })
    renderApp('/admin/models')
    await screen.findByRole('list', { name: 'Chat models' })
    expect(screen.getByText(/Set here/, { selector: '.models-where' })).toBeTruthy()
    await userEvent.click(screen.getByRole('button', { name: "Use the platform config's models" }))
    await waitFor(() => expect(m.calls.some((c) => c.method === 'DELETE' && c.path === '/api/admin/ai/agent')).toBe(true))
  })

  it('shows no chat models while agents have none', async () => {
    modelsApi({ ...fromConfig, agent: { models: [], imageModels: [], overridden: false, config: { models: [], imageModels: [] } } })
    renderApp('/admin/models')
    expect(await screen.findByText(/From the platform config/)).toBeTruthy()
    expect(screen.queryByRole('list', { name: 'Chat models' })).toBeNull()
  })

  it('keeps the old addresses', async () => {
    api(fromConfig)
    const first = renderApp('/settings/ai')
    await screen.findByText(/From the platform config/)
    expect(screen.getByRole('link', { name: 'Models' }).getAttribute('aria-current')).toBe('page')
    first.unmount()
    renderApp('/settings/models')
    await screen.findByText(/From the platform config/)
    expect(screen.getByRole('heading', { level: 1, name: 'Admin' })).toBeTruthy()
  })

  it('says there is nothing to set while AI is off', async () => {
    api({ enabled: false, overridden: false, keyStored: false, config: { provider: '', baseURL: '', model: '', key: false } })
    renderApp('/admin/models')
    expect(await screen.findByText(/AI is turned off for this platform/)).toBeTruthy()
    expect(document.querySelector('input')).toBeNull()
  })

  it('is the first tab of Admin', async () => {
    api(fromConfig)
    renderApp('/admin')
    await screen.findByText(/From the platform config/)
    expect(screen.getByRole('link', { name: 'Models' }).getAttribute('aria-current')).toBe('page')
  })

  it('is not there for members', async () => {
    const m = mockApi({ 'GET /api/me': { body: me }, 'GET /api/secrets': { body: { items: [] } } })
    renderApp('/admin/models')
    expect(await screen.findByText('This area is for platform admins.')).toBeTruthy()
    expect(screen.queryByRole('link', { name: 'Models' })).toBeNull()
    expect(document.querySelector('input')).toBeNull()
    expect(m.count('GET', '/api/admin/ai')).toBe(0)
  })
})
