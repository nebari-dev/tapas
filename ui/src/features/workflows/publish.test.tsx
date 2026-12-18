import { screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { mockApi, renderApp, type Reply } from '../../test/api'
import { engines, me, weeklyDetail } from '../../test/fixtures'
import { mailerV2, versions, workflow } from './fixtures'

afterEach(() => vi.unstubAllGlobals())

const preview = {
  name: 'weekly-mailer',
  description: 'Mails the week by region.',
  tag: 'sha-0123456789ab',
  plan: 'plan-1',
  files: (mailerV2.files ?? []).map(({ path, size, digest }) => ({ path, size, digest })),
  left: ['.pixi/envs/default/bin/python', 'outputs/report.html'],
  latest: 0,
}

function open(extra: Record<string, Reply | Reply[]> = {}) {
  return mockApi({
    'GET /api/me': { body: me },
    'GET /api/engines': { body: { items: engines } },
    'GET /api/jobs': { body: { items: [] } },
    'GET /api/workflows': { body: { items: [workflow] } },
    'GET /api/jobs/weekly-report': { body: weeklyDetail },
    'GET /api/jobs/weekly-report/publish-preview': { body: preview },
    ...extra,
  })
}

async function dialog() {
  await userEvent.click(await screen.findByRole('button', { name: 'Publish' }))
  return screen.findByRole('alertdialog', { name: `Publish ${weeklyDetail.displayName}?` })
}

const publishButton = (d: HTMLElement) => within(d).getByRole('button', { name: 'Publish' }) as HTMLButtonElement
const sent = (api: ReturnType<typeof open>) => api.calls.find((c) => c.method === 'POST' && c.path === '/api/jobs/weekly-report/publish')?.body

describe('Publishing a workflow', () => {
  it('says in one line what publishing shares, with the details behind What is shared?', async () => {
    open()
    renderApp('/jobs/weekly-report')
    const d = await dialog()
    expect(within(d).getByText('Colleagues can install their own copy, which runs as them. Secrets and settings are never shared.')).toBeTruthy()
    const shared = within(d).getByText('What is shared?').closest('details') as HTMLDetailsElement
    expect(shared.open).toBe(false)
    await userEvent.click(within(d).getByText('What is shared?'))
    expect(shared.open).toBe(true)
    expect(within(shared).getByText(/never its secrets, variables, outputs or connector approvals/)).toBeTruthy()
  })

  it('lists the files that go out, collapsed until opened, and what is left out', async () => {
    open()
    renderApp('/jobs/weekly-report')
    const d = await dialog()
    const summary = await within(d).findByText(`${preview.files.length} files go out`)
    const files = summary.closest('details') as HTMLDetailsElement
    expect(files.open).toBe(false)
    await userEvent.click(summary)
    expect(files.open).toBe(true)
    const going = within(files).getByRole('list', { name: 'Files that go out' })
    expect(within(going).getAllByRole('listitem').map((li) => li.querySelector('code')?.textContent)).toEqual(preview.files.map((f) => f.path))
    const left = within(files).getByRole('list', { name: 'Left out' })
    expect(within(left).getAllByRole('listitem').map((li) => li.textContent)).toEqual(preview.left)
  })

  it('asks what a first version does, filled in from SKILL.md, and sends it with no What changed', async () => {
    const api = open({
      'POST /api/jobs/weekly-report/publish': { status: 201, body: { workflow: { ...workflow, latest: 1 }, version: { ...versions[1], version: 1 } } },
    })
    renderApp('/jobs/weekly-report')
    const d = await dialog()
    const what = (await within(d).findByLabelText('What does it do?')) as HTMLInputElement
    expect(what.value).toBe('Mails the week by region.')
    expect(within(d).queryByLabelText('What changed')).toBeNull()
    await userEvent.clear(what)
    await userEvent.type(what, 'Mails a summary of the week.')
    await userEvent.click(publishButton(d))
    expect(await screen.findByText('Published as version 1.')).toBeTruthy()
    expect(sent(api)).toEqual({ description: 'Mails a summary of the week.', plan: 'plan-1' })
  })

  it('asks what changed from version 2 on, and not what it does', async () => {
    const api = open({
      'GET /api/jobs/weekly-report/publish-preview': { body: { ...preview, latest: 2 } },
      'POST /api/jobs/weekly-report/publish': { status: 201, body: { workflow: { ...workflow, latest: 3 }, version: { ...versions[0], version: 3 } } },
    })
    renderApp('/jobs/weekly-report')
    const d = await dialog()
    await userEvent.type(await within(d).findByLabelText('What changed'), 'Adds a recipient')
    expect(within(d).queryByLabelText('What does it do?')).toBeNull()
    expect(within(d).getByText('Mails the week by region.')).toBeTruthy()
    await userEvent.click(publishButton(d))
    expect(await screen.findByText('Published as version 3.')).toBeTruthy()
    expect(sent(api)).toEqual({ changes: 'Adds a recipient', plan: 'plan-1' })
  })

  it('publishes a job an agent made once the owner ticks that they checked what it runs', async () => {
    const api = open({
      'GET /api/jobs/weekly-report/publish-preview': { body: { ...preview, agentMade: true, jobVersion: 7 } },
      'POST /api/jobs/weekly-report/publish': { status: 201, body: { workflow: { ...workflow, latest: 1 }, version: { ...versions[1], version: 1 } } },
    })
    renderApp('/jobs/weekly-report')
    const d = await dialog()
    const checked = await within(d).findByRole('checkbox', { name: 'I checked what this runs' })
    expect(publishButton(d).disabled).toBe(true)
    expect(within(d).getByText('Tick that you checked what this runs.')).toBeTruthy()
    await userEvent.click(checked)
    expect(publishButton(d).disabled).toBe(false)
    expect(within(d).queryByText('Tick that you checked what this runs.')).toBeNull()
    await userEvent.click(publishButton(d))
    expect(await screen.findByText('Published as version 1.')).toBeTruthy()
    expect(sent(api)).toEqual({ description: 'Mails the week by region.', plan: 'plan-1', reviewed: 7 })
  })

  it('keeps Publish off, saying why, until a first version says what it does', async () => {
    let release = () => {}
    const held = new Promise<void>((r) => (release = r))
    open({ 'GET /api/jobs/weekly-report/publish-preview': { body: preview, hold: held } })
    renderApp('/jobs/weekly-report')
    const d = await dialog()
    expect(await within(d).findByText('Reading the folder')).toBeTruthy()
    expect(publishButton(d).disabled).toBe(true)
    release()
    const what = await within(d).findByLabelText('What does it do?')
    expect(publishButton(d).disabled).toBe(false)
    await userEvent.clear(what)
    expect(publishButton(d).disabled).toBe(true)
    expect(within(d).getByText('Say what it does.')).toBeTruthy()
  })

  it('will not publish a folder the server refuses, such as one with files that look like credentials', async () => {
    const api = open({ 'GET /api/jobs/weekly-report/publish-preview': { status: 422, body: { title: '.env usually holds credentials' } } })
    renderApp('/jobs/weekly-report')
    const d = await dialog()
    expect(await within(d).findByText('.env usually holds credentials')).toBeTruthy()
    expect(publishButton(d).disabled).toBe(true)
    expect(api.count('POST', '/api/jobs/weekly-report/publish')).toBe(0)
  })

  it('shows the server\'s words when nothing changed since the last version', async () => {
    open({
      'GET /api/jobs/weekly-report/publish-preview': { body: { ...preview, latest: 2 } },
      'POST /api/jobs/weekly-report/publish': { status: 409, body: { title: 'Nothing changed since version 2.' } },
    })
    renderApp('/jobs/weekly-report')
    const d = await dialog()
    await within(d).findByLabelText('What changed')
    await userEvent.click(publishButton(d))
    expect(await within(d).findByText('Nothing changed since version 2.')).toBeTruthy()
  })

  it('is not offered while sharing is off', async () => {
    open({ 'GET /api/workflows': { status: 404, body: { title: 'off' } } })
    renderApp('/jobs/weekly-report')
    expect(await screen.findByRole('heading', { name: weeklyDetail.displayName })).toBeTruthy()
    await waitFor(() => expect(screen.queryByRole('button', { name: 'Publish' })).toBeNull())
  })
})
