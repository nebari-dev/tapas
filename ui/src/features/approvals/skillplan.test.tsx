import { screen, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { describe, expect, it } from 'vitest'
import { mockApi, renderApp } from '../../test/api'
import { me, plan } from '../../test/fixtures'

const before = '---\nname: pdf-tools\ndescription: Read PDF files.\n---\nUse pdftotext.\n'
const after = '---\nname: pdf-tools\ndescription: Read PDF files.\n---\n<img src=x onerror="alert(1)">\u202e\n'

const changePdf = plan({
  id: 'p7',
  source: 'mcp:pi',
  requestedBy: { app: 'chat', appName: 'Chat', appKind: 'chat' },
  createdAt: new Date().toISOString(),
  planned: {
    action: 'skill-change',
    target: '.pi/agent/skills/pdf-tools',
    targetName: 'pdf-tools',
    params: { op: 'change', digest: 'sha256:x' },
    summary: 'Change the skill pdf-tools',
    destructive: false,
    changes: [
      { field: 'skill', from: '.pi/agent/skills/pdf-tools', to: '.pi/agent/skills/pdf-tools' },
      { field: 'file:SKILL.md', from: before, to: after },
      { field: 'file:scripts/new.sh', from: '', to: 'echo hi\n' },
    ],
  },
})

describe('A skill-change request', () => {
  it('shows every file before and after, as plain text', async () => {
    mockApi({ 'GET /api/me': { body: me }, 'GET /api/plans/p7': { body: changePdf }, 'GET /api/plans': { body: [changePdf] } })
    const { container } = renderApp('/approvals/p7')
    const card = await screen.findByRole('article', { name: 'Change the skill pdf-tools?' })
    const was = within(card).getByLabelText('SKILL.md before')
    const now = within(card).getByLabelText('SKILL.md after')
    expect(was.tagName).toBe('PRE')
    expect(was.textContent).toBe(before)
    expect(now.textContent).toContain('<img src=x onerror="alert(1)">')
    expect(now.textContent).toContain('\\u202e')
    expect(container.querySelector('img[src="x"]')).toBeNull()
    expect(within(card).getByLabelText('scripts/new.sh after').textContent).toBe('echo hi\n')
    expect(within(card).queryByLabelText('scripts/new.sh before')).toBeNull()
    expect(within(card).getByText('New file')).toBeTruthy()
    expect(within(card).getByRole('button', { name: 'Approve' })).toBeTruthy()
  })

  it('shows no hidden character anywhere on the card, details included', async () => {
    const hidden = { ...changePdf, planned: { ...changePdf.planned, summary: 'Change the skill pdf\u200b-tools\u202e', targetName: 'pdf\u200b-tools' } }
    mockApi({ 'GET /api/me': { body: me }, 'GET /api/plans/p7': { body: hidden }, 'GET /api/plans': { body: [hidden] } })
    renderApp('/approvals/p7')
    const card = await screen.findByRole('article', { name: /Change the skill pdf/ })
    await userEvent.click(within(card).getByRole('button', { name: 'Details' }))
    const text = card.textContent ?? ''
    // Every bidi, zero-width or control character shows as an escape.
    expect(text).not.toMatch(/[\u200b\u202e\u0000-\u0008]/)
    expect(text).toContain('\\u202e')
    expect(text).toContain('pdf\\u200b-tools')
  })
})
