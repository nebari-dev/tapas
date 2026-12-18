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
  files: mailerV2.files,
  left: ['.pixi/envs/default/bin/python', 'outputs/report.html'],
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

describe('Publishing a workflow', () => {
  it('shows the files that go out and what is left out before publishing', async () => {
    open()
    renderApp('/jobs/weekly-report')
    const d = await dialog()
    const going = await within(d).findByRole('list', { name: 'Files that go out' })
    expect(within(going).getAllByRole('listitem')).toHaveLength(mailerV2.files?.length ?? 0)
    const left = within(d).getByRole('list', { name: 'Left out' })
    expect(within(left).getAllByRole('listitem').map((li) => li.textContent)).toEqual(preview.left)
    expect(within(d).getByText(/never its secrets, variables, outputs or connector approvals/)).toBeTruthy()
  })

  it('shows the name and description SKILL.md gives it, sends what changed, then says which version it became', async () => {
    const api = open({
      'POST /api/jobs/weekly-report/publish': { status: 201, body: { workflow: { ...workflow, latest: 3 }, version: { ...versions[0], version: 3 } } },
    })
    renderApp('/jobs/weekly-report')
    const d = await dialog()
    await within(d).findByRole('list', { name: 'Files that go out' })
    expect(within(d).getByText('weekly-mailer')).toBeTruthy()
    expect(within(d).getByText('Mails the week by region.')).toBeTruthy()
    expect(within(d).queryByLabelText('What it does')).toBeNull()
    await userEvent.type(within(d).getByLabelText('What changed'), 'Adds a recipient')
    await userEvent.click(within(d).getByRole('button', { name: 'Publish' }))
    expect(await screen.findByText('Published as version 3.')).toBeTruthy()
    expect(api.calls.find((c) => c.method === 'POST' && c.path === '/api/jobs/weekly-report/publish')?.body).toEqual({ changes: 'Adds a recipient', tag: 'sha-0123456789ab' })
  })

  it('will not publish a folder with files that look like credentials', async () => {
    const api = open({ 'GET /api/jobs/weekly-report/publish-preview': { body: { ...preview, refused: ['.env'] } } })
    renderApp('/jobs/weekly-report')
    const d = await dialog()
    const refused = await within(d).findByRole('list', { name: 'Looks like credentials' })
    expect(refused.textContent).toContain('.env')
    expect((within(d).getByRole('button', { name: 'Publish' }) as HTMLButtonElement).disabled).toBe(true)
    expect(api.count('POST', '/api/jobs/weekly-report/publish')).toBe(0)
  })

  it('shows the server\'s words when nothing changed since the last version', async () => {
    open({ 'POST /api/jobs/weekly-report/publish': { status: 409, body: { title: 'Nothing changed since version 2.' } } })
    renderApp('/jobs/weekly-report')
    const d = await dialog()
    await within(d).findByRole('list', { name: 'Files that go out' })
    await userEvent.click(within(d).getByRole('button', { name: 'Publish' }))
    expect(await within(d).findByText('Nothing changed since version 2.')).toBeTruthy()
  })

  it('is not offered while sharing is off', async () => {
    open({ 'GET /api/workflows': { status: 404, body: { title: 'off' } } })
    renderApp('/jobs/weekly-report')
    expect(await screen.findByRole('heading', { name: weeklyDetail.displayName })).toBeTruthy()
    await waitFor(() => expect(screen.queryByRole('button', { name: 'Publish' })).toBeNull())
  })
})
