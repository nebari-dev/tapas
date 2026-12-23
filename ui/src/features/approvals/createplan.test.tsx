import { render, screen, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, describe, expect, it, vi } from 'vitest'
import type { Plan } from '../../api'
import { mockApi, renderApp } from '../../test/api'
import { me, plan } from '../../test/fixtures'
import { describe as describePlan } from './copy'

afterEach(() => vi.unstubAllGlobals())

const createSales = (agent?: string) =>
  plan({
    id: 'p7',
    source: 'mcp:pi',
    requestedBy: { app: 'notes', appName: 'Notes', appKind: 'pi' },
    createdAt: new Date().toISOString(),
    planned: {
      action: 'create-app',
      target: 'sales-report',
      targetName: 'Sales report',
      params: { template: 'streamlit', name: 'Sales report', file: 'reports/app.py', size: 'small', ...(agent ? { agent } : {}) },
      summary: 'Create the app Sales report from Streamlit',
      destructive: false,
      changes: [
        { field: 'app', from: '', to: 'Sales report' },
        { field: 'template', from: '', to: 'Streamlit' },
        { field: 'file', from: '', to: 'reports/app.py' },
        { field: 'size', from: '', to: 'small' },
      ],
    },
  })

describe('A create-app request', () => {
  it('asks to create the app from its template, says it starts, and names the button', async () => {
    const p = createSales('notes')
    mockApi({ 'GET /api/me': { body: me }, 'GET /api/plans/p7': { body: p }, 'GET /api/plans': { body: [p] } })
    renderApp('/approvals/p7')
    const card = await screen.findByRole('article', { name: 'Create the app Sales report from Streamlit?' })
    expect(within(card).getByText('Starts at once')).toBeTruthy()
    expect(within(card).getByText("Within Pi's limits")).toBeTruthy()
    expect(within(card).getByRole('button', { name: 'Create app' })).toBeTruthy()
  })

  it('lists what it runs under Details, and says nothing of limits for an app no agent marks', () => {
    const r = describePlan(createSales() as Plan)
    expect(r.chips.map((c) => c.text)).toEqual(['Starts at once', 'You can delete it later'])
    const rows = Object.fromEntries(r.details.map((d) => [d.label, d.value]))
    expect(rows.Template).toBe('Streamlit')
    expect(rows.File).toBeTruthy()
    expect(rows.Size).toBe('small')
    expect(r.toast).toBe('Created Sales report. It is starting.')
  })

  it('warns when the new app gets a token that acts as you, and says which', () => {
    const p = createSales() as Plan
    p.planned.changes = [...(p.planned.changes ?? []), { field: 'credentials', from: '', to: 'An API token that acts as you (read and write)' }]
    const r = describePlan(p)
    const chip = r.chips.find((c) => c.text === 'Acts as you')
    expect(chip?.tone).toBe('warn')
    expect(chip?.detail).toBe('An API token that acts as you (read and write).')
    expect(r.details.find((d) => d.label === 'Gets')?.value).toBe('An API token that acts as you (read and write)')
  })
})

const page = '<!doctype html><h1>Sales</h1><img src=x onerror="alert(1)">'

const createSite = () =>
  plan({
    id: 'p8',
    source: 'mcp:claude-ai',
    requestedBy: { token: 'claude' },
    createdAt: new Date().toISOString(),
    planned: {
      action: 'create-app',
      target: 'sales-site',
      targetName: 'Sales site',
      params: {
        template: 'static-site',
        name: 'Sales site',
        file: 'deploys/sales-site/index.html',
        folder: 'deploys/sales-site',
        // The plan lists its files; their content is read on its own.
        fileList: JSON.stringify([
          { path: 'css/site.css', size: 13, text: true },
          { path: 'img/logo.png', size: 6, text: false },
          { path: 'index.html', size: 60, text: true },
        ]),
        filesDigest: 'ab'.repeat(32),
      },
      summary: 'Create the app Sales site from Static site',
      destructive: false,
      changes: [
        { field: 'app', from: '', to: 'Sales site' },
        { field: 'template', from: '', to: 'Static site' },
        { field: 'folder', from: '', to: 'deploys/sales-site' },
        { field: 'files', from: '', to: 'css/site.css (13 bytes), img/logo.png (6 bytes), index.html (60 bytes)' },
        { field: 'file', from: '', to: 'deploys/sales-site/index.html' },
      ],
    },
  })

describe('A create-app request with its files', () => {
  const open = async () => {
    const p = createSite()
    const api = mockApi({
      'GET /api/me': { body: me },
      'GET /api/plans/p8': { body: p },
      'GET /api/plans': { body: [p] },
      'GET /api/plans/p8/file': (c) => ({ body: c.path.endsWith('path=index.html') ? page : 'h1{color:red}' }),
    })
    renderApp('/approvals/p8')
    return { api, card: await screen.findByRole('article', { name: 'Create the app Sales site from Static site?' }) }
  }

  it('lists every file it writes with its size, and says where they go', async () => {
    const { card } = await open()
    const list = within(card).getByRole('group', { name: 'Files it writes' })
    expect(within(list).getAllByRole('term').map((t) => t.textContent)).toEqual(['css/site.css', 'img/logo.png', 'index.html'])
    expect(within(list).getAllByRole('definition').map((d) => d.textContent?.replace(/Show.*/, ''))).toEqual(['13 B', '6 B', '60 B'])
    expect(within(card).getByText('deploys/sales-site', { selector: 'code' })).toBeTruthy()
    expect(within(card).getByText('Writes 3 files')).toBeTruthy()
  })

  it('shows hidden characters in the file it opens as escapes, as in the list', () => {
    const p = createSite() as Plan
    p.planned.changes = (p.planned.changes ?? []).map((c) => (c.field === 'file' ? { ...c, to: 'deploys/sales-site/lmth.‮index.html' } : c))
    const { container } = render(<>{describePlan(p).details.find((d) => d.label === 'File')?.value}</>)
    expect(container.textContent).toBe('deploys/sales-site/lmth.\\u202eindex.html')
  })

  it('reads a text file only when opened, and shows it as plain text, never as a page', async () => {
    const { api, card } = await open()
    expect(api.count('GET', '/api/plans/p8/file')).toBe(0)
    await userEvent.click(within(card).getByRole('button', { name: 'Show index.html' }))
    expect((await within(card).findByText(page)).tagName).toBe('PRE')
    expect(api.calls.map((c) => c.path).filter((p) => p.startsWith('/api/plans/p8/file'))).toEqual(['/api/plans/p8/file?path=index.html'])
    expect(card.querySelector('img')).toBeNull()
    // A binary file has no text to read.
    expect(within(card).queryByRole('button', { name: 'Show img/logo.png' })).toBeNull()
  })
})
