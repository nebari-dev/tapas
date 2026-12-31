import { screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { location, mockApi, renderApp, type Reply } from '../../test/api'

afterEach(() => vi.unstubAllGlobals())

const ME = { body: { id: 'alice-1', name: 'alice', displayName: 'Alice', roles: [], groups: [] } }

function listing(path: string, entries: { name: string; kind: 'file' | 'folder'; size?: number }[]): Reply {
  const full = entries.map((e) => ({ size: 0, modified: '2026-10-30T10:00:00Z', ...e }))
  return { body: { path, entries: full, count: full.length, truncated: false, stale: false, ageSeconds: 0 } }
}

describe('the file browser', () => {
  it('lists the home folder and opens folders and files', async () => {
    mockApi({
      'GET /api/me': ME,
      'GET /api/files': (c) =>
        c.path.includes('path=notes')
          ? listing('notes', [{ name: 'a.py', kind: 'file', size: 2048 }])
          : listing('', [
              { name: 'notes', kind: 'folder' },
              { name: '.bashrc', kind: 'file' },
              { name: 'README.md', kind: 'file', size: 12 },
            ]),
    })
    renderApp('/files')
    expect(await screen.findByRole('treeitem', { name: 'README.md' })).toBeTruthy()
    expect(screen.queryByRole('treeitem', { name: '.bashrc' })).toBeNull()
    // A folder opens in place, and the address names it.
    await userEvent.click(screen.getByRole('treeitem', { name: 'notes' }))
    expect(location()).toBe('/files?path=notes')
    await userEvent.click(await screen.findByRole('treeitem', { name: 'a.py' }))
    // The file view loads on first visit; the route changes once it has.
    await waitFor(() => expect(location()).toBe('/files/view?path=notes%2Fa.py'))
  })

  it('has the bar of the other pages: where you are, the hidden-files switch, then the search', async () => {
    mockApi({ 'GET /api/me': ME, 'GET /api/files': listing('', [{ name: 'README.md', kind: 'file' }, { name: 'todo.txt', kind: 'file' }]) })
    renderApp('/files')
    await screen.findByRole('treeitem', { name: 'README.md' })
    const search = screen.getByRole('searchbox', { name: 'Search files' })
    const bar = search.closest('.page-bar')!
    const inOrder = [within(bar as HTMLElement).getByRole('navigation', { name: 'Breadcrumbs' }), screen.getByRole('switch', { name: 'Show hidden files and folders' }), search]
    for (const [i, el] of inOrder.slice(1).entries()) expect(inOrder[i].compareDocumentPosition(el) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
    await userEvent.type(search, 'todo')
    expect(screen.queryByRole('treeitem', { name: 'README.md' })).toBeNull()
    await userEvent.click(screen.getByRole('button', { name: 'Clear search' }))
    expect(screen.getByRole('treeitem', { name: 'README.md' })).toBeTruthy()
  })

  it('opens at the folder the address names', async () => {
    mockApi({
      'GET /api/me': ME,
      'GET /api/files': (c) =>
        c.path.includes('path=notes') ? listing('notes', [{ name: 'a.py', kind: 'file', size: 2048 }]) : listing('', [{ name: 'notes', kind: 'folder' }]),
    })
    renderApp('/files?path=notes')
    expect(await screen.findByRole('treeitem', { name: 'a.py' })).toBeTruthy()
    expect(screen.getByRole('treeitem', { name: 'notes' }).getAttribute('aria-expanded')).toBe('true')
  })

  it('creates an empty file and opens it', async () => {
    const api = mockApi({
      'GET /api/me': ME,
      'GET /api/files': (c) => (c.path.includes('path=notes') ? listing('notes', []) : listing('', [{ name: 'notes', kind: 'folder' }])),
      'PUT /api/files/raw': { status: 201, body: { path: 'notes/new.md', size: 0, modified: '2026-11-03T12:00:00Z', etag: '"0-1"' } },
      'GET /api/files/raw': { body: '', headers: { ETag: '"0-1"', 'Content-Length': '0' } },
    })
    renderApp('/files?path=notes')
    await userEvent.click(await screen.findByRole('button', { name: 'New file' }))
    await userEvent.type(screen.getByRole('textbox', { name: 'File name' }), 'new.md{Enter}')
    await waitFor(() => expect(location()).toBe('/files/view?path=notes%2Fnew.md'))
    const put = api.calls.find((c) => c.method === 'PUT')!
    expect(put.path).toBe('/api/files/raw?path=notes%2Fnew.md')
    expect(put.body).toBeUndefined()
  })

  it('refuses a file name with a slash', async () => {
    const api = mockApi({ 'GET /api/me': ME, 'GET /api/files': listing('', []) })
    renderApp('/files')
    await userEvent.click(await screen.findByRole('button', { name: 'New file' }))
    await userEvent.type(screen.getByRole('textbox', { name: 'File name' }), 'a/b.md{Enter}')
    expect(await screen.findByText(/without a slash/)).toBeTruthy()
    expect(api.count('PUT', '/api/files/raw')).toBe(0)
  })

  /** A home with a folder, a.txt and b.txt, whose files DELETE takes away. */
  function home(refuse?: Reply) {
    const names = ['a.txt', 'b.txt']
    return mockApi({
      'GET /api/me': ME,
      'GET /api/files': () => listing('', [{ name: 'notes', kind: 'folder' }, ...names.map((name) => ({ name, kind: 'file' as const }))]),
      'DELETE /api/files/raw': (c) => {
        if (refuse) return refuse
        names.splice(names.indexOf(new URL(c.path, 'http://x').searchParams.get('path')!), 1)
        return { status: 204 }
      },
    })
  }

  it('deletes a file from its row once confirmed, and stays on the page', async () => {
    const api = home()
    renderApp('/files')
    await userEvent.click(await screen.findByRole('button', { name: 'Delete a.txt' }))
    const ask = screen.getByRole('alertdialog', { name: 'Delete a.txt?' })
    expect(ask.textContent).toContain('This cannot be undone.')
    expect(api.count('DELETE', '/api/files/raw')).toBe(0)
    await userEvent.click(within(ask).getByRole('button', { name: 'Delete' }))
    await waitFor(() => expect(screen.queryByRole('treeitem', { name: 'a.txt' })).toBeNull())
    expect(api.calls.find((c) => c.method === 'DELETE')!.path).toBe('/api/files/raw?path=a.txt')
    expect(screen.queryByRole('alertdialog')).toBeNull()
    expect(screen.getByText('Deleted a.txt', { selector: '[role=status]' })).toBeTruthy()
    expect(location()).toBe('/files')
    // The keyboard goes on from the row that took its place.
    expect(document.activeElement).toBe(screen.getByRole('treeitem', { name: 'b.txt' }))
  })

  it('deletes nothing when cancelled, and gives the button the focus back', async () => {
    const api = home()
    renderApp('/files')
    const del = await screen.findByRole('button', { name: 'Delete a.txt' })
    await userEvent.click(del)
    await userEvent.click(screen.getByRole('button', { name: 'Cancel' }))
    expect(screen.queryByRole('alertdialog')).toBeNull()
    expect(api.count('DELETE', '/api/files/raw')).toBe(0)
    expect(document.activeElement).toBe(del)
  })

  it('says why a file could not be deleted, and keeps it', async () => {
    home({ status: 409, body: { status: 409, title: 'Your home folder is in use on another machine.' } })
    renderApp('/files')
    await userEvent.click(await screen.findByRole('button', { name: 'Delete a.txt' }))
    const ask = screen.getByRole('alertdialog')
    await userEvent.click(within(ask).getByRole('button', { name: 'Delete' }))
    expect(await within(ask).findByText(/in use on another machine/)).toBeTruthy()
    expect(screen.getByRole('treeitem', { name: 'a.txt' })).toBeTruthy()
  })

  /** projects/{old/{a.txt,.git},new} and the platform's folders, of which DELETE takes projects/old away. */
  function projects() {
    let old = true
    const folder = (name: string) => ({ name, kind: 'folder' as const })
    return mockApi({
      'GET /api/me': ME,
      'GET /api/files': (c) => {
        const at = new URL(c.path, 'http://x').searchParams.get('path') ?? ''
        const tree: Record<string, Parameters<typeof listing>[1]> = {
          '': [folder('.config'), folder('.javo'), folder('projects')],
          '.config': [folder('javo'), folder('gh')],
          '.javo': [folder('envs')],
          projects: [...(old ? [folder('old')] : []), folder('new')],
          'projects/old': [folder('.git'), { name: 'a.txt', kind: 'file' }],
          'projects/new': [],
        }
        return listing(at, tree[at])
      },
      'DELETE /api/files/folder': () => {
        old = false
        return { status: 204 }
      },
    })
  }

  it('deletes a folder below the top level once confirmed, and leaves it when it was the one open', async () => {
    const api = projects()
    renderApp('/files?path=projects/old')
    // The folder and what is in it are listed; the row after them is new.
    await screen.findByRole('treeitem', { name: 'a.txt' })
    await userEvent.click(screen.getByRole('button', { name: 'Delete the folder old' }))
    const ask = screen.getByRole('alertdialog', { name: 'Delete the folder old?' })
    expect(ask.textContent).toContain('everything in it')
    expect(await within(ask).findByText('It holds 2 items, hidden ones included.')).toBeTruthy()
    await userEvent.click(within(ask).getByRole('button', { name: 'Delete' }))
    await waitFor(() => expect(screen.queryByRole('treeitem', { name: 'old' })).toBeNull())
    expect(screen.queryByRole('treeitem', { name: 'a.txt' })).toBeNull()
    expect(api.calls.find((c) => c.method === 'DELETE')!.path).toBe('/api/files/folder?path=projects%2Fold')
    expect(screen.getByText('Deleted old', { selector: '[role=status]' })).toBeTruthy()
    // A new file would go where the address says. The address follows the row, a moment later.
    await waitFor(() => expect(location()).toBe('/files?path=projects'))
    expect(document.activeElement).toBe(screen.getByRole('treeitem', { name: 'new' }))
  })

  it("offers no delete on the top folders or the platform's own", async () => {
    projects()
    renderApp('/files')
    await userEvent.click(await screen.findByRole('switch', { name: 'Show hidden files and folders' }))
    for (const name of ['.config', '.javo', 'projects']) await userEvent.click(screen.getByRole('treeitem', { name }))
    expect(await screen.findByRole('button', { name: 'Delete the folder gh' })).toBeTruthy()
    await screen.findByRole('treeitem', { name: 'envs' })
    for (const name of ['.config', '.javo', 'projects', 'javo', 'envs']) {
      expect(screen.getByRole('treeitem', { name })).toBeTruthy()
      expect(screen.queryByRole('button', { name: `Delete the folder ${name}` })).toBeNull()
    }
  })

  describe('what uses it', () => {
    const LISTS = {
      'GET /api/me': ME,
      'GET /api/files': (c: { path: string }) =>
        c.path.includes('path=work%2Fplots') ? listing('work/plots', []) : c.path.includes('path=work') ? listing('work', [{ name: 'plots', kind: 'folder' }]) : listing('', [{ name: 'work', kind: 'folder' }]),
    }
    const app = { name: 'plots', displayName: 'Plot explorer', file: 'work/plots/app.py', command: '', steps: [], phase: 'Running' }
    const job = { name: 'nightly', displayName: 'Nightly report', source: 'work/plots/run.ipynb', engine: 'papermill', phase: 'Active', template: 'jobs', nextRuns: [], recent: [] }
    const ask = async () => {
      renderApp('/files?path=work')
      await userEvent.click(await screen.findByRole('button', { name: 'Delete the folder plots' }))
      return screen.getByRole('alertdialog')
    }

    it('names the apps and workflows before a delete, which still goes ahead', async () => {
      const api = mockApi({ ...LISTS, 'GET /api/workspaces': { body: { items: [app] } }, 'GET /api/jobs': { body: { items: [job] } }, 'DELETE /api/files/folder': { status: 204 } })
      const dialog = await ask()
      expect(await within(dialog).findByText('In use by the app Plot explorer and the workflow Nightly report.')).toBeTruthy()
      await userEvent.click(within(dialog).getByRole('button', { name: 'Delete' }))
      await waitFor(() => expect(api.count('DELETE', '/api/files/folder')).toBe(1))
    })

    it('says nothing when no app or workflow does', async () => {
      const api = mockApi({ ...LISTS, 'GET /api/workspaces': { body: { items: [{ ...app, file: 'other/app.py' }] } }, 'GET /api/jobs': { body: { items: [] } } })
      const dialog = await ask()
      await waitFor(() => expect(api.count('GET', '/api/jobs')).toBeGreaterThan(0))
      await within(dialog).findByText('It is empty.')
      expect(within(dialog).queryByText(/In use by|Could not check/)).toBeNull()
    })

    it('says so when it could not check', async () => {
      mockApi({ ...LISTS, 'GET /api/workspaces': { body: { items: [] } }, 'GET /api/jobs': { status: 500, body: { title: 'no' } } })
      // A failed read is tried again before it counts as failed.
      expect(await within(await ask()).findByText('Could not check which apps and workflows use it.', {}, { timeout: 4000 })).toBeTruthy()
    })
  })
})
