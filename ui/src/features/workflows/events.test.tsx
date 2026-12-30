import { screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { mockApi, renderApp, type Reply } from '../../test/api'
import { engines, me } from '../../test/fixtures'
import { installedJob, mailer, workflow } from './fixtures'

afterEach(() => vi.unstubAllGlobals())

const onEvents = { ...installedJob, installed: { workflow: 'w-1', version: 2, events: true } }
const address = { id: 'h-1', url: 'https://hub.example.com/hooks/events/h-1', approved: true, createdAt: '2026-12-30T09:00:00Z' }
const route = '/api/jobs/weekly-mailer/event-address'

function open(job: unknown, extra: Record<string, Reply | Reply[]> = {}) {
  return mockApi({
    'GET /api/me': { body: me },
    'GET /api/engines': { body: { items: engines } },
    'GET /api/jobs': { body: { items: [] } },
    'GET /api/workflows': { body: { items: [workflow] } },
    'GET /api/workflows/w-1': { body: mailer },
    'GET /api/jobs/weekly-mailer': { body: job },
    ...extra,
  })
}

describe('An installed copy that starts on events', () => {
  it('makes an address and shows its secret once', async () => {
    const api = open(onEvents, {
      [`GET ${route}`]: [{ body: { address: null } }, { body: { address } }],
      [`POST ${route}`]: { body: { ...address, secret: 's3cret-value', notice: 'Copy the secret now. It is shown once and cannot be shown again.' } },
    })
    renderApp('/jobs/weekly-mailer')
    const card = await screen.findByRole('region', { name: 'Event address' })
    expect(await within(card).findByText(/Each event sent to this address starts a run/)).toBeTruthy()
    await userEvent.click(within(card).getByRole('button', { name: 'Make address' }))
    expect(await within(card).findByText('s3cret-value')).toBeTruthy()
    expect(within(card).getByText(address.url)).toBeTruthy()
    expect(within(card).getByRole('button', { name: 'Copy secret' })).toBeTruthy()
    expect(within(card).getByText(/Copy the secret now/)).toBeTruthy()
    expect(api.calls.some((c) => c.method === 'POST' && c.path === route)).toBe(true)
  })

  it('turns on an address an agent made, naming the one it shows', async () => {
    const api = open(onEvents, {
      [`GET ${route}`]: { body: { address: { ...address, approved: false } } },
      [`POST ${route}/approve`]: { body: { address } },
    })
    renderApp('/jobs/weekly-mailer')
    const card = await screen.findByRole('region', { name: 'Event address' })
    expect(await within(card).findByText(/takes no events until you turn it on/)).toBeTruthy()
    await userEvent.click(within(card).getByRole('button', { name: 'Turn on' }))
    await waitFor(() => expect(api.calls.find((c) => c.path === `${route}/approve`)?.body).toEqual({ id: 'h-1' }))
  })

  it('removes the address after asking', async () => {
    const api = open(onEvents, {
      [`GET ${route}`]: [{ body: { address } }, { body: { address: null } }],
      [`DELETE ${route}`]: { status: 204 },
    })
    renderApp('/jobs/weekly-mailer')
    const card = await screen.findByRole('region', { name: 'Event address' })
    expect(await within(card).findByText(address.url)).toBeTruthy()
    await userEvent.click(within(card).getByRole('button', { name: 'Remove' }))
    await userEvent.click(await screen.findByRole('button', { name: 'Remove address' }))
    await waitFor(() => expect(api.calls.some((c) => c.method === 'DELETE' && c.path === route)).toBe(true))
    expect(await within(card).findByRole('button', { name: 'Make address' })).toBeTruthy()
  })

  it('says pausing does not stop events, only on a paused copy', async () => {
    open(onEvents, { [`GET ${route}`]: { body: { address } } })
    const { unmount } = renderApp('/jobs/weekly-mailer')
    const card = await screen.findByRole('region', { name: 'Event address' })
    expect(await within(card).findByText(/Events still start runs while the schedule is paused. To stop them, remove the address./)).toBeTruthy()
    unmount()
    open({ ...onEvents, schedule: { ...onEvents.schedule, paused: false } }, { [`GET ${route}`]: { body: { address } } })
    renderApp('/jobs/weekly-mailer')
    const running = await screen.findByRole('region', { name: 'Event address' })
    await within(running).findByText(address.url)
    expect(within(running).queryByText(/still start runs/)).toBeNull()
  })

  it('replaces the address only after asking, since the old one stops', async () => {
    const api = open(onEvents, {
      [`GET ${route}`]: { body: { address } },
      [`POST ${route}`]: { body: { ...address, id: 'h-2', url: 'https://hub.example.com/hooks/events/h-2', secret: 'new-secret', notice: 'Copy the secret now.' } },
    })
    renderApp('/jobs/weekly-mailer')
    const card = await screen.findByRole('region', { name: 'Event address' })
    await userEvent.click(await within(card).findByRole('button', { name: 'Replace' }))
    await userEvent.click(await screen.findByRole('button', { name: 'Keep it' }))
    expect(api.calls.some((c) => c.method === 'POST' && c.path === route)).toBe(false)
    await userEvent.click(within(card).getByRole('button', { name: 'Replace' }))
    await userEvent.click(await screen.findByRole('button', { name: 'Replace address' }))
    expect(await within(card).findByText('new-secret')).toBeTruthy()
  })

  it('is not shown for a copy that does not take events, nor where events are off', async () => {
    open(installedJob)
    renderApp('/jobs/weekly-mailer')
    await screen.findByRole('region', { name: 'Installed workflow' })
    expect(screen.queryByRole('region', { name: 'Event address' })).toBeNull()
  })

  it('is not shown where events are off', async () => {
    open(onEvents, { [`GET ${route}`]: { status: 404, body: { title: 'Starting workflows from events is not turned on.' } } })
    renderApp('/jobs/weekly-mailer')
    await screen.findByRole('region', { name: 'Installed workflow' })
    await waitFor(() => expect(screen.queryByRole('region', { name: 'Event address' })).toBeNull())
  })

  it('shows the event that started a run, as text', async () => {
    const run = {
      id: 'r-1', trigger: 'event', outcome: 'Succeeded', outputs: [], startTime: '2026-12-30T09:01:00Z', finishTime: '2026-12-30T09:02:00Z',
      event: { source: 'address', id: '<b>ev-42</b>', at: '2026-12-30T09:00:00Z' },
    }
    open({ ...onEvents, runs: [run], lastRun: run }, { [`GET ${route}`]: { body: { address } } })
    renderApp('/jobs/weekly-mailer')
    const runs = await screen.findByRole('table', { name: /Runs of/ })
    expect(await within(runs).findByText('From an event')).toBeTruthy()
    expect(within(runs).getByText('<b>ev-42</b>')).toBeTruthy()
  })
})
