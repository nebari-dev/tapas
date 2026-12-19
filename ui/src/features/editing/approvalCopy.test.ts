import { describe, expect, it } from 'vitest'
import type { Plan } from '../../api'
import { agentOf } from '../approvals/copy'
import { requestedBy } from '../ai/PlanPage'

const plan = (over: Partial<Plan> = {}): Plan =>
  ({
    id: 'p1',
    source: 'editor',
    state: 'pending',
    requestedBy: { person: 'bob-bbbbbbbb' },
    planned: { action: 'publish-draft', target: 'report', summary: "Publish Bob's draft: Add a priority column", changes: [], destructive: false },
    createdAt: '2026-12-18T10:00:00Z',
    ...over,
  }) as Plan

describe("an editor's request to publish", () => {
  it('names who asked, as someone who can edit', () => {
    expect(agentOf(plan())).toMatchObject({ name: 'Someone who can edit', where: 'asked by bob-bbbbbbbb' })
    expect(requestedBy('editor', plan().requestedBy)).toBe('Asked for by bob-bbbbbbbb, who can edit the app')
  })
})
