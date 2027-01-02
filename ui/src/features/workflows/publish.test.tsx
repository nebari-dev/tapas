import { act, screen, waitFor, within } from '@testing-library/react'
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
  folder: 'reports',
}

// The owner's job on PowerShift: a command job whose folder holds only its script and a README.
const commandPreview = {
  name: 'morning-pr-summary',
  description: "Sums up yesterday's pull requests.",
  tag: 'sha-0123456789ab',
  plan: 'plan-2',
  folder: 'samples/chat/pr-summary',
  script: 'samples/chat/pr-summary/run.py',
  latest: 0,
  left: [],
  files: [
    { path: 'README.md', size: 34, digest: 'sha256:1' },
    { path: 'SKILL.md', size: 120, digest: 'sha256:2', generated: true, text: "---\ndescription: Sums up yesterday's pull requests.\nname: morning-pr-summary\n---\n" },
    { path: 'pixi.lock', size: 9000, digest: 'sha256:3', generated: true },
    { path: 'pixi.toml', size: 200, digest: 'sha256:4', generated: true, text: '[tasks]\nrun = "python run.py"\n' },
    { path: 'run.py', size: 40, digest: 'sha256:5' },
    { path: 'workflow.yaml', size: 80, digest: 'sha256:6', generated: true, text: 'task: run\ntriggers:\n- cron: 0 8 * * 1-5\n  kind: schedule\n  timeZone: Europe/London\n' },
  ],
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

const publishButton = (d: HTMLElement, name = 'Publish') => within(d).getByRole('button', { name }) as HTMLButtonElement
const sent = (api: ReturnType<typeof open>) => api.calls.find((c) => c.method === 'POST' && c.path === '/api/jobs/weekly-report/publish')?.body
/** Every time words appear in the dialog. */
const times = (d: HTMLElement, words: RegExp) => (d.textContent ?? '').match(new RegExp(words.source, 'gi'))?.length ?? 0

describe('Publishing a workflow', () => {
  it('says in one sentence what publishing shares, with no disclosure of its own', async () => {
    open()
    renderApp('/jobs/weekly-report')
    const d = await dialog()
    expect(within(d).getByText('Colleagues install their own copy, which runs as them. Your secrets and settings stay with you.')).toBeTruthy()
    expect(within(d).queryByText('What is shared?')).toBeNull()
  })

  it('says in plain words what goes out, the files behind the app\'s disclosure, and no raw details markup', async () => {
    open()
    renderApp('/jobs/weekly-report')
    const d = await dialog()
    const toggle = await within(d).findByRole('button', { name: `${preview.files.length} files from the job's folder` })
    expect(toggle.getAttribute('aria-expanded')).toBe('false')
    expect(toggle.classList.contains('more-toggle')).toBe(true)
    expect(within(d).queryByRole('list', { name: 'Files that go out' })).toBeNull()
    // The folder's path is for whoever opens the list, not the summary line.
    expect(within(d).queryByText(/reports/)).toBeNull()
    await userEvent.click(toggle)
    expect(toggle.getAttribute('aria-expanded')).toBe('true')
    const going = within(d).getByRole('list', { name: 'Files that go out' })
    expect(within(going).getAllByRole('listitem').map((li) => li.querySelector('code')?.textContent)).toEqual(preview.files.map((f) => f.path))
    expect(within(d).getByRole('list', { name: 'Left out' }).textContent).toBe(preview.left.join(''))
    expect(within(d).getByText('Everyone who can make workflows can read these files, never your secrets, variables, outputs or approvals.')).toBeTruthy()
    expect(d.querySelector('details, summary')).toBeNull()
  })

  it('shows what a first version does, never asking for it, and sends it', async () => {
    const api = open({
      'POST /api/jobs/weekly-report/publish': { status: 201, body: { workflow: { ...workflow, latest: 1 }, version: { ...versions[1], version: 1 } } },
    })
    renderApp('/jobs/weekly-report')
    const d = await dialog()
    expect(await within(d).findByText('Mails the week by region.')).toBeTruthy()
    expect(within(d).queryByRole('textbox')).toBeNull()
    expect(within(d).queryByLabelText('What changed')).toBeNull()
    expect(publishButton(d).disabled).toBe(false)
    await userEvent.click(publishButton(d))
    expect(await screen.findByText('Published as version 1.')).toBeTruthy()
    expect(sent(api)).toEqual({ description: 'Mails the week by region.', plan: 'plan-1', folder: 'reports' })
  })

  it('lets the owner reword what it does behind Edit', async () => {
    const api = open({
      'POST /api/jobs/weekly-report/publish': { status: 201, body: { workflow: { ...workflow, latest: 1 }, version: { ...versions[1], version: 1 } } },
    })
    renderApp('/jobs/weekly-report')
    const d = await dialog()
    await userEvent.click(await within(d).findByRole('button', { name: 'Edit what it does' }))
    const what = within(d).getByRole('textbox', { name: 'What it does' }) as HTMLInputElement
    expect(what.value).toBe('Mails the week by region.')
    await userEvent.clear(what)
    expect(publishButton(d).disabled).toBe(true)
    expect(within(d).getByText('Say what it does.')).toBeTruthy()
    await userEvent.type(what, 'Mails a summary of the week.')
    await userEvent.click(publishButton(d))
    expect(await screen.findByText('Published as version 1.')).toBeTruthy()
    expect(sent(api)).toEqual({ description: 'Mails a summary of the week.', plan: 'plan-1', folder: 'reports' })
  })

  it('asks what changed from version 2 on, and shows what it does', async () => {
    const api = open({
      'GET /api/jobs/weekly-report/publish-preview': { body: { ...preview, latest: 2 } },
      'POST /api/jobs/weekly-report/publish': { status: 201, body: { workflow: { ...workflow, latest: 3 }, version: { ...versions[0], version: 3 } } },
    })
    renderApp('/jobs/weekly-report')
    const d = await dialog()
    await userEvent.type(await within(d).findByLabelText('What changed'), 'Adds a recipient')
    expect(within(d).queryByRole('button', { name: 'Edit what it does' })).toBeNull()
    expect(within(d).getByText('Mails the week by region.')).toBeTruthy()
    await userEvent.click(publishButton(d))
    expect(await screen.findByText('Published as version 3.')).toBeTruthy()
    expect(sent(api)).toEqual({ changes: 'Adds a recipient', plan: 'plan-1', folder: 'reports' })
  })

  it('takes the owner\'s word for a job an agent made in the Publish button itself, said once', async () => {
    const api = open({
      'GET /api/jobs/weekly-report/publish-preview': { body: { ...preview, agentMade: true, jobVersion: 7 } },
      'POST /api/jobs/weekly-report/publish': { status: 201, body: { workflow: { ...workflow, latest: 1 }, version: { ...versions[1], version: 1 } } },
    })
    renderApp('/jobs/weekly-report')
    const d = await dialog()
    const publish = (await within(d).findByRole('button', { name: 'Publish, I checked what it runs' })) as HTMLButtonElement
    expect(within(d).queryByRole('checkbox')).toBeNull()
    expect(times(d, /checked/)).toBe(1)
    expect(within(d).getByText(/A coding agent made or last changed this job\. Publishing lifts its agent limits/)).toBeTruthy()
    expect(publish.disabled).toBe(false)
    await userEvent.click(publish)
    expect(await screen.findByText('Published as version 1.')).toBeTruthy()
    expect(sent(api)).toEqual({ description: 'Mails the week by region.', plan: 'plan-1', folder: 'reports', reviewed: 7 })
  })

  it('keeps Publish off while it reads the folder, saying so', async () => {
    let release = () => {}
    const held = new Promise<void>((r) => (release = r))
    open({ 'GET /api/jobs/weekly-report/publish-preview': { body: preview, hold: held } })
    renderApp('/jobs/weekly-report')
    const d = await dialog()
    expect(await within(d).findByText('Reading the folder')).toBeTruthy()
    expect(publishButton(d).disabled).toBe(true)
    release()
    await within(d).findByText('Mails the week by region.')
    expect(publishButton(d).disabled).toBe(false)
  })

  it('will not publish a folder the server refuses, such as one with files that look like credentials', async () => {
    const api = open({ 'GET /api/jobs/weekly-report/publish-preview': { status: 422, body: { title: '.env usually holds credentials' } } })
    renderApp('/jobs/weekly-report')
    const d = await dialog()
    expect(await within(d).findByText('.env usually holds credentials')).toBeTruthy()
    expect(publishButton(d).disabled).toBe(true)
    expect(within(d).getByRole('button', { name: 'Choose a folder' })).toBeTruthy()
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

  // The owner's job on PowerShift: everything the dialog needs, the job already says.
  it('asks nothing the job answers, offers no other folder when the job\'s is found, and publishes at once', async () => {
    const api = open({
      'GET /api/jobs/weekly-report/publish-preview': { body: commandPreview },
      'POST /api/jobs/weekly-report/publish': { status: 201, body: { workflow: { ...workflow, name: 'morning-pr-summary', latest: 1 }, version: { ...versions[1], version: 1 } } },
    })
    renderApp('/jobs/weekly-report')
    const d = await dialog()
    expect(await within(d).findByText("Sums up yesterday's pull requests.")).toBeTruthy()
    expect(within(d).queryByRole('textbox')).toBeNull()
    expect(within(d).queryByText('morning-pr-summary')).toBeNull()
    expect(within(d).queryByRole('button', { name: 'Change' })).toBeNull()
    expect(publishButton(d).disabled).toBe(false)
    await userEvent.click(within(d).getByRole('button', { name: "6 files from the job's folder" }))
    expect(within(d).getByText('samples/chat/pr-summary')).toBeTruthy()
    expect(within(d).getAllByText('written from the job')).toHaveLength(4)
    await userEvent.click(within(d).getByRole('button', { name: /workflow\.yaml/ }))
    expect(within(d).getByText(/cron: 0 8 \* \* 1-5/)).toBeTruthy()
    expect(d.querySelector('details, summary')).toBeNull()
    expect(d.textContent).not.toMatch(/Tapas/)
    await userEvent.click(publishButton(d))
    expect(await screen.findByText('Published as version 1.')).toBeTruthy()
    expect(sent(api)).toEqual({ description: "Sums up yesterday's pull requests.", plan: 'plan-2', folder: 'samples/chat/pr-summary' })
  })

  it('when no script is found, offers the folder picker next to Publish and publishes the folder chosen', async () => {
    const api = open({
      'GET /api/jobs/weekly-report/publish-preview': [
        { status: 422, body: { title: 'No script of this job was found in a folder of your home. Choose the folder to publish.' } },
        { body: commandPreview },
      ],
      'GET /api/files': { body: { path: '', entries: [{ name: 'samples', kind: 'folder', size: 0, modified: '2026-10-30T10:00:00Z' }], count: 1, truncated: false, stale: false, ageSeconds: 0 } },
    })
    renderApp('/jobs/weekly-report')
    const d = await dialog()
    expect(await within(d).findByText(/No script of this job was found/)).toBeTruthy()
    expect(publishButton(d).disabled).toBe(true)
    await userEvent.click(within(d).getByRole('button', { name: 'Choose a folder' }))
    const picker = await screen.findByRole('dialog', { name: 'Choose a folder' })
    await userEvent.click(await within(picker).findByRole('treeitem', { name: /samples/ }))
    await userEvent.click(within(picker).getByRole('button', { name: /^Choose/ }))
    const back = await screen.findByRole('alertdialog', { name: `Publish ${weeklyDetail.displayName}?` })
    await waitFor(() => expect(publishButton(back).disabled).toBe(false))
    expect(api.calls.filter((c) => c.path.startsWith('/api/jobs/weekly-report/publish-preview')).map((c) => c.path)).toEqual([
      '/api/jobs/weekly-report/publish-preview',
      '/api/jobs/weekly-report/publish-preview?folder=samples',
    ])
  })

  it('refuses to publish a value of the owner\'s secrets, saying which file and secret, and warns of words that look like credentials', async () => {
    open({
      'GET /api/jobs/weekly-report/publish-preview': {
        body: { ...commandPreview, secrets: [{ path: 'pixi.toml', secret: 'GITHUB_TOKEN' }], warnings: [{ path: 'pixi.toml', line: 9, kind: 'password=' }] },
      },
    })
    renderApp('/jobs/weekly-report')
    const d = await dialog()
    expect(await within(d).findByText(/pixi\.toml holds the value of your secret GITHUB_TOKEN/)).toBeTruthy()
    expect(publishButton(d).disabled).toBe(true)
    const warned = within(d).getByRole('list', { name: 'Looks like a credential' })
    expect(warned.textContent).toContain('pixi.toml, line 9: password=')
  })

  it('publishes with words that only look like credentials, after showing them', async () => {
    open({ 'GET /api/jobs/weekly-report/publish-preview': { body: { ...commandPreview, warnings: [{ path: 'pixi.toml', line: 9, kind: 'GitHub token (ghp_...)' }], secretsUnchecked: true } } })
    renderApp('/jobs/weekly-report')
    const d = await dialog()
    expect((await within(d).findByRole('list', { name: 'Looks like a credential' })).textContent).toContain('GitHub token (ghp_...)')
    expect(within(d).getByText(/Not every one of your secrets could be checked/)).toBeTruthy()
    expect(publishButton(d).disabled).toBe(false)
  })

  it('counts the seconds while it reads a slow folder, then shows why it stopped', async () => {
    let release = () => {}
    const held = new Promise<void>((r) => (release = r))
    open({
      'GET /api/jobs/weekly-report/publish-preview': {
        status: 422,
        body: { title: 'Reading the folder took longer than 20 seconds, so it was stopped.' },
        hold: held,
      },
    })
    // The count's clock is the test's: a second passes when the test says
    // so, however busy the machine is (the requests keep real timers).
    vi.useFakeTimers({ toFake: ['setInterval', 'clearInterval', 'Date'] })
    try {
      renderApp('/jobs/weekly-report')
      const d = await dialog()
      expect(within(d).queryByText(/Reading the folder \(/)).toBeNull()
      await act(() => vi.advanceTimersByTimeAsync(1000))
      expect(await within(d).findByText('Reading the folder (1 s)')).toBeTruthy()
      await act(() => vi.advanceTimersByTimeAsync(1000))
      expect(await within(d).findByText('Reading the folder (2 s)')).toBeTruthy()
      release()
      expect(await within(d).findByText(/took longer than 20 seconds/)).toBeTruthy()
      expect(within(d).getByRole('button', { name: 'Choose a folder' })).toBeTruthy()
    } finally {
      vi.useRealTimers()
    }
  })

  it('is not offered while sharing is off', async () => {
    open({ 'GET /api/workflows': { status: 404, body: { title: 'off' } } })
    renderApp('/jobs/weekly-report')
    expect(await screen.findByRole('heading', { name: weeklyDetail.displayName })).toBeTruthy()
    await waitFor(() => expect(screen.queryByRole('button', { name: 'Publish' })).toBeNull())
  })
})
