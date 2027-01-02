import { screen, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { location, mockApi, renderApp, type Reply } from '../../test/api'
import { engines, grantJobDetail, me } from '../../test/fixtures'
import { mailerV2 } from '../workflows/fixtures'

afterEach(() => vi.unstubAllGlobals())

const PATH = '/api/jobs/release-signoff'
const run = { id: 'run-9', trigger: 'manual', outcome: 'Running', startTime: '2026-12-20T09:00:00Z', outputs: [], parameters: {} }

// A copy of a shared workflow its answer trigger also starts: key, answer and status are the trigger's.
const signoff = {
  ...grantJobDetail,
  name: 'release-signoff',
  displayName: 'Release signoff',
  engine: 'workflow',
  connectors: undefined,
  installed: { workflow: 'w-1', version: 2 },
  parameters: [
    { name: 'release', type: 'string', default: '' },
    { name: 'cost', type: 'number', default: '' },
    { name: 'urgent', type: 'boolean', default: 'false' },
    { name: 'key', type: 'string', default: '' },
    { name: 'answer', type: 'string', default: '' },
    { name: 'status', type: 'string', default: '' },
  ],
}
const spec = {
  ...mailerV2,
  workflow: {
    ...mailerV2.workflow,
    triggers: [{ kind: 'answer' }],
    triggerInputs: ['key', 'answer', 'status'],
    inputs: [
      { name: 'release', type: 'string', description: 'What ships, e.g. v2.4.0.', default: '' },
      { name: 'cost', type: 'number', description: 'What it costs, in euros.', default: '' },
      { name: 'urgent', type: 'boolean', description: 'Ask for an answer today.', default: 'false' },
      { name: 'key', type: 'string', default: '' },
      { name: 'answer', type: 'string', default: '' },
      { name: 'status', type: 'string', default: '' },
    ],
  },
}

function open(detail: unknown, routes: Record<string, Reply | Reply[]> = {}) {
  const api = mockApi({
    'GET /api/me': { body: me },
    'GET /api/engines': { body: { items: engines } },
    'GET /api/jobs': { body: { items: [] } },
    'GET /api/workflows/w-1': { body: { id: 'w-1', name: 'release-signoff', description: '', publisher: 'bob', latest: 2, updatedAt: '2026-12-10T09:00:00Z', versions: [] } },
    'GET /api/workflows/w-1/versions/2': { body: spec },
    [`GET ${PATH}`]: { body: detail },
    [`POST ${PATH}/run`]: { status: 201, body: run },
    [`GET ${PATH}/runs/run-9/activity`]: { status: 404, body: { title: 'Not Found', status: 404 } },
    // Starting a run reads the job's queries again, and the run opens once they answer.
    [`GET ${PATH}/state`]: { body: { items: [] } },
    ...routes,
  })
  renderApp('/jobs/release-signoff')
  return api
}

describe('Run now on a job that takes inputs', () => {
  it('asks for the inputs a person fills, with their descriptions, and runs with them', async () => {
    const api = open(signoff)
    await userEvent.click(await screen.findByRole('button', { name: 'Run now' }))
    const dialog = await screen.findByRole('alertdialog', { name: 'Run Release signoff' })
    // Nothing runs until the person presses Run.
    expect(api.count('POST', `${PATH}/run`)).toBe(0)
    // The answer trigger's own inputs are never shown.
    expect(within(dialog).queryByLabelText('Key')).toBeNull()
    expect(within(dialog).queryByLabelText('Answer')).toBeNull()
    expect(within(dialog).queryByLabelText('Status')).toBeNull()
    const release = await within(dialog).findByLabelText('Release')
    expect(within(dialog).getByText('What ships, e.g. v2.4.0.')).toBeTruthy()
    expect(within(dialog).getByText('What it costs, in euros.')).toBeTruthy()
    const urgent = within(dialog).getByRole('switch', { name: 'Urgent' })
    expect(urgent.getAttribute('aria-checked')).toBe('false')
    await userEvent.type(release, 'v2.4.0')
    await userEvent.type(within(dialog).getByLabelText('Cost'), '120')
    await userEvent.click(urgent)
    await userEvent.click(within(dialog).getByRole('button', { name: 'Run' }))
    await vi.waitFor(() => expect(location()).toBe(`${PATH.replace('/api', '')}/runs/run-9`), { timeout: 5000 })
    expect(api.calls.find((c) => c.method === 'POST')?.body).toEqual({ parameters: { release: 'v2.4.0', cost: '120', urgent: 'true' } })
  })

  it('starts each field at its default', async () => {
    open({ ...signoff, parameters: [{ name: 'release', type: 'string', default: 'v1.0.0' }] })
    await userEvent.click(await screen.findByRole('button', { name: 'Run now' }))
    const dialog = await screen.findByRole('alertdialog')
    expect((within(dialog).getByLabelText('Release') as HTMLInputElement).value).toBe('v1.0.0')
  })

  it('Cancel closes the form without running', async () => {
    const api = open(signoff)
    await userEvent.click(await screen.findByRole('button', { name: 'Run now' }))
    await userEvent.click(within(await screen.findByRole('alertdialog')).getByRole('button', { name: 'Cancel' }))
    expect(screen.queryByRole('alertdialog')).toBeNull()
    expect(api.count('POST', `${PATH}/run`)).toBe(0)
  })

  it('runs at once a job whose only inputs are the trigger\'s', async () => {
    const api = open({ ...signoff, parameters: signoff.parameters.slice(3) })
    // The version must have loaded before the page knows the inputs are the trigger's.
    await screen.findByRole('button', { name: 'Run now' })
    await vi.waitFor(() => expect(api.count('GET', '/api/workflows/w-1/versions/2')).toBe(1))
    await userEvent.click(screen.getByRole('button', { name: 'Run now' }))
    await vi.waitFor(() => expect(location()).toBe('/jobs/release-signoff/runs/run-9'), { timeout: 5000 })
    expect(screen.queryByRole('alertdialog')).toBeNull()
    expect(api.calls.find((c) => c.method === 'POST')?.body).toEqual({})
  })

  it('runs at once a job with no parameters', async () => {
    const api = open({ ...signoff, installed: undefined, parameters: [] })
    await userEvent.click(await screen.findByRole('button', { name: 'Run now' }))
    await vi.waitFor(() => expect(location()).toBe('/jobs/release-signoff/runs/run-9'), { timeout: 5000 })
    expect(api.count('POST', `${PATH}/run`)).toBe(1)
  })
})
