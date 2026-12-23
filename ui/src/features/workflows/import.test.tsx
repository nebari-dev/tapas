import { screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, describe, expect, it, vi } from 'vitest'
import type { ImportPreview } from '../../api'
import { location, mockApi, renderApp, type Reply } from '../../test/api'
import { me } from '../../test/fixtures'
import { workflow } from './fixtures'

afterEach(() => vi.unstubAllGlobals())

const commit = 'a'.repeat(40)
const repo = 'https://github.com/example/flows'

const preview: ImportPreview = {
  name: 'talks',
  description: "Lists this week's talks.",
  source: { kind: 'git', url: repo, path: 'workflows/talks', revision: commit },
  skill: '---\nname: talks\n---\n',
  workflow: { task: 'run', triggers: [{ kind: 'schedule' }], inputs: [], triggerInputs: [], model: false, access: { calls: [], rules: [], examples: [], askPeople: false } },
  specWritten: false,
  tasks: ['run'],
  taskNeeded: false,
  plan: 'plan-1',
  files: [
    { path: 'SKILL.md', size: 20, digest: 'sha256:1', text: '---\nname: talks\n---\n' },
    { path: 'run.py', size: 15, digest: 'sha256:2', text: "print('talks')" },
  ],
  latest: 0,
}

const imported = {
  workflow: { ...workflow, id: 'w-9', name: 'talks', latest: 1 },
  version: { version: 1, repository: 'registry.example.com/flows/alice.talks', digest: 'sha256:9', tag: 'sha-0', ref: 'x', changes: '', publishedAt: '2026-12-01T00:00:00Z' },
}

function base(extra: Record<string, Reply | Reply[] | ((c: { body: unknown }) => Reply)> = {}) {
  return mockApi({
    'GET /api/me': { body: me },
    'GET /api/workflows': { body: { items: [workflow] } },
    'GET /api/connectors': { body: { items: [] } },
    'POST /api/workflows/import-preview': { body: preview },
    ...extra,
  })
}

describe('Importing a workflow', () => {
  it('asks where from on Shared workflows, then opens the review', async () => {
    base()
    renderApp('/workflows/shared')
    await userEvent.click(await screen.findByRole('button', { name: 'Import' }))
    const dialog = await screen.findByRole('alertdialog', { name: 'Import a workflow?' })
    const review = within(dialog).getByRole('button', { name: 'Review' })
    expect((review as HTMLButtonElement).disabled).toBe(true)
    await userEvent.type(within(dialog).getByLabelText('Repository'), repo)
    await userEvent.type(within(dialog).getByLabelText('Folder'), 'workflows/talks')
    await userEvent.click(review)
    expect(location()).toBe(`/workflows/import?git=${encodeURIComponent(repo)}&path=workflows%2Ftalks`)
  })

  it('takes a registry reference instead', async () => {
    base()
    renderApp('/workflows/shared')
    await userEvent.click(await screen.findByRole('button', { name: 'Import' }))
    const dialog = await screen.findByRole('alertdialog', { name: 'Import a workflow?' })
    await userEvent.click(within(dialog).getByRole('radio', { name: 'Registry' }))
    await userEvent.type(within(dialog).getByLabelText('Reference'), 'registry.example.com/flows/talks@sha256:abc')
    await userEvent.click(within(dialog).getByRole('button', { name: 'Review' }))
    expect(location()).toBe(`/workflows/import?oci=${encodeURIComponent('registry.example.com/flows/talks@sha256:abc')}`)
  })

  it('shows every file and the commit it is pinned to, then imports exactly that', async () => {
    const api = base({ 'POST /api/workflows/import': { status: 201, body: imported }, 'GET /api/workflows/w-9': { body: { ...imported.workflow, versions: [imported.version] } } })
    renderApp(`/workflows/import?git=${encodeURIComponent(repo)}&path=workflows%2Ftalks`)
    expect(await screen.findByRole('heading', { name: 'Import talks' })).toBeTruthy()
    expect(screen.getByText(commit)).toBeTruthy()
    const files = screen.getByRole('region', { name: 'Files' })
    await userEvent.click(within(files).getByRole('button', { name: 'run.py' }))
    expect(within(files).getByText("print('talks')")).toBeTruthy()
    await userEvent.click(screen.getByRole('button', { name: 'Import' }))
    await waitFor(() => expect(location()).toBe('/workflows/shared/w-9?version=1'))
    const sent = api.calls.find((c) => c.path === '/api/workflows/import')?.body
    expect(sent).toEqual({ git: { url: repo, ref: commit, path: 'workflows/talks' }, plan: 'plan-1' })
  })

  it('lists the tasks to pick from when the folder names none', async () => {
    const needed = { ...preview, workflow: undefined, plan: undefined, tasks: ['run', 'weekly'], taskNeeded: true }
    const picked = { ...preview, specWritten: true, workflow: { ...preview.workflow!, task: 'weekly' }, tasks: ['run', 'weekly'], plan: 'plan-2' }
    const api = base({ 'POST /api/workflows/import-preview': (c) => ({ body: (c.body as { task?: string }).task === 'weekly' ? picked : needed }) })
    renderApp(`/workflows/import?git=${encodeURIComponent(repo)}&path=workflows%2Ftalks`)
    const task = await screen.findByRole('region', { name: 'What a run starts' })
    expect((screen.getByRole('button', { name: 'Import' }) as HTMLButtonElement).disabled).toBe(true)
    await userEvent.click(within(task).getByRole('radio', { name: 'weekly' }))
    await waitFor(() => expect((screen.getByRole('button', { name: 'Import' }) as HTMLButtonElement).disabled).toBe(false))
    expect(api.calls.filter((c) => c.path === '/api/workflows/import-preview').at(-1)?.body).toEqual({ git: { url: repo, path: 'workflows/talks' }, task: 'weekly' })
  })

  it('says why a source cannot be read, with a way back', async () => {
    base({ 'POST /api/workflows/import-preview': { status: 422, body: { title: 'Pin the bundle to its digest.' } } })
    renderApp(`/workflows/import?oci=${encodeURIComponent('registry.example.com/flows/talks:latest')}`)
    expect(await screen.findByText('Pin the bundle to its digest.')).toBeTruthy()
    expect(screen.getByRole('link', { name: 'Back to Shared workflows' })).toBeTruthy()
  })
})
