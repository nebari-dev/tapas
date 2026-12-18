import { screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { location, mockApi, renderApp, type Reply } from '../../test/api'
import { engines, me } from '../../test/fixtures'
import { choose } from '../../test/select'
import { installedJob, mailer, mailerV2, workflow } from './fixtures'

afterEach(() => vi.unstubAllGlobals())

const onV1 = { ...installedJob, installed: { workflow: 'w-1', version: 1 } }

const changes = {
  files: [
    { path: 'scripts/mail.py', change: 'changed' },
    { path: 'scripts/old.py', change: 'removed' },
    { path: 'templates/mail.html', change: 'added' },
  ],
  accessAdded: {
    calls: [{ connector: 'gdrive', connectorName: 'Google Drive', tool: 'gdrive__read_file', mode: 'read' }],
    rules: [],
  },
  inputsAdded: [{ name: 'recipient', label: 'Recipient', description: 'Who gets the mail.' }],
}

function open(job: unknown, extra: Record<string, Reply | Reply[]> = {}, user: unknown = me) {
  return mockApi({
    'GET /api/me': { body: user },
    'GET /api/engines': { body: { items: engines } },
    'GET /api/jobs': { body: { items: [] } },
    'GET /api/workflows': { body: { items: [workflow] } },
    'GET /api/workflows/w-1': { body: mailer },
    'GET /api/workflows/w-1/versions/2': { body: mailerV2 },
    'GET /api/workflows/w-1/versions/2/changes': { body: changes },
    'GET /api/jobs/weekly-mailer': { body: job },
    ...extra,
  })
}

describe('An installed copy', () => {
  it('says where it came from and that a newer version is out', async () => {
    open(onV1)
    renderApp('/jobs/weekly-mailer')
    const card = await screen.findByRole('region', { name: 'Installed workflow' })
    expect(await within(card).findByText(/Weekly mailer, version 1, published by bob/)).toBeTruthy()
    expect(within(card).getByText('Version 2 is out.')).toBeTruthy()
  })

  it('shows what changed, new access included, before moving to another version', async () => {
    const api = open(onV1)
    renderApp('/jobs/weekly-mailer')
    const card = await screen.findByRole('region', { name: 'Installed workflow' })
    await choose(await within(card).findByLabelText('Version'), 'Version 2: Adds a recipient')
    const changed = await within(card).findByRole('list', { name: 'Files that change' })
    expect(within(changed).getAllByRole('listitem').map((li) => li.textContent)).toEqual(['changed scripts/mail.py', 'removed scripts/old.py', 'added templates/mail.html'])
    // The changed file can be read as it is in the new version.
    await userEvent.click(within(card).getByRole('button', { name: 'scripts/mail.py' }))
    expect(within(card).getByText('print("mail the week")')).toBeTruthy()
    const access = within(card).getByRole('region', { name: 'New connector calls' })
    expect(within(access).getByText('read_file')).toBeTruthy()
    expect(within(access).getByText(/you approve them again/)).toBeTruthy()
    expect(within(card).getByRole('list', { name: 'New inputs' }).textContent).toContain('Recipient')
    expect(within(card).getByText(/Your schedule and inputs stay/)).toBeTruthy()
    expect(api.calls.find((c) => c.path.startsWith('/api/workflows/w-1/versions/2/changes'))?.path).toBe('/api/workflows/w-1/versions/2/changes?from=1')
  })

  it('moves to the picked version and opens the plan when it needs new access', async () => {
    const api = open(onV1, {
      'PUT /api/jobs/weekly-mailer/workflow-version': { body: { job: installedJob, plan: { id: 'p-10' } } },
      'GET /api/plans/p-10': { status: 404, body: { title: 'gone' } },
    })
    renderApp('/jobs/weekly-mailer')
    const card = await screen.findByRole('region', { name: 'Installed workflow' })
    await choose(await within(card).findByLabelText('Version'), 'Version 2: Adds a recipient')
    await userEvent.click(await within(card).findByRole('button', { name: 'Move to version 2' }))
    await waitFor(() => expect(location()).toBe('/plans/p-10'))
    expect(api.calls.find((c) => c.method === 'PUT')?.body).toEqual({ version: 2 })
  })

  it('stays on the page with the moved copy when no new access is needed', async () => {
    open(onV1, {
      'GET /api/workflows/w-1/versions/2/changes': { body: { ...changes, accessAdded: { calls: [], rules: [] } } },
      'PUT /api/jobs/weekly-mailer/workflow-version': { body: { job: installedJob } },
    })
    renderApp('/jobs/weekly-mailer')
    const card = await screen.findByRole('region', { name: 'Installed workflow' })
    await choose(await within(card).findByLabelText('Version'), 'Version 2: Adds a recipient')
    expect(await within(card).findByText('No new connector calls.')).toBeTruthy()
    await userEvent.click(within(card).getByRole('button', { name: 'Move to version 2' }))
    expect(await within(card).findByText(/Weekly mailer, version 2, published by bob/)).toBeTruthy()
    expect(location()).toBe('/jobs/weekly-mailer')
  })

  it('tells the owner when the publisher withdrew the workflow', async () => {
    open(onV1, { 'GET /api/workflows/w-1': { status: 404, body: { title: 'No workflow with that id.' } } })
    renderApp('/jobs/weekly-mailer')
    const card = await screen.findByRole('region', { name: 'Installed workflow' })
    expect(await within(card).findByText('Its publisher withdrew this workflow. Your copy keeps running version 1.')).toBeTruthy()
  })
})

describe('Withdrawing a workflow', () => {
  it('lets its publisher withdraw it from Shared workflows', async () => {
    const api = open(onV1, {
      'GET /api/workflows': { body: { items: [{ ...workflow, publisher: me.id }] } },
      'DELETE /api/workflows/w-1': { status: 204 },
    })
    renderApp('/workflows/shared')
    const row = (await screen.findByText('Weekly mailer')).closest('li') as HTMLElement
    await userEvent.click(within(row).getByRole('button', { name: 'Withdraw' }))
    const dialog = await screen.findByRole('alertdialog', { name: 'Withdraw Weekly mailer?' })
    expect(within(dialog).getByText(/Copies already installed stay/)).toBeTruthy()
    await userEvent.click(within(dialog).getByRole('button', { name: 'Withdraw' }))
    await waitFor(() => expect(api.count('DELETE', '/api/workflows/w-1')).toBe(1))
  })

  it('offers no Withdraw on what others published', async () => {
    open(onV1)
    renderApp('/workflows/shared')
    const row = (await screen.findByText('Weekly mailer')).closest('li') as HTMLElement
    expect(within(row).queryByRole('button', { name: 'Withdraw' })).toBeNull()
  })
})
