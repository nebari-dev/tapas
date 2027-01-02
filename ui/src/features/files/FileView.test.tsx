import { act, fireEvent, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { location, mockApi, renderApp, type Call } from '../../test/api'

// CodeMirror needs a real layout; the editor is a textarea here, behind the
// same small interface the page uses.
vi.mock('./editor', () => ({
  createEditor: async (parent: HTMLElement, o: { doc: string; onChange: (dirty: boolean) => void; onSave: () => void }) => {
    const ta = document.createElement('textarea')
    ta.setAttribute('aria-label', 'File text')
    ta.value = o.doc
    ta.addEventListener('input', () => o.onChange(ta.value !== o.doc))
    ta.addEventListener('keydown', (e) => {
      if ((e.ctrlKey || e.metaKey) && e.key === 's') {
        e.preventDefault()
        o.onSave()
      }
    })
    parent.appendChild(ta)
    return { text: () => ta.value, focus: () => ta.focus(), destroy: () => ta.remove() }
  },
}))

afterEach(() => {
  vi.unstubAllGlobals()
  vi.restoreAllMocks()
})

const ME = { body: { id: 'alice-1', name: 'alice', displayName: 'Alice', roles: [], groups: [] } }

function text(body: string, etag = '"9-1"') {
  return { body, headers: { ETag: etag, 'Content-Length': String(new TextEncoder().encode(body).length) } }
}

function saved(size: number, etag: string) {
  return { body: { path: 'notes/a.py', size, modified: '2026-11-03T12:00:00Z', etag }, headers: { ETag: etag } }
}

const openEditor = async () => {
  await userEvent.click(await screen.findByRole('button', { name: 'Edit' }))
  return (await screen.findByRole('textbox', { name: 'File text' })) as HTMLTextAreaElement
}

describe('the file view', () => {
  it('shows a text file read-only with line numbers', async () => {
    mockApi({ 'GET /api/me': ME, 'GET /api/files/raw': text('import os\nprint(os.getcwd())\n') })
    renderApp('/files/view?path=notes/a.py')
    expect(await screen.findByRole('heading', { name: 'a.py' })).toBeTruthy()
    const code = await screen.findByRole('region', { name: 'Contents of a.py' })
    expect(code.textContent).toContain('print(os.getcwd())')
    expect([...code.querySelectorAll('.fv-ln')].map((n) => n.textContent)).toEqual(['1', '2'])
    expect(screen.queryByRole('textbox')).toBeNull()
  })

  it('saves an edit with the version it read, and shows the saved text', async () => {
    const api = mockApi({
      'GET /api/me': ME,
      'GET /api/files/raw': text('print(1)\n'),
      'PUT /api/files/raw': saved(9, '"9-2"'),
    })
    renderApp('/files/view?path=notes/a.py')
    const editor = await openEditor()
    fireEvent.input(editor, { target: { value: 'print(2)\n' } })
    fireEvent.keyDown(editor, { key: 's', ctrlKey: true })
    await waitFor(() => expect(api.count('PUT', '/api/files/raw')).toBe(1))
    const put = api.calls.find((c: Call) => c.method === 'PUT')!
    expect(put.path).toBe('/api/files/raw?path=notes%2Fa.py')
    expect(put.body).toBe('print(2)\n')
    expect(await screen.findByRole('region', { name: 'Contents of a.py' })).toBeTruthy()
    expect(screen.getByRole('region', { name: 'Contents of a.py' }).textContent).toContain('print(2)')
    expect(screen.getByText('Saved', { selector: '[role=status]' })).toBeTruthy()
  })

  it('sends If-Match with the ETag the read carried', async () => {
    const seen: (string | null)[] = []
    mockApi({ 'GET /api/me': ME, 'GET /api/files/raw': text('a\n', '"2-7"'), 'PUT /api/files/raw': saved(2, '"2-8"') })
    const mocked = globalThis.fetch
    vi.stubGlobal('fetch', (input: RequestInfo | URL, init?: RequestInit) => {
      if (input instanceof Request && input.method === 'PUT') seen.push(input.headers.get('If-Match'))
      return mocked(input, init)
    })
    renderApp('/files/view?path=notes/a.py')
    const editor = await openEditor()
    fireEvent.input(editor, { target: { value: 'b\n' } })
    await userEvent.click(screen.getByRole('button', { name: 'Save' }))
    await waitFor(() => expect(seen).toEqual(['"2-7"']))
  })

  it('on a conflict keeps the edit and offers to load the new version', async () => {
    const api = mockApi({
      'GET /api/me': ME,
      'GET /api/files/raw': [text('one\n'), text('changed elsewhere\n', '"18-3"')],
      'PUT /api/files/raw': {
        status: 409,
        body: { status: 409, title: 'This file changed since you opened it. Reload it to see the new version, then make your edit again.' },
      },
    })
    renderApp('/files/view?path=notes/a.py')
    const editor = await openEditor()
    fireEvent.input(editor, { target: { value: 'mine\n' } })
    await userEvent.click(screen.getByRole('button', { name: 'Save' }))
    expect(await screen.findByText(/changed since you opened it/)).toBeTruthy()
    expect((screen.getByRole('textbox', { name: 'File text' }) as HTMLTextAreaElement).value).toBe('mine\n')
    vi.spyOn(window, 'confirm').mockReturnValue(true)
    await userEvent.click(screen.getByRole('button', { name: 'Reload' }))
    await waitFor(() => expect(api.count('GET', '/api/files/raw')).toBe(2))
    expect((await screen.findByRole('region', { name: 'Contents of a.py' })).textContent).toContain('changed elsewhere')
  })

  it('asks before throwing away unsaved changes', async () => {
    mockApi({ 'GET /api/me': ME, 'GET /api/files/raw': text('one\n') })
    renderApp('/files/view?path=notes/a.py')
    const editor = await openEditor()
    fireEvent.input(editor, { target: { value: 'two\n' } })
    const ask = vi.spyOn(window, 'confirm').mockReturnValue(false)
    await userEvent.click(screen.getByRole('button', { name: 'Cancel' }))
    expect(ask).toHaveBeenCalledOnce()
    expect(screen.getByRole('textbox', { name: 'File text' })).toBeTruthy()
    const leave = new Event('beforeunload', { cancelable: true })
    act(() => {
      window.dispatchEvent(leave)
    })
    expect(leave.defaultPrevented).toBe(true)
    ask.mockReturnValue(true)
    await userEvent.click(screen.getByRole('button', { name: 'Cancel' }))
    expect((await screen.findByRole('region', { name: 'Contents of a.py' })).textContent).toContain('one')
  })

  it('asks before a link leaves with unsaved changes, but not for Settings, which opens over the page', async () => {
    mockApi({ 'GET /api/me': ME, 'GET /api/files/raw': text('one\n') })
    renderApp('/files/view?path=notes/a.py')
    fireEvent.input(await openEditor(), { target: { value: 'two\n' } })
    const ask = vi.spyOn(window, 'confirm').mockReturnValue(false)
    await userEvent.click(screen.getByRole('link', { name: 'Apps' }))
    expect(ask).toHaveBeenCalledOnce()
    expect(location()).toBe('/files/view?path=notes/a.py')
    await userEvent.click(screen.getByRole('button', { name: /^Account/ }))
    await userEvent.click(await screen.findByRole('menuitem', { name: 'Settings' }))
    expect(ask).toHaveBeenCalledOnce()
    expect(location()).toMatch(/^\/settings/)
    expect((screen.getByRole('textbox', { name: 'File text', hidden: true }) as HTMLTextAreaElement).value).toBe('two\n')
  })

  it('shows a picture in the page, without reading it as text', async () => {
    const api = mockApi({ 'GET /api/me': ME })
    renderApp('/files/view?path=plots/fig%201.png')
    const img = (await screen.findByRole('img', { name: 'fig 1.png' })) as HTMLImageElement
    expect(img.getAttribute('src')).toBe('/api/files/raw?path=plots%2Ffig%201.png')
    expect(api.count('GET', '/api/files/raw')).toBe(0)
    expect(screen.queryByRole('button', { name: 'Edit' })).toBeNull()
  })

  it('offers a download for a file that is not text or too large to show', async () => {
    mockApi({
      'GET /api/me': ME,
      'GET /api/files/raw': [
        { body: 'PAR1\0\0', headers: { 'Content-Length': '6' } },
        { body: 'x', headers: { 'Content-Length': String(3 << 20) } },
      ],
    })
    const { unmount } = renderApp('/files/view?path=data.parquet')
    expect(await screen.findByText(/cannot be shown here/)).toBeTruthy()
    expect(screen.getByRole('link', { name: /Download/ }).getAttribute('href')).toBe('/api/files/raw?path=data.parquet')
    expect(screen.queryByRole('button', { name: 'Edit' })).toBeNull()
    unmount()
    renderApp('/files/view?path=big.log')
    expect(await screen.findByText(/too large to show here/)).toBeTruthy()
  })

  it('shows an HTML page only in a sandboxed frame that may not open windows or leave the frame', async () => {
    const api = mockApi({ 'GET /api/me': ME, 'GET /api/files/raw': text('<p>report</p>') })
    renderApp('/files/view?path=jobs/r1/output.html&show=page')
    const frame = (await screen.findByTitle('output.html')) as HTMLIFrameElement
    expect(frame.tagName).toBe('IFRAME')
    expect(frame.getAttribute('src')).toBe('/api/files/raw?path=jobs%2Fr1%2Foutput.html')
    expect(frame.getAttribute('sandbox')).toBe('allow-scripts')
    expect(screen.getByText(/written by whoever made the file/)).toBeTruthy()
    expect(api.count('GET', '/api/files/raw')).toBe(0)
    await userEvent.click(screen.getByRole('link', { name: 'Show source' }))
    expect(await screen.findByRole('region', { name: 'Contents of output.html' })).toBeTruthy()
  })

  it('offers to show the page of an HTML file it shows as text', async () => {
    mockApi({ 'GET /api/me': ME, 'GET /api/files/raw': text('<p>hi</p>') })
    renderApp('/files/view?path=r/a.html')
    await screen.findByRole('region', { name: 'Contents of a.html' })
    expect(screen.getByRole('link', { name: 'Show page' }).getAttribute('href')).toBe('/files/view?path=r%2Fa.html&show=page')
  })

  it('shows a Markdown file rendered, with a switch to its source and back', async () => {
    mockApi({ 'GET /api/me': ME, 'GET /api/files/raw': text('# Plan\n\n| Step | Owner |\n| --- | --- |\n| Ship | Alice |\n\n- one\n- two\n\n```python\nprint(1)\n```\n') })
    renderApp('/files/view?path=notes/plan.md')
    const doc = await screen.findByRole('article', { name: 'plan.md' })
    expect(await within(doc).findByRole('heading', { name: 'Plan' })).toBeTruthy()
    expect(within(doc).getByRole('cell', { name: 'Alice' })).toBeTruthy()
    expect(within(doc).getAllByRole('listitem').map((li) => li.textContent)).toEqual(['one', 'two'])
    expect(doc.textContent).toContain('print(1)')
    expect(doc.textContent).not.toContain('# Plan')
    expect(screen.queryByRole('region', { name: 'Contents of plan.md' })).toBeNull()

    await userEvent.click(screen.getByRole('link', { name: 'Show source' }))
    expect(location()).toBe('/files/view?path=notes%2Fplan.md&show=source')
    expect((await screen.findByRole('region', { name: 'Contents of plan.md' })).textContent).toContain('# Plan')
    expect(screen.queryByRole('article')).toBeNull()

    await userEvent.click(screen.getByRole('link', { name: 'Show rendered' }))
    expect(location()).toBe('/files/view?path=notes%2Fplan.md')
    expect(await screen.findByRole('article', { name: 'plan.md' })).toBeTruthy()
  })

  it('renders a .markdown file too, and offers no rendered view for other text', async () => {
    mockApi({ 'GET /api/me': ME, 'GET /api/files/raw': text('# Notes\n') })
    const first = renderApp('/files/view?path=NOTES.MARKDOWN')
    expect(await screen.findByRole('article', { name: 'NOTES.MARKDOWN' })).toBeTruthy()
    first.unmount()
    renderApp('/files/view?path=notes/a.py')
    await screen.findByRole('region', { name: 'Contents of a.py' })
    expect(screen.queryByRole('link', { name: /^Show/ })).toBeNull()
  })

  it('opens the source of a Markdown file to edit it, and shows the saved text rendered', async () => {
    mockApi({ 'GET /api/me': ME, 'GET /api/files/raw': text('# Plan\n'), 'PUT /api/files/raw': saved(6, '"6-2"') })
    renderApp('/files/view?path=notes/plan.md')
    await screen.findByRole('article', { name: 'plan.md' })
    const editor = await openEditor()
    expect(editor.value).toBe('# Plan\n')
    expect(screen.queryByRole('article')).toBeNull()
    fireEvent.input(editor, { target: { value: '# Done\n' } })
    await userEvent.click(screen.getByRole('button', { name: 'Save' }))
    const doc = await screen.findByRole('article', { name: 'plan.md' })
    expect(await within(doc).findByRole('heading', { name: 'Done' })).toBeTruthy()
  })

  it('runs no script and keeps no handler or frame from a Markdown file', async () => {
    const md = [
      '# Report',
      '<script>window.pwned = 1</script>',
      '<img src="x.png" onerror="window.pwned = 1" alt="pic">',
      '<iframe src="https://example.com/"></iframe>',
      '<a href="javascript:window.pwned = 1">click</a>',
      '[also](javascript:window.pwned=1)',
      '<form action="https://example.com/"><input name="password"></form>',
      '<b style="position:fixed">bold</b>',
    ].join('\n\n')
    mockApi({ 'GET /api/me': ME, 'GET /api/files/raw': text(md) })
    renderApp('/files/view?path=notes/report.md')
    const doc = await screen.findByRole('article', { name: 'report.md' })
    await within(doc).findByRole('heading', { name: 'Report' })
    expect(doc.querySelector('script, iframe, form, object, embed')).toBeNull()
    // What is left of a field is a task list's checkbox, which takes no input.
    expect([...doc.querySelectorAll('input')].filter((i) => i.type !== 'checkbox' || !i.disabled)).toEqual([])
    expect(doc.querySelector('[onerror], [style*="fixed"]')).toBeNull()
    expect([...doc.querySelectorAll('a')].filter((a) => /^\s*javascript:/i.test(a.getAttribute('href') ?? ''))).toEqual([])
    expect((window as unknown as { pwned?: number }).pwned).toBeUndefined()
  })

  it('resolves links and pictures of a Markdown file against its folder, and loads no picture from elsewhere', async () => {
    const md = '[Next](./other.md) and [the data](../data/)\n\n![Plot](images/plot%201.png)\n\n![Remote](https://example.com/t.png)\n\n<img src="https://example.com/raw.png" alt="Raw">\n'
    mockApi({ 'GET /api/me': ME, 'GET /api/files/raw': text(md) })
    renderApp('/files/view?path=docs/guide/readme.md')
    const doc = await screen.findByRole('article', { name: 'readme.md' })
    const plot = (await within(doc).findByRole('img', { name: 'Plot' })) as HTMLImageElement
    expect(plot.getAttribute('src')).toBe('/api/files/raw?path=docs%2Fguide%2Fimages%2Fplot%201.png')
    expect([...doc.querySelectorAll('img')].filter((i) => (i.getAttribute('src') ?? '').includes('example.com'))).toEqual([])
    expect(within(doc).getByRole('link', { name: 'the data' }).getAttribute('href')).toBe('/files?path=docs%2Fdata')
    // A link to a home file opens in this tab, in the file view.
    await userEvent.click(within(doc).getByRole('link', { name: 'Next' }))
    expect(location()).toBe('/files/view?path=docs%2Fguide%2Fother.md')
  })

  it('asks before opening a link in a Markdown file that goes to another site', async () => {
    const open = vi.spyOn(window, 'open').mockReturnValue(null)
    mockApi({ 'GET /api/me': ME, 'GET /api/files/raw': text('[the docs](https://example.com/docs)\n') })
    renderApp('/files/view?path=notes/links.md')
    const doc = await screen.findByRole('article', { name: 'links.md' })
    await userEvent.click(await within(doc).findByRole('button', { name: 'the docs' }))
    const ask = await screen.findByRole('alertdialog', { name: 'Open this link?' })
    expect(within(ask).getByText('https://example.com/docs')).toBeTruthy()
    expect(open).not.toHaveBeenCalled()
    await userEvent.click(within(ask).getByRole('button', { name: 'Open link' }))
    expect(open).toHaveBeenCalledWith('https://example.com/docs', '_blank', 'noreferrer')
  })

  it('goes up to the folder from its breadcrumbs', async () => {
    mockApi({ 'GET /api/me': ME, 'GET /api/files/raw': text('x\n'), 'GET /api/files': { body: { path: 'notes', entries: [], count: 0, truncated: false, stale: false, ageSeconds: 0 } } })
    renderApp('/files/view?path=notes/a.py')
    // Click once the file has loaded: the page re-renders when it arrives, which can drop an earlier click.
    await screen.findByRole('region', { name: 'Contents of a.py' })
    await userEvent.click(screen.getByRole('link', { name: 'notes' }))
    await waitFor(() => expect(location()).toBe('/files?path=notes'))
  })

  it('opens a folder in the file browser when the path is a folder', async () => {
    mockApi({
      'GET /api/me': ME,
      'GET /api/files/raw': { status: 404, body: { title: 'File not found', status: 404 } },
      'GET /api/files': { body: { path: 'agents/data', entries: [{ name: 'rows.csv', kind: 'file', size: 3, modified: '2026-10-30T10:00:00Z' }], count: 1, truncated: false, stale: false, ageSeconds: 0 } },
    })
    renderApp('/files/view?path=agents/data')
    expect(await screen.findAllByRole('treeitem', { name: 'rows.csv' })).toBeTruthy()
    expect(location()).toBe('/files?path=agents%2Fdata')
  })

  it('deletes the file once confirmed and goes to its folder', async () => {
    const api = mockApi({
      'GET /api/me': ME,
      'GET /api/files': { body: { path: 'notes', entries: [], count: 0, truncated: false, stale: false, ageSeconds: 0 } },
      'GET /api/files/raw': text('old\n'),
      'DELETE /api/files/raw': { status: 204 },
    })
    renderApp('/files/view?path=notes/a.py')
    await userEvent.click(await screen.findByRole('button', { name: 'Delete' }))
    expect(api.count('DELETE', '/api/files/raw')).toBe(0)
    await userEvent.click(within(screen.getByRole('alertdialog', { name: 'Delete a.py?' })).getByRole('button', { name: 'Delete' }))
    await waitFor(() => expect(location()).toBe('/files?path=notes'))
    expect(api.calls.find((c: Call) => c.method === 'DELETE')!.path).toBe('/api/files/raw?path=notes%2Fa.py')
    expect(api.count('GET', '/api/files/raw')).toBe(1)
  })

  // Every way a file is shown has the delete, not just text.
  it.each([
    ['a picture', 'pic.png', text('x')],
    ['a PDF', 'report.pdf', text('x')],
    ['a page', 'page.html&show=page', text('x')],
    ['a file that is not text', 'data.bin', text('a\0b')],
  ])('offers to delete %s', async (_what, path, raw) => {
    mockApi({ 'GET /api/me': ME, 'GET /api/files/raw': raw })
    renderApp(`/files/view?path=${path}`)
    expect(await screen.findByRole('button', { name: 'Delete' })).toBeTruthy()
  })

  it('offers no delete while the file is edited', async () => {
    mockApi({ 'GET /api/me': ME, 'GET /api/files/raw': text('a\n') })
    renderApp('/files/view?path=notes/a.py')
    await openEditor()
    expect(screen.queryByRole('button', { name: 'Delete' })).toBeNull()
  })
})
