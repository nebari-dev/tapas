import { screen, within } from '@testing-library/react'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { mockApi, renderApp } from '../../test/api'
import { me, plan } from '../../test/fixtures'

afterEach(() => vi.unstubAllGlobals())

const commit = 'a'.repeat(40)

const importTalks = plan({
  id: 'p9',
  source: 'mcp:pi',
  requestedBy: { app: 'notes', appName: 'Notes', appKind: 'pi' },
  createdAt: new Date().toISOString(),
  planned: {
    action: 'import-workflow',
    target: 'talks',
    targetName: 'talks',
    params: { url: 'https://github.com/example/flows', ref: commit, path: 'workflows/talks', plan: 'plan-1' },
    summary: 'Import a workflow from https://github.com/example/flows (workflows/talks)',
    destructive: false,
    changes: [
      { field: 'workflow', from: '', to: 'talks' },
      { field: 'commit', from: '', to: commit },
      { field: 'files', from: '', to: '3: SKILL.md, pixi.toml, run.py' },
    ],
  },
})

describe('An import-workflow request', () => {
  it('asks to import from the repository, says nothing runs, and links to every file at the pinned commit', async () => {
    mockApi({ 'GET /api/me': { body: me }, 'GET /api/plans/p9': { body: importTalks }, 'GET /api/plans': { body: [importTalks] } })
    renderApp('/approvals/p9')
    const card = await screen.findByRole('article', { name: 'Import the workflow talks from https://github.com/example/flows (workflows/talks)?' })
    expect(within(card).getByText('Nothing runs')).toBeTruthy()
    expect(within(card).getByRole('button', { name: 'Import' })).toBeTruthy()
    const review = within(card).getByRole('link', { name: 'Read every file first' })
    expect(review.getAttribute('href')).toBe(`/workflows/import?git=${encodeURIComponent('https://github.com/example/flows')}&ref=${commit}&path=workflows%2Ftalks`)
  })
})
