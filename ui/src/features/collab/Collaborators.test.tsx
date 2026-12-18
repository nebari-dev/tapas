import { screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { mockApi, renderApp } from '../../test/api'
import { allReady, bob, me, ws } from '../../test/fixtures'
import { sharedHow } from '../apps/SharedCard'

afterEach(() => vi.unstubAllGlobals())

const site = ws('site', 'Site', 'Running', allReady(), {
  source: { url: 'https://github.com/example-org/site', ref: 'main', path: '', commit: '', hasToken: true, tokenSecret: 'GH', webURL: '', previewsAvailable: true, webhookConfigured: false },
})

const collab = (over: object = {}) => ({
  enabled: true,
  collaborators: [],
  collaboratorsMayMerge: false,
  canManage: true,
  canAdd: true,
  canMerge: true,
  noHome: 'While an app has collaborators it runs without your home folder and shared folders: their code never sees your files.',
  mergeRisk: 'Merged code runs as this app, with its secrets.',
  ...over,
})

const change = (over: object = {}) => ({
  id: 'c-1',
  author: { id: bob.id, displayName: 'Bob' },
  branch: 'bob/dark',
  title: 'Dark mode',
  body: '',
  state: 'Open',
  pullNumber: 7,
  pullURL: 'https://github.com/example-org/site/pull/7',
  headSha: 'abc1234def',
  preview: { name: 'site--pr-7', owner: bob.id, url: 'https://site--pr-7.apps.example.com/' },
  createdAt: '2026-12-18T10:00:00Z',
  updatedAt: '2026-12-18T10:00:00Z',
  ...over,
})

const changes = (...items: object[]) => ({ body: { repository: { url: 'https://github.com/example-org/site', ref: 'main', path: '', file: 'app.py' }, items } })

function openOwner(view: object, list = changes(), extra: Record<string, object> = {}) {
  const api = mockApi({
    'GET /api/me': { body: me },
    'GET /api/workspaces/site': { body: site },
    'GET /api/workspaces/site/collaborators': { body: view },
    'GET /api/workspaces/site/changes': list,
    ...extra,
  })
  renderApp('/apps/site')
  return api
}

async function openTab() {
  await userEvent.click(await screen.findByRole('tab', { name: 'Collaborators' }))
}

describe('Collaborators tab', () => {
  it('is offered only for an app that runs from a repository', async () => {
    mockApi({ 'GET /api/me': { body: me }, 'GET /api/workspaces/site': { body: { ...site, source: undefined } } })
    renderApp('/apps/site')
    await screen.findByRole('tab', { name: 'Sharing' })
    expect(screen.queryByRole('tab', { name: 'Collaborators' })).toBeNull()
  })

  it('adds a collaborator picked from the directory', async () => {
    const api = openOwner(collab(), changes(), {
      'GET /api/directory': { body: { people: [{ id: bob.id, displayName: 'Bob', email: bob.email }], groups: [] } },
      'PUT /api/workspaces/site/collaborators': { body: collab({ collaborators: [bob] }) },
    })
    await openTab()
    await userEvent.type(await screen.findByRole('combobox', { name: 'Add people or groups' }), 'bo')
    await userEvent.click(await screen.findByRole('option', { name: /Bob/ }))
    await waitFor(() => expect(api.calls.some((c) => c.method === 'PUT')).toBe(true))
    expect(api.calls.find((c) => c.method === 'PUT')?.body).toEqual({ users: [bob.id], collaboratorsMayMerge: false })
    expect(await screen.findByText('bob@example.com')).toBeTruthy()
  })

  it('says why an app cannot have collaborators, and offers no picker', async () => {
    openOwner(collab({ refusal: 'An app with collaborators has no API access: their code would call the API as you. Set API access to None first.' }))
    await openTab()
    expect(await screen.findByText(/Set API access to None first/)).toBeTruthy()
    expect(screen.queryByRole('combobox', { name: 'Add people or groups' })).toBeNull()
  })

  it('asks before letting collaborators merge, saying what that hands them', async () => {
    const api = openOwner(collab({ collaborators: [bob] }), changes(), {
      'PUT /api/workspaces/site/collaborators': { body: collab({ collaborators: [bob], collaboratorsMayMerge: true }) },
    })
    await openTab()
    await userEvent.click(await screen.findByRole('switch', { name: 'Collaborators may merge' }))
    const dialog = await screen.findByRole('alertdialog')
    expect(within(dialog).getByText(/with its secrets/)).toBeTruthy()
    await userEvent.click(within(dialog).getByRole('button', { name: 'Let them merge' }))
    await waitFor(() => expect(api.calls.find((c) => c.method === 'PUT')?.body).toEqual({ users: [bob.id], collaboratorsMayMerge: true }))
  })
})

describe('Changes', () => {
  it('lists each change with who proposed it, its pull request and its preview', async () => {
    openOwner(collab({ collaborators: [bob] }), changes(change()))
    await openTab()
    const row = (await screen.findByText('Dark mode')).closest('li')!
    expect(within(row).getByText(/Bob/)).toBeTruthy()
    expect(within(row).getByRole('link', { name: /#7/ }).getAttribute('href')).toBe('https://github.com/example-org/site/pull/7')
    expect(within(row).getByRole('link', { name: /Open the preview/ }).getAttribute('href')).toBe('https://site--pr-7.apps.example.com/')
  })

  it('merges at the head shown, after asking', async () => {
    const api = openOwner(collab({ collaborators: [bob] }), changes(change()), {
      'POST /api/workspaces/site/changes/c-1/merge': { status: 202, body: change({ state: 'Merging' }) },
    })
    await openTab()
    await userEvent.click(await screen.findByRole('button', { name: 'Merge Dark mode' }))
    await userEvent.click(within(await screen.findByRole('alertdialog')).getByRole('button', { name: 'Merge' }))
    await waitFor(() => expect(api.calls.find((c) => c.method === 'POST')?.body).toEqual({ head: 'abc1234def' }))
  })

  it('shows why a merge was refused, and offers no merge to whoever may not merge', async () => {
    openOwner(collab({ collaborators: [bob], canMerge: false }), changes(change({ state: 'Conflict', message: 'Pull Request is not mergeable' })))
    await openTab()
    expect(await screen.findByText('Pull Request is not mergeable')).toBeTruthy()
    expect(screen.queryByRole('button', { name: 'Merge Dark mode' })).toBeNull()
  })
})

describe('An app you collaborate on', () => {
  it('is listed as such and opens its changes', async () => {
    expect(sharedHow('collaborator')).toBe('You collaborate on it')
    mockApi({
      'GET /api/me': { body: me },
      'GET /api/workspaces/site/collaborators': { body: collab({ collaborators: [bob], canManage: false, canAdd: false, canMerge: false }) },
      'GET /api/workspaces/site/changes': changes(change()),
    })
    renderApp('/collab/alice-aaaaaaaa/site')
    expect(await screen.findByText('Dark mode')).toBeTruthy()
    expect(screen.queryByRole('combobox', { name: 'Add people or groups' })).toBeNull()
    expect(screen.queryByRole('switch', { name: 'Collaborators may merge' })).toBeNull()
  })
})
