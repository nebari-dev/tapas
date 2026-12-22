import { screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { location, mockApi, renderApp, type Reply } from '../../test/api'
import { engines, me } from '../../test/fixtures'
import { installedJob, mailer, mailerV2, notConnected, textFiles, workflow } from './fixtures'

afterEach(() => vi.unstubAllGlobals())

function base(extra: Record<string, Reply | Reply[]> = {}) {
  return mockApi({
    'GET /api/me': { body: me },
    'GET /api/engines': { body: { items: engines } },
    'GET /api/jobs': { body: { items: [] } },
    'GET /api/workflows': { body: { items: [workflow] } },
    'GET /api/workflows/w-1': { body: mailer },
    // Every file readable; the test of files Tapas cannot show uses mailerV2 as it is.
    'GET /api/workflows/w-1/versions/2': { body: { ...mailerV2, files: textFiles } },
    'GET /api/connectors': { body: { items: [notConnected] } },
    ...extra,
  })
}

describe('Shared workflows', () => {
  it('lists what colleagues published and opens one to review before installing', async () => {
    base()
    renderApp('/jobs')
    await userEvent.click(await screen.findByRole('link', { name: 'Shared workflows' }))
    const row = (await screen.findByText('weekly-mailer')).closest('li') as HTMLElement
    expect(within(row).getByText('Mails the week by region.')).toBeTruthy()
    expect(within(row).getByText(/Version 2, published by bob/)).toBeTruthy()
    await userEvent.click(within(row).getByRole('link', { name: 'Review and install' }))
    expect(await screen.findByRole('heading', { name: 'Install weekly-mailer' })).toBeTruthy()
    expect(location()).toBe('/workflows/shared/w-1?version=2')
  })

  it('is not offered while sharing is off', async () => {
    base({ 'GET /api/workflows': { status: 404, body: { title: 'Sharing workflows is not turned on on this install.' } } })
    renderApp('/jobs')
    expect(await screen.findByRole('heading', { name: 'Workflows' })).toBeTruthy()
    await waitFor(() => expect(screen.queryByRole('link', { name: 'Shared workflows' })).toBeNull())
  })
})

describe('Installing a shared workflow', () => {
  it('shows every file, the text of each and the pinned digest', async () => {
    base({ 'GET /api/workflows/w-1/versions/2': { body: mailerV2 } })
    renderApp('/workflows/shared/w-1')
    const files = await screen.findByRole('region', { name: 'Files' })
    const listed = within(within(files).getByRole('list', { name: 'Files in this version' })).getAllByRole('listitem')
    expect(listed.map((li) => li.querySelector('code')?.textContent)).toEqual(['SKILL.md', 'pixi.lock', 'pixi.toml', 'scripts/mail.py', 'workflow.yaml', 'logo.png'])
    await userEvent.click(within(files).getByRole('button', { name: 'scripts/mail.py' }))
    expect(within(files).getByText('print("mail the week")')).toBeTruthy()
    // A file with no text (a binary, or one too large to show) says so instead.
    await userEvent.click(within(files).getByRole('button', { name: 'logo.png' }))
    expect(within(files).getByText(/not shown here/)).toBeTruthy()
    expect(screen.getByText(mailerV2.ref)).toBeTruthy()
  })

  it('says whether it asks people other than you, in your name', async () => {
    const asks = { ...mailerV2, files: textFiles, workflow: { ...mailerV2.workflow, access: { ...mailerV2.workflow.access, askPeople: true } } }
    base({ 'GET /api/workflows/w-1/versions/2': { body: asks } })
    renderApp('/workflows/shared/w-1')
    const who = await screen.findByRole('region', { name: 'Who it asks' })
    expect(within(who).getByText(/asks people on this platform questions in your name/)).toBeTruthy()
  })

  it('says whether its runs use your model, before you install', async () => {
    const uses = { ...mailerV2, files: textFiles, workflow: { ...mailerV2.workflow, model: true } }
    base({ 'GET /api/workflows/w-1/versions/2': { body: uses } })
    renderApp('/workflows/shared/w-1')
    const part = await screen.findByRole('region', { name: 'Model' })
    expect(within(part).getByText(/use your AI model/)).toBeTruthy()
  })

  it('shows the connector calls it needs and offers to connect a missing account', async () => {
    base({ 'POST /api/connectors/c-gmail/connect': { body: { authorizeUrl: 'https://accounts.example.com/authorize' } } })
    const assign = vi.fn()
    vi.stubGlobal('location', { ...window.location, assign })
    renderApp('/workflows/shared/w-1')
    const access = await screen.findByRole('region', { name: 'Connector calls it needs' })
    const calls = within(within(access).getByRole('list', { name: 'Calls it may make' })).getAllByRole('listitem')
    expect(calls[0].textContent).toContain('send_message')
    expect(calls[0].textContent).toContain('Writes')
    expect(within(access).getByText(/Your copy makes none of these calls until a plan for them is approved/)).toBeTruthy()
    const missing = await within(access).findByRole('list', { name: 'Accounts to connect' })
    expect(missing.textContent).toContain('Gmail')
    await userEvent.click(within(missing).getByRole('button', { name: 'Connect Gmail' }))
    await waitFor(() => expect(assign).toHaveBeenCalledWith('https://accounts.example.com/authorize'))
  })

  it("shows each rule in Tapas's words, with the examples Tapas made up, and a rule it could not word by its template", async () => {
    const access = mailerV2.workflow.access
    const unworded = { template: 'repo-in-orgs', tool: 'gmail__send_message', params: { orgs: ['Only to you'] }, problem: 'This install has no connector for gmail__send_message.' }
    base({
      'GET /api/workflows/w-1/versions/2': {
        body: { ...mailerV2, files: textFiles, workflow: { ...mailerV2.workflow, access: { ...access, rules: [...(access.rules ?? []), unworded] } } },
      },
    })
    renderApp('/workflows/shared/w-1')
    const region = await screen.findByRole('region', { name: 'Connector calls it needs' })
    expect(within(region).getByText('Mail goes only to you')).toBeTruthy()
    expect(within(region).getByText('Mail to someone else')).toBeTruthy()
    expect(within(region).getByText(/no connector for gmail__send_message/)).toBeTruthy()
    // The publisher's parameters never stand in for a rule's words.
    expect(within(region).queryByText('Only to you')).toBeNull()
  })

  it('takes the inputs and the installer\'s own schedule, then opens the paused copy', async () => {
    const api = base({
      'POST /api/workflows/w-1/install': { status: 201, body: { job: installedJob } },
      'GET /api/jobs/weekly-mailer': { body: installedJob },
    })
    renderApp('/workflows/shared/w-1')
    const inputs = await screen.findByRole('region', { name: 'Inputs' })
    const region = within(inputs).getByLabelText('Region')
    expect((region as HTMLInputElement).value).toBe('emea')
    await userEvent.clear(region)
    await userEvent.type(region, 'apac')
    // The author's schedule is shown as a suggestion the installer can change.
    const when = screen.getByRole('region', { name: 'When it runs' })
    // The time reads on the machine's clock: "08:00 AM" where the locale uses 12 hours, "08:00" where it uses 24.
    expect(within(when).getByText(/^The publisher's schedule: At 08:00( AM)?, only on Monday \(Europe\/London\)\. Pick your own; it starts paused until you resume it\.$/)).toBeTruthy()
    const install = screen.getByRole('button', { name: 'Install version 2' })
    // Required inputs must be filled first.
    await userEvent.clear(within(inputs).getByLabelText('Recipient'))
    await userEvent.click(install)
    expect(within(inputs).getByText('Fill this in.')).toBeTruthy()
    expect(api.count('POST', '/api/workflows/w-1/install')).toBe(0)
    await userEvent.type(within(inputs).getByLabelText('Recipient'), 'team@example.com')
    await userEvent.click(install)
    await waitFor(() => expect(location()).toBe('/jobs/weekly-mailer'))
    expect(api.calls.find((c) => c.method === 'POST' && c.path === '/api/workflows/w-1/install')?.body).toEqual({
      version: 2,
      schedule: { cron: '0 8 * * 1', timeZone: 'Europe/London' },
      inputs: { region: 'apac', recipient: 'team@example.com' },
    })
  })

  it('asks for no input its trigger fills, and lets an input with an empty default stay empty', async () => {
    const answered = {
      ...mailerV2,
      files: textFiles,
      workflow: {
        ...mailerV2.workflow,
        triggers: [{ kind: 'answer' }],
        triggerInputs: ['key', 'answer'],
        inputs: [
          { name: 'report', type: 'string', default: '', description: 'What to report' },
          { name: 'key', type: 'string' },
          { name: 'answer', type: 'string' },
        ],
      },
    }
    const api = base({
      'GET /api/workflows/w-1/versions/2': { body: answered },
      'POST /api/workflows/w-1/install': { status: 201, body: { job: installedJob } },
      'GET /api/jobs/weekly-mailer': { body: installedJob },
    })
    renderApp('/workflows/shared/w-1')
    const inputs = await screen.findByRole('region', { name: 'Inputs' })
    expect(within(inputs).getByLabelText('Report')).toBeTruthy()
    expect(within(inputs).queryByLabelText('Key')).toBeNull()
    expect(within(inputs).queryByLabelText('Answer')).toBeNull()
    await userEvent.click(screen.getByRole('button', { name: 'Install version 2' }))
    await waitFor(() => expect(location()).toBe('/jobs/weekly-mailer'))
    expect(api.calls.find((c) => c.method === 'POST' && c.path === '/api/workflows/w-1/install')?.body).toMatchObject({ inputs: { report: '' } })
  })

  it('opens the paused job when it needs no connector calls', async () => {
    base({
      'GET /api/workflows/w-1/versions/2': { body: { ...mailerV2, files: textFiles, workflow: { ...mailerV2.workflow, access: { calls: [], rules: [], examples: [] } } } },
      'POST /api/workflows/w-1/install': { status: 201, body: { job: installedJob } },
      'GET /api/jobs/weekly-mailer': { body: installedJob },
    })
    renderApp('/workflows/shared/w-1')
    expect(await screen.findByText('It makes no connector calls.')).toBeTruthy()
    await userEvent.type(screen.getByLabelText('Recipient'), 'team@example.com')
    await userEvent.click(screen.getByRole('button', { name: 'Install version 2' }))
    await waitFor(() => expect(location()).toBe('/jobs/weekly-mailer'))
  })

  it('installs to run only on demand when the installer turns the schedule off', async () => {
    const api = base({
      'POST /api/workflows/w-1/install': { status: 201, body: { job: installedJob } },
      'GET /api/jobs/weekly-mailer': { body: installedJob },
    })
    renderApp('/workflows/shared/w-1')
    await userEvent.type(await screen.findByLabelText('Recipient'), 'team@example.com')
    await userEvent.click(screen.getByRole('checkbox', { name: 'On a schedule' }))
    await userEvent.click(screen.getByRole('button', { name: 'Install version 2' }))
    await waitFor(() => expect(api.count('POST', '/api/workflows/w-1/install')).toBe(1))
    expect(api.calls.find((c) => c.path === '/api/workflows/w-1/install')?.body).not.toHaveProperty('schedule')
  })
})
