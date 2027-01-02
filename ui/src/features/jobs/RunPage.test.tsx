import { screen, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { location, mockApi, renderApp, type Reply } from '../../test/api'
import { engines, me } from '../../test/fixtures'
import { MORNING_JOB, MORNING_LOG, MORNING_RUN, morningActivity, morningGoing, morningJob, morningRunView } from './runFixtures'

afterEach(() => vi.unstubAllGlobals())

const RUN = `/api/jobs/${MORNING_JOB}/runs/${MORNING_RUN}`
const connectors = { items: [{ slug: 'github', name: 'GitHub', catalogId: 'github', tools: [] }, { slug: 'google-gmail', name: 'Gmail', catalogId: 'google-gmail', tools: [] }] }

function open(activity: unknown, routes: Record<string, Reply | Reply[]> = {}) {
  return mockApi({
    'GET /api/me': { body: me },
    'GET /api/engines': { body: { items: engines } },
    'GET /api/jobs': { body: { items: [] } },
    'GET /api/connectors': { body: connectors },
    [`GET /api/jobs/${MORNING_JOB}`]: { body: morningJob },
    [`GET ${RUN}/activity`]: { body: activity },
    [`GET ${RUN}/log`]: { body: MORNING_LOG },
    [`GET ${RUN}/agent`]: { body: { messages: [] } },
    ...routes,
  })
}

describe('a run of a workflow, shown as the chat shows a reply', () => {
  it('shows where the 2m 43s went, each connector call in order with what it asked, and the output', async () => {
    open(morningActivity)
    renderApp(`/jobs/${MORNING_JOB}/runs/${MORNING_RUN}`)
    expect(await screen.findByText('Worked for 2m 43s', {}, { timeout: 5000 })).toBeTruthy()
    const rows = () => [...document.querySelectorAll('.work-row')].map((r) => r.textContent?.replace(/\s+/g, ' ').trim())
    expect(rows()).toEqual([
      expect.stringContaining('You asked for this run2s'),
      expect.stringContaining('The run started'),
      expect.stringContaining('Waiting for a machine with enough memory18s'),
      expect.stringContaining('Placed on a machine'),
      expect.stringContaining('Downloaded the image ghcr.io/example/jobs-python:1.4 in 12.3s12s'),
      expect.stringContaining('Prepared the run2s'),
      expect.stringContaining('Installed the packages1m 17s'),
      expect.stringContaining('Ran python samples/chat/pr-summary/run.py46s'),
      expect.stringContaining('query is:open review-requested:@me'),
      expect.stringContaining('query is:open author:@me'),
      expect.stringContaining('Gmail: Send message'),
    ])
    expect(rows()[10]).toContain('to alice@example.com · subject Morning PR summary')
    expect(rows()[8]).toContain('GitHub: Search pull requests')
    expect(screen.getByText(/Finished in 2m 43s\./)).toBeTruthy()
    expect(screen.getByText('review requests: 39, own PRs: 84, sent: True')).toBeTruthy()

    // The mail send opens to what it asked and why Tapas let it through.
    await userEvent.click(screen.getByRole('button', { name: /Gmail: Send message/ }))
    const mail = screen.getByRole('button', { name: /Gmail: Send message/ }).closest('.work-row') as HTMLElement
    expect(mail.textContent).toContain('"to": "alice@example.com"')
    expect(mail.textContent).toContain('Allowed: Mail goes only to you')
  })

  it('names the event that started it, as text', async () => {
    const activity = morningActivity as { run: object }
    open({ ...activity, run: { ...activity.run, trigger: 'event', event: { source: 'address', id: 'ev-<42>', at: '2026-12-30T09:00:00Z' } } })
    renderApp(`/jobs/${MORNING_JOB}/runs/${MORNING_RUN}`)
    expect(await screen.findByText(/From an event/, {}, { timeout: 5000 })).toBeTruthy()
    expect(screen.getByText('ev-<42>')).toBeTruthy()
  })

  it('leads with the line the run set for people, when it set one', async () => {
    const activity = morningActivity as { run: object }
    open({ ...activity, run: { ...activity.run, result: 'Both accepted the next steps.' } })
    renderApp(`/jobs/${MORNING_JOB}/runs/${MORNING_RUN}`)
    expect(await screen.findByText('Both accepted the next steps.', { selector: '.run-result' })).toBeTruthy()
  })

  it('shows a run that goes live, never silent: what it waits on, and the output so far', async () => {
    open(morningGoing, { [`GET ${RUN}/log`]: { body: 'review requests: 39\n' } })
    renderApp(`/jobs/${MORNING_JOB}/runs/${MORNING_RUN}`)
    expect(await screen.findByText('Waiting for the command to finish.', {}, { timeout: 5000 })).toBeTruthy()
    expect(await screen.findByText(/Running python samples\/chat\/pr-summary\/run.py/)).toBeTruthy()
    expect(await screen.findByText(/review requests: 39/)).toBeTruthy()
    expect(screen.queryByText(/Finished in/)).toBeNull()
  })

  it('opens the run at once when Run now is pressed on the workflow page', async () => {
    const api = open(morningGoing, { [`POST /api/jobs/${MORNING_JOB}/run`]: { status: 201, body: { ...morningRunView, outcome: 'Running', finishTime: undefined } } })
    renderApp(`/jobs/${MORNING_JOB}`)
    await userEvent.click(await screen.findByRole('button', { name: 'Run now' }))
    expect(await screen.findByText('Waiting for the command to finish.', {}, { timeout: 5000 })).toBeTruthy()
    expect(location()).toBe(`/jobs/${MORNING_JOB}/runs/${MORNING_RUN}`)
    expect(api.count('POST', `/api/jobs/${MORNING_JOB}/run`)).toBe(1)
    expect(within(document.querySelector('.crumbs') as HTMLElement).getByRole('link', { name: 'Morning PR summary' })).toBeTruthy()
  })
})

describe('a run of an installed shared workflow', () => {
  it('shows its pixi task as the command it ran, to the person who installed it', async () => {
    const installed = { ...morningJob, name: 'weekly-mailer', displayName: 'Weekly mailer', engine: 'workflow', source: 'Workflows/weekly-mailer/v2', command: 'send-mail', installed: { workflow: 'w-1', version: 2 } }
    const run = '/api/jobs/weekly-mailer/runs/r-7'
    open(morningActivity, {
      'GET /api/jobs/weekly-mailer': { body: installed },
      [`GET ${run}/activity`]: { body: morningActivity },
      [`GET ${run}/log`]: { body: 'sent 1 mail\n' },
      [`GET ${run}/agent`]: { body: { messages: [] } },
    })
    renderApp('/jobs/weekly-mailer/runs/r-7')
    expect(await screen.findByText('Worked for 2m 43s', {}, { timeout: 5000 })).toBeTruthy()
    expect(screen.getByText('Ran pixi run --frozen send-mail')).toBeTruthy()
    expect(screen.getByText(/sent 1 mail/)).toBeTruthy()
  })
})
