import { screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { mockApi, renderApp } from '../../test/api'
import { allReady, bob, me, ws } from '../../test/fixtures'
import { sharedHow } from '../apps/SharedCard'

afterEach(() => vi.unstubAllGlobals())

const kept = { managed: true, url: '', ref: '', path: '', commit: '', hasToken: true, tokenSecret: '', webURL: '', previewsAvailable: false, webhookConfigured: false }
const report = ws('report', 'Report', 'Running', allReady(), { file: 'app.py', source: kept })
const homeReport = ws('report', 'Report', 'Running', allReady(), { file: 'agents/report/app.py' })

const sharing = {
  access: 'Private',
  maxAccess: 'Public',
  users: [],
  groups: [],
  link: 'https://report.apps.example.com/',
  levels: [
    { value: 'Restricted', label: 'Only people added' },
    { value: 'SignedIn', label: 'Anyone signed in' },
    { value: 'Public', label: 'Anyone with the link' },
  ],
}

const editors = (over: object = {}) => ({
  enabled: true,
  editors: [],
  editorsCanPublish: false,
  canManage: true,
  canAdd: true,
  canPublish: true,
  noHome: 'While others can edit an app, it runs without your home folder and shared folders.',
  publishRisk: 'A published change runs as this app, with its secrets.',
  ...over,
})

const draft = (over: object = {}) => ({
  name: 'priority',
  author: { id: bob.id, displayName: 'Bob' },
  title: 'Add a priority column',
  head: 'abc1234def',
  number: 3,
  updatedAt: '2026-12-18T10:00:00Z',
  preview: { name: 'report--draft-3', owner: bob.id, url: 'https://report--draft-3.apps.example.com/' },
  conflicts: [],
  ...over,
})

const drafts = (...items: object[]) => ({ body: { repository: { path: '/api/code/u-1/report.git', live: 'live', file: 'app.py' }, items } })

const versions = {
  body: {
    items: [
      { id: 'v2', commit: 'c2', kind: 'publish', by: { id: 'u-1', displayName: 'Alice' }, author: { id: bob.id, displayName: 'Bob' }, draft: 'priority', title: 'Add a priority column', at: '2026-12-18T11:00:00Z', current: true },
      { id: 'v1', commit: 'c1', kind: 'import', by: { id: 'u-1', displayName: 'Alice' }, title: 'First version', at: '2026-12-18T09:00:00Z', current: false },
    ],
  },
}

function open(app: object, extra: Record<string, object> = {}) {
  const api = mockApi({
    'GET /api/me': { body: me },
    'GET /api/workspaces/report': { body: app },
    'GET /api/workspaces/report/sharing': { body: sharing },
    'GET /api/workspaces/report/editors': { body: editors() },
    'GET /api/workspaces/report/drafts': drafts(draft()),
    'GET /api/workspaces/report/versions': versions,
    ...extra,
  })
  renderApp('/apps/report')
  return api
}

const tab = async (name: string) => userEvent.click(await screen.findByRole('tab', { name }))

/** The words a person sees never name Git's machinery. */
function expectNoGitWords() {
  const text = document.body.textContent ?? ''
  for (const word of [/\bbranch/i, /\bcommit/i, /\bmerge/i, /pull request/i, /\brepository\b/i, /\bconflict/i]) {
    expect(text).not.toMatch(word)
  }
}

describe('What a kept app runs, on its Overview', () => {
  it('shows the live version and leads to its history, with no repository, token or Redeploy', async () => {
    open({ ...report, redeployable: true })
    const card = (await screen.findByText('Live version')).closest('.card') as HTMLElement
    expect(await within(card).findByText('Add a priority column')).toBeTruthy()
    expect(within(card).getByText(/Bob's draft, published by Alice/)).toBeTruthy()
    for (const gone of [/Repository/, /Branch or tag/, /token/i, /Redeploy/, /commit/i]) expect(card.textContent).not.toMatch(gone)
    expect(screen.queryByRole('button', { name: 'Redeploy' })).toBeNull()
    await userEvent.click(within(card).getByRole('link', { name: 'See the history' }))
    expect((await screen.findByRole('tab', { name: 'History' })).getAttribute('aria-selected')).toBe('true')
    expect(await screen.findByRole('button', { name: 'Restore this version: First version' })).toBeTruthy()
  })
})

describe('Can edit, in the Sharing tab', () => {
  it('offers to keep a home-folder app in the platform before anyone can edit it', async () => {
    const api = open(homeReport, {
      'GET /api/workspaces/report/editors': { body: editors({ refusal: 'To share this app for editing, its files must first move into the platform.' }) },
      'POST /api/workspaces/report/editing': { body: report },
    })
    await tab('Sharing')
    await userEvent.click(await screen.findByRole('button', { name: 'Keep the files in PowerShift' }))
    await userEvent.click(within(await screen.findByRole('alertdialog')).getByRole('button', { name: 'Keep them in PowerShift' }))
    await waitFor(() => expect(api.calls.some((c) => c.method === 'POST' && c.path.startsWith('/api/workspaces/report/editing'))).toBe(true))
    expectNoGitWords()
  })

  it('adds someone who can edit, picked from the directory', async () => {
    const api = open(report, {
      'GET /api/directory': { body: { people: [{ id: bob.id, displayName: 'Bob', email: bob.email }], groups: [] } },
      'PUT /api/workspaces/report/editors': { body: editors({ editors: [bob] }) },
    })
    await tab('Sharing')
    const card = (await screen.findByRole('heading', { name: 'Who can edit' })).closest('section, div.card') as HTMLElement
    await userEvent.type(within(card).getByRole('combobox', { name: 'Add people or groups' }), 'bo')
    await userEvent.click(await screen.findByRole('option', { name: /Bob/ }))
    await waitFor(() => expect(api.calls.find((c) => c.method === 'PUT')?.body).toEqual({ users: [bob.id], editorsCanPublish: false }))
    expect(await within(card).findByText('Can edit')).toBeTruthy()
  })

  it('says who can turn on publishing when the switch is not the viewer\'s to turn', async () => {
    open(report, { 'GET /api/workspaces/report/editors': { body: editors({ editors: [bob], canAdd: false, canPublish: false }) } })
    await tab('Sharing')
    const sw = await screen.findByRole('switch', { name: 'Editors can publish' })
    expect(sw).toHaveProperty('disabled', true)
    expect(screen.getByText('Only the owner can let editors publish.')).toBeTruthy()
  })

  it('asks before letting editors publish, saying what that hands them', async () => {
    const api = open(report, {
      'GET /api/workspaces/report/editors': { body: editors({ editors: [bob] }) },
      'PUT /api/workspaces/report/editors': { body: editors({ editors: [bob], editorsCanPublish: true }) },
    })
    await tab('Sharing')
    await userEvent.click(await screen.findByRole('switch', { name: 'Editors can publish' }))
    const dialog = await screen.findByRole('alertdialog')
    expect(within(dialog).getByText(/with its secrets/)).toBeTruthy()
    await userEvent.click(within(dialog).getByRole('button', { name: 'Let them publish' }))
    await waitFor(() => expect(api.calls.find((c) => c.method === 'PUT')?.body).toEqual({ users: [bob.id], editorsCanPublish: true }))
  })
})

describe('Drafts', () => {
  it('lists each draft by whose it is, with its preview link', async () => {
    open(report)
    await tab('Drafts')
    const row = (await screen.findByText("Bob's draft: Add a priority column")).closest('li') as HTMLElement
    expect(within(row).getByRole('link', { name: /Open the preview/ }).getAttribute('href')).toBe('https://report--draft-3.apps.example.com/')
    expectNoGitWords()
  })

  it('publishes the draft as it was shown, after asking', async () => {
    const api = open(report, { 'POST /api/workspaces/report/drafts/bob-bbbbbbbb/priority/publish': { body: { state: 'published' } } })
    await tab('Drafts')
    await userEvent.click(await screen.findByRole('button', { name: "Publish Bob's draft: Add a priority column" }))
    await userEvent.click(within(await screen.findByRole('alertdialog')).getByRole('button', { name: 'Publish' }))
    await waitFor(() => expect(api.calls.find((c) => c.method === 'POST')?.body).toEqual({ head: 'abc1234def' }))
  })

  it("says an editor's Publish went to the owner", async () => {
    open(report, { 'POST /api/workspaces/report/drafts/bob-bbbbbbbb/priority/publish': { status: 202, body: { state: 'awaiting-approval' } } })
    await tab('Drafts')
    await userEvent.click(await screen.findByRole('button', { name: "Publish Bob's draft: Add a priority column" }))
    await userEvent.click(within(await screen.findByRole('alertdialog')).getByRole('button', { name: 'Publish' }))
    expect(await screen.findByText(/sent to the owner/i)).toBeTruthy()
  })

  it('explains in plain words a draft that needs bringing up to date, and offers no Publish', async () => {
    open(report, { 'GET /api/workspaces/report/drafts': drafts(draft({ conflicts: ['app.py'] })) })
    await tab('Drafts')
    expect(await screen.findByText(/both changed app\.py/)).toBeTruthy()
    expect(screen.queryByRole('button', { name: /^Publish / })).toBeNull()
    expectNoGitWords()
  })
})

describe('History', () => {
  it('reads like a document, and brings an earlier version back', async () => {
    const api = open(report, { 'POST /api/workspaces/report/versions/v1/restore': { body: versions.body.items[1] } })
    await tab('History')
    expect(await screen.findByText('Add a priority column')).toBeTruthy()
    expect(screen.getByText(/Bob's draft, published by Alice/)).toBeTruthy()
    await userEvent.click(screen.getByRole('button', { name: 'Restore this version: First version' }))
    await userEvent.click(within(await screen.findByRole('alertdialog')).getByRole('button', { name: 'Restore' }))
    await waitFor(() => expect(api.calls.some((c) => c.method === 'POST' && c.path.startsWith('/api/workspaces/report/versions/v1/restore'))).toBe(true))
    expectNoGitWords()
  })
})

describe('An app you can edit', () => {
  const asBob = (extra: Record<string, object> = {}) => {
    mockApi({
      'GET /api/me': { body: { ...me, id: bob.id, username: 'bob', displayName: 'Bob' } },
      'GET /api/chat/status': { body: { enabled: true } },
      'GET /api/shared': {
        body: { items: [{ name: 'report', displayName: 'Report', owner: { id: 'alice-aaaaaaaa', displayName: 'Alice' }, via: 'editor', kind: 'streamlit', phase: 'Running', template: 'streamlit', url: '' }] },
      },
      'GET /api/workspaces/report/editors': { body: editors({ editors: [bob], canManage: false, canAdd: false, canPublish: false }) },
      'GET /api/workspaces/report/drafts': drafts(draft({ conflicts: ['app.py'] })),
      'GET /api/workspaces/report/versions': versions,
      ...extra,
    })
    renderApp('/editing/alice-aaaaaaaa/report')
  }

  it("names the app by its display name", async () => {
    asBob()
    expect(await screen.findByRole('heading', { name: 'Drafts of Report' })).toBeTruthy()
    expect(within(screen.getByRole('navigation', { name: 'Breadcrumbs' })).getByText(/Report/)).toBeTruthy()
  })

  it("tells the author of a draft that needs bringing up to date, and starts it in their chat", async () => {
    asBob()
    expect(await screen.findByText(/You and the live app both changed app\.py/)).toBeTruthy()
    expect(screen.queryByText(/Ask Bob/)).toBeNull()
    const go = screen.getByRole('link', { name: 'Bring it up to date' })
    const prompt = new URL(go.getAttribute('href') ?? '', 'https://x.example.com').searchParams.get('prompt') ?? ''
    expect(new URL(go.getAttribute('href') ?? '', 'https://x.example.com').pathname).toBe('/chat')
    expect(prompt).toMatch(/Add a priority column/)
    expect(prompt).toMatch(/Report/)
    expect(prompt).toMatch(/app\.py/)
  })

  it('is listed as such and opens its drafts and history', async () => {
    expect(sharedHow('editor')).toBe('You can edit it')
    mockApi({
      'GET /api/me': { body: me },
      'GET /api/workspaces/report/editors': { body: editors({ editors: [bob], canManage: false, canAdd: false, canPublish: false }) },
      'GET /api/workspaces/report/drafts': drafts(draft()),
      'GET /api/workspaces/report/versions': versions,
    })
    renderApp('/editing/alice-aaaaaaaa/report')
    expect(await screen.findByText("Bob's draft: Add a priority column")).toBeTruthy()
    expect(screen.getByText('Add a priority column', { selector: 'li *' })).toBeTruthy()
    expect(screen.queryByRole('button', { name: /^Restore/ })).toBeNull()
  })
})
