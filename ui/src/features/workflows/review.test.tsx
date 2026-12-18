// What a person reviews is what gets installed, moved or published, and
// publisher text cannot hide what it says (from the security review on #319).
import { screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { mockApi, renderApp, type Reply } from '../../test/api'
import { engines, me, weeklyDetail } from '../../test/fixtures'
import { choose } from '../../test/select'
import { changes, installedJob, mailer, mailerV2, workflow } from './fixtures'

afterEach(() => vi.unstubAllGlobals())

const RLO = '‮'
const textOnly = mailerV2.files.filter((f) => f.text !== undefined)
const v1 = { ...mailerV2, ...mailer.versions[1], files: textOnly }
const v2 = { ...mailerV2, files: textOnly }

function base(extra: Record<string, Reply | Reply[]> = {}) {
  return mockApi({
    'GET /api/me': { body: me },
    'GET /api/engines': { body: { items: engines } },
    'GET /api/jobs': { body: { items: [] } },
    'GET /api/workflows': { body: { items: [workflow] } },
    'GET /api/workflows/w-1': { body: mailer },
    'GET /api/workflows/w-1/versions/1': { body: v1 },
    'GET /api/workflows/w-1/versions/2': { body: v2 },
    'GET /api/workflows/w-1/versions/2/changes': { body: changes },
    'GET /api/connectors': { body: { items: [] } },
    ...extra,
  })
}

describe('Install review', () => {
  it('installs the version the list linked to, with its digest, even when a newer one is out', async () => {
    const api = base({ 'POST /api/workflows/w-1/install': { status: 201, body: { job: installedJob } }, 'GET /api/jobs/weekly-mailer': { body: installedJob } })
    renderApp('/workflows/shared')
    const row = (await screen.findByText('weekly-mailer')).closest('li') as HTMLElement
    expect(within(row).getByRole('link', { name: 'Review and install' }).getAttribute('href')).toBe('/workflows/shared/w-1?version=2')
    renderApp('/workflows/shared/w-1?version=1')
    await userEvent.type(await screen.findByLabelText('Recipient'), 'team@example.com')
    await userEvent.click(screen.getByRole('button', { name: 'Install version 1' }))
    await waitFor(() => expect(api.count('POST', '/api/workflows/w-1/install')).toBe(1))
    expect(api.calls.find((c) => c.method === 'POST')?.body).toMatchObject({ version: 1, digest: mailer.versions[1].digest })
  })

  it('shows hidden characters in what the publisher wrote', async () => {
    base({
      'GET /api/workflows': { body: { items: [{ ...workflow, name: `weekly-${RLO}reliam` }] } },
      'GET /api/workflows/w-1': { body: { ...mailer, name: `weekly-${RLO}reliam`, description: `Sums${RLO}` } },
    })
    renderApp('/workflows/shared/w-1?version=2')
    expect(await screen.findByRole('heading', { name: 'Install weekly-\\u202ereliam' })).toBeTruthy()
    expect(screen.getByText('Sums\\u202e')).toBeTruthy()
  })

  it('asks the installer to confirm before installing files it cannot show', async () => {
    const api = base({ 'GET /api/workflows/w-1/versions/2': { body: mailerV2 }, 'POST /api/workflows/w-1/install': { status: 201, body: { job: installedJob } }, 'GET /api/jobs/weekly-mailer': { body: installedJob } })
    renderApp('/workflows/shared/w-1?version=2')
    await userEvent.type(await screen.findByLabelText('Recipient'), 'team@example.com')
    const warn = screen.getByRole('region', { name: 'Files' })
    expect(within(warn).getByText(/Tapas cannot show 1 file/)).toBeTruthy()
    const install = screen.getByRole('button', { name: 'Install version 2' }) as HTMLButtonElement
    expect(install.disabled).toBe(true)
    await userEvent.click(screen.getByRole('checkbox', { name: /install it with files I could not read here/ }))
    await userEvent.click(install)
    await waitFor(() => expect(api.count('POST', '/api/workflows/w-1/install')).toBe(1))
  })
})

describe('Moving a copy', () => {
  const onV1 = { ...installedJob, installed: { workflow: 'w-1', version: 1 } }

  it('offers the move only once what changes has loaded', async () => {
    let release = () => {}
    const held = new Promise<void>((r) => (release = r))
    base({ 'GET /api/jobs/weekly-mailer': { body: onV1 }, 'GET /api/workflows/w-1/versions/2/changes': { body: changes, hold: held } })
    renderApp('/jobs/weekly-mailer')
    const card = await screen.findByRole('region', { name: 'Installed workflow' })
    await choose(await within(card).findByLabelText('Version'), 'Version 2: Adds a recipient')
    expect(within(card).queryByRole('button', { name: 'Move to version 2' })).toBeNull()
    release()
    expect(await within(card).findByRole('button', { name: 'Move to version 2' })).toBeTruthy()
  })

  it('asks for the inputs the new version adds, showing their defaults, and sends them with the digest', async () => {
    const api = base({
      'GET /api/jobs/weekly-mailer': { body: onV1 },
      'GET /api/workflows/w-1/versions/2/changes': { body: { ...changes, accessAdded: { calls: [], rules: [] }, inputsAdded: [{ name: 'recipient', type: 'string', default: 'bob@example.com' }] } },
      'PUT /api/jobs/weekly-mailer/workflow-version': { body: { job: installedJob } },
    })
    renderApp('/jobs/weekly-mailer')
    const card = await screen.findByRole('region', { name: 'Installed workflow' })
    await choose(await within(card).findByLabelText('Version'), 'Version 2: Adds a recipient')
    const input = (await within(card).findByLabelText('Recipient')) as HTMLInputElement
    expect(input.value).toBe('bob@example.com')
    await userEvent.clear(input)
    await userEvent.type(input, 'alice@example.com')
    await userEvent.click(within(card).getByRole('button', { name: 'Move to version 2' }))
    await waitFor(() => expect(api.count('PUT', '/api/jobs/weekly-mailer/workflow-version')).toBe(1))
    expect(api.calls.find((c) => c.method === 'PUT')?.body).toEqual({ version: 2, digest: mailer.versions[0].digest, inputs: { recipient: 'alice@example.com' } })
  })
})

describe('Publishing', () => {
  it('publishes the files it previewed: the preview\'s tag goes with it', async () => {
    const api = base({
      'GET /api/jobs/weekly-report': { body: weeklyDetail },
      'GET /api/jobs/weekly-report/publish-preview': { body: { name: 'weekly-mailer', description: 'Mails the week.', files: textOnly, left: [], tag: 'sha-0123456789ab' } },
      'POST /api/jobs/weekly-report/publish': { status: 201, body: { workflow, version: mailer.versions[0] } },
    })
    renderApp('/jobs/weekly-report')
    await userEvent.click(await screen.findByRole('button', { name: 'Publish' }))
    const d = await screen.findByRole('alertdialog')
    await within(d).findByRole('list', { name: 'Files that go out' })
    await userEvent.click(within(d).getByRole('button', { name: 'Publish' }))
    await waitFor(() => expect(api.count('POST', '/api/jobs/weekly-report/publish')).toBe(1))
    expect(api.calls.find((c) => c.method === 'POST')?.body).toMatchObject({ tag: 'sha-0123456789ab' })
  })
})
