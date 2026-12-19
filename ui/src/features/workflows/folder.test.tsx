import { screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { mockApi, renderApp, type Reply } from '../../test/api'
import { engines, me } from '../../test/fixtures'
import { textFiles, versions, workflow } from './fixtures'

afterEach(() => vi.unstubAllGlobals())

const preview = { name: 'sales-digest', description: 'Sums sales by region.', tag: 'sha-0123456789ab', plan: 'plan-1', files: textFiles.map(({ path, size, digest }) => ({ path, size, digest })), left: ['.git/config'], latest: 0 }

function open(extra: Record<string, Reply | Reply[]> = {}) {
  const api = mockApi({
    'GET /api/me': { body: me },
    'GET /api/engines': { body: { items: engines } },
    'GET /api/jobs': { body: { items: [] } },
    'GET /api/workflows': { body: { items: [workflow] } },
    'POST /api/workflows/publish-preview': { body: preview },
    ...extra,
  })
  renderApp('/workflows/shared')
  return api
}

async function dialog() {
  await userEvent.click(await screen.findByRole('button', { name: 'Publish a folder' }))
  return screen.findByRole('alertdialog', { name: 'Publish a folder?' })
}

// The folder is read as it is typed: there is no button to read it.
async function read(d: HTMLElement, folder: string) {
  await userEvent.type(within(d).getByLabelText('Folder'), folder)
}

describe('Publishing a folder that is not a job', () => {
  it('shows what goes out of the folder, then publishes it with what it does and the plan of what it showed', async () => {
    const api = open({
      'POST /api/workflows/publish': { status: 201, body: { workflow: { ...workflow, name: 'sales-digest', latest: 3 }, version: { ...versions[0], version: 3 } } },
    })
    const d = await dialog()
    const publish = within(d).getByRole('button', { name: 'Publish' }) as HTMLButtonElement
    expect(publish.disabled).toBe(true)
    await read(d, 'flows/sales')
    expect(await within(d).findByText('Sums sales by region.')).toBeTruthy()
    expect(within(d).queryByRole('textbox', { name: 'What it does' })).toBeNull()
    await userEvent.click(within(d).getByRole('button', { name: `${textFiles.length} files from this folder` }))
    expect(within(within(d).getByRole('list', { name: 'Files that go out' })).getAllByRole('listitem')).toHaveLength(textFiles.length)
    expect(within(d).getByRole('list', { name: 'Left out' }).textContent).toContain('.git/config')
    expect(api.calls.find((c) => c.path === '/api/workflows/publish-preview')?.body).toEqual({ folder: 'flows/sales' })
    await userEvent.click(publish)
    expect(await screen.findByText('Published sales-digest as version 3.')).toBeTruthy()
    expect(api.calls.find((c) => c.method === 'POST' && c.path === '/api/workflows/publish')?.body).toEqual({ folder: 'flows/sales', description: 'Sums sales by region.', plan: 'plan-1' })
  })

  it('reads the folder again, by itself, once it is changed', async () => {
    const api = open()
    const d = await dialog()
    await read(d, 'flows/sales')
    await within(d).findByText('Sums sales by region.')
    const publish = within(d).getByRole('button', { name: 'Publish' }) as HTMLButtonElement
    expect(publish.disabled).toBe(false)
    await userEvent.type(within(d).getByLabelText('Folder'), '-old')
    expect(publish.disabled).toBe(true)
    expect(within(d).queryByText('Sums sales by region.')).toBeNull()
    expect(within(d).queryByRole('button', { name: 'Read the folder' })).toBeNull()
    await waitFor(() => expect(publish.disabled).toBe(false))
    expect(api.calls.filter((c) => c.path === '/api/workflows/publish-preview').map((c) => c.body)).toEqual([{ folder: 'flows/sales' }, { folder: 'flows/sales-old' }])
  })

  it('will not publish a folder holding files that look like credentials', async () => {
    const api = open({ 'POST /api/workflows/publish-preview': { status: 422, body: { title: '.env usually holds credentials' } } })
    const d = await dialog()
    await read(d, 'flows/sales')
    expect(await within(d).findByText('.env usually holds credentials')).toBeTruthy()
    expect((within(d).getByRole('button', { name: 'Publish' }) as HTMLButtonElement).disabled).toBe(true)
    expect(api.count('POST', '/api/workflows/publish')).toBe(0)
  })

  it('shows the server\'s words when the folder cannot be read or published', async () => {
    open({
      'POST /api/workflows/publish-preview': [{ status: 422, body: { title: 'flows/nope has no SKILL.md.' } }, { body: preview }],
      'POST /api/workflows/publish': { status: 409, body: { title: 'Nothing changed since version 2.' } },
    })
    const d = await dialog()
    await read(d, 'flows/nope')
    expect(await within(d).findByText('flows/nope has no SKILL.md.')).toBeTruthy()
    await userEvent.clear(within(d).getByLabelText('Folder'))
    await read(d, 'flows/sales')
    await within(d).findByText('Sums sales by region.')
    await userEvent.click(within(d).getByRole('button', { name: 'Publish' }))
    expect(await within(d).findByText('Nothing changed since version 2.')).toBeTruthy()
  })

  it('comes back to the publish dialog, folder kept, when the folder picker is closed', async () => {
    open()
    const d = await dialog()
    await userEvent.type(within(d).getByLabelText('Folder'), 'flows/sales')
    await userEvent.click(within(d).getByRole('button', { name: 'Choose' }))
    expect(await screen.findByRole('dialog', { name: 'Choose a folder' })).toBeTruthy()
    await userEvent.keyboard('{Escape}')
    const back = await screen.findByRole('alertdialog', { name: 'Publish a folder?' })
    expect((within(back).getByLabelText('Folder') as HTMLInputElement).value).toBe('flows/sales')
  })

  it('is not offered while sharing is off', async () => {
    open({ 'GET /api/workflows': { status: 404, body: { title: 'off' } } })
    expect(await screen.findByText('Sharing workflows is not turned on on this install.')).toBeTruthy()
    expect(screen.queryByRole('button', { name: 'Publish a folder' })).toBeNull()
  })
})
