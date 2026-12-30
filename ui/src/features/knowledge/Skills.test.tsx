import { screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { describe, expect, it } from 'vitest'
import type { SkillDetail, SkillView } from '../../api'
import { mockApi, renderApp } from '../../test/api'
import { me } from '../../test/fixtures'

const pdf: SkillView = {
  path: '.pi/agent/skills/pdf-tools',
  name: 'pdf-tools',
  description: 'Read PDF files. Use when a task names a PDF.',
  folder: '.pi/agent/skills',
  off: false,
  state: 'confirmed',
  version: 2,
}
const notes: SkillView = { path: '.agents/skills/notes', name: 'notes', description: 'Keep meeting notes.', folder: '.agents/skills', off: true, state: 'new' }

const pdfDetail: SkillDetail = {
  ...pdf,
  text: '---\nname: pdf-tools\n---\n<img src=x onerror="alert(1)">\n# Heading\u202e',
  files: [
    { path: 'SKILL.md', size: 64 },
    { path: 'scripts/read.sh', size: 20 },
  ],
  history: [
    { version: 2, kind: 'change', createdAt: '2026-12-20T09:00:00Z', current: true },
    { version: 1, kind: 'keep', createdAt: '2026-12-01T09:00:00Z', current: false },
  ],
}

function setup(routes: Parameters<typeof mockApi>[0] = {}) {
  return mockApi({
    'GET /api/me': { body: me },
    'GET /api/frames': { body: { state: 'off', frames: [] } },
    'GET /api/skills': { body: { skills: [pdf, notes] } },
    ...routes,
  })
}

describe('Knowledge, Skills', () => {
  it('is a tab of Knowledge', async () => {
    setup()
    renderApp('/knowledge/skills')
    const tabs = await screen.findByRole('navigation', { name: 'Knowledge sections' })
    expect(within(tabs).getByRole('link', { name: 'Skills' }).getAttribute('aria-current')).toBe('page')
  })

  it('lists each skill with its description, where it is, and whether it is on', async () => {
    setup()
    renderApp('/knowledge/skills')
    const list = await screen.findByRole('list', { name: 'Skills' })
    const rows = within(list).getAllByRole('listitem')
    expect(rows).toHaveLength(2)
    expect(within(rows[0]).getByRole('link', { name: 'pdf-tools' })).toBeTruthy()
    expect(within(rows[0]).getByText('Read PDF files. Use when a task names a PDF.')).toBeTruthy()
    expect(within(rows[0]).getByText('~/.pi/agent/skills/pdf-tools')).toBeTruthy()
    expect(within(rows[0]).getByRole('switch', { name: 'Use pdf-tools' }).getAttribute('aria-checked')).toBe('true')
    expect(within(rows[1]).getByRole('switch', { name: 'Use notes' }).getAttribute('aria-checked')).toBe('false')
    // A skill nobody confirmed says so; a confirmed one says nothing.
    expect(within(rows[1]).getByText('Not confirmed')).toBeTruthy()
    expect(within(rows[0]).queryByText('Not confirmed')).toBeNull()
  })

  it('turns a skill off', async () => {
    const { calls } = setup({ 'PUT /api/skills/off': { status: 204 } })
    renderApp('/knowledge/skills')
    await userEvent.click(await screen.findByRole('switch', { name: 'Use pdf-tools' }))
    await waitFor(() => expect(calls.some((c) => c.method === 'PUT' && c.path === '/api/skills/off')).toBe(true))
    expect(calls.find((c) => c.method === 'PUT')?.body).toEqual({ path: '.pi/agent/skills/pdf-tools', off: true })
  })

  it('says how to add one when there is none', async () => {
    setup({ 'GET /api/skills': { body: { skills: [] } } })
    renderApp('/knowledge/skills')
    expect(await screen.findByText('No skills yet.')).toBeTruthy()
  })

  it('shows a skill as plain text, never as a page', async () => {
    setup({ 'GET /api/skills/detail': { body: pdfDetail } })
    const { container } = renderApp('/knowledge/skills/.pi/agent/skills/pdf-tools')
    const text = await screen.findByLabelText('SKILL.md of pdf-tools')
    expect(text.tagName).toBe('PRE')
    expect(text.textContent).toContain('<img src=x onerror="alert(1)">')
    // A hidden direction mark shows as an escape.
    expect(text.textContent).toContain('\\u202e')
    expect(container.querySelector('img[src="x"]')).toBeNull()
    expect(screen.getByText('scripts/read.sh')).toBeTruthy()
  })

  it('puts back a removed skill', async () => {
    const removed: SkillView = { ...pdf, state: 'removed', version: 3 }
    const { calls } = setup({
      'GET /api/skills': { body: { skills: [notes], removed: [removed] } },
      'POST /api/skills/restore': { body: { version: 4 } },
    })
    renderApp('/knowledge/skills')
    const list = await screen.findByRole('list', { name: 'Removed skills' })
    expect(within(list).getByText('pdf-tools')).toBeTruthy()
    expect(screen.getByText(/Links in it do not come back/)).toBeTruthy()
    await userEvent.click(within(list).getByRole('button', { name: 'Put back pdf-tools' }))
    await waitFor(() => expect(calls.some((c) => c.method === 'POST' && c.path === '/api/skills/restore')).toBe(true))
    expect(calls.find((c) => c.path === '/api/skills/restore')?.body).toEqual({ path: pdf.path, version: 3 })
  })

  it('says when a skill went away without the person', async () => {
    setup({ 'GET /api/skills': { body: { skills: [], removed: [{ ...pdf, state: 'missing', version: 2 }] } } })
    renderApp('/knowledge/skills')
    const list = await screen.findByRole('list', { name: 'Removed skills' })
    expect(within(list).getByText('Deleted without your approval')).toBeTruthy()
  })

  it('keeps a skill nobody confirmed as it is', async () => {
    const { calls } = setup({
      'GET /api/skills/detail': { body: { ...pdfDetail, state: 'new', history: [] } },
      'POST /api/skills/keep': { body: { version: 1 } },
    })
    renderApp('/knowledge/skills/.pi/agent/skills/pdf-tools')
    await userEvent.click(await screen.findByRole('button', { name: 'Keep as it is' }))
    await waitFor(() => expect(calls.some((c) => c.method === 'POST' && c.path === '/api/skills/keep')).toBe(true))
    expect(calls.find((c) => c.path === '/api/skills/keep')?.body).toEqual({ path: pdf.path })
  })

  it('removes a skill after asking, then lists it to put back', async () => {
    const { calls } = setup({
      'GET /api/skills/detail': { body: pdfDetail },
      'POST /api/skills/remove': { body: { version: 3 } },
    })
    renderApp('/knowledge/skills/.pi/agent/skills/pdf-tools')
    await userEvent.click(await screen.findByRole('button', { name: 'Remove' }))
    // What putting it back brings and what it does not is said before.
    expect(screen.getByRole('alertdialog').textContent).toMatch(/links in it do not come back/)
    await userEvent.click(within(screen.getByRole('alertdialog')).getByRole('button', { name: 'Remove' }))
    await waitFor(() => expect(calls.some((c) => c.method === 'POST' && c.path === '/api/skills/remove')).toBe(true))
    expect(calls.find((c) => c.path === '/api/skills/remove')?.body).toEqual({ path: pdf.path })
    expect(await screen.findByRole('list', { name: 'Skills' })).toBeTruthy()
  })

  it('reads an earlier version, then goes back to it', async () => {
    const { calls } = setup({
      'GET /api/skills/detail': { body: pdfDetail },
      'GET /api/skills/version': { body: { version: 1, kind: 'keep', createdAt: '2026-12-01T09:00:00Z', current: false, text: 'old <b>text</b>', files: [{ path: 'SKILL.md', size: 15 }] } },
      'POST /api/skills/restore': { body: { version: 3 } },
    })
    renderApp('/knowledge/skills/.pi/agent/skills/pdf-tools')
    const versions = await screen.findByRole('list', { name: 'Versions' })
    expect(within(versions).queryByRole('button', { name: 'Go back to version 2' })).toBeNull()
    await userEvent.click(within(versions).getByRole('button', { name: 'Read version 1' }))
    expect((await screen.findByLabelText('SKILL.md of version 1')).textContent).toBe('old <b>text</b>')
    await userEvent.click(within(versions).getByRole('button', { name: 'Go back to version 1' }))
    await userEvent.click(within(screen.getByRole('alertdialog')).getByRole('button', { name: 'Go back' }))
    await waitFor(() => expect(calls.some((c) => c.method === 'POST' && c.path === '/api/skills/restore')).toBe(true))
    expect(calls.find((c) => c.path === '/api/skills/restore')?.body).toEqual({ path: pdf.path, version: 1 })
  })
})
