import { describe, expect, it } from 'vitest'
import type { FrameSummary } from '../../api'
import { buildHierarchy, layout, NODE_H, NODE_W } from './hierarchy'

const frame = (name: string, ...parents: string[]): FrameSummary => ({
  name,
  version: '1.0.0',
  description: '',
  parents: parents.map((p) => ({ ref: `acme/${p}`, name: p, version: '1.0.0' })),
})

describe('Frame hierarchy', () => {
  it('puts every Frame below all of its parents', () => {
    const h = buildHierarchy([frame('base'), frame('team', 'base'), frame('project', 'team', 'base')])
    const level = (id: string) => h.nodes.find((n) => n.id === id)?.level
    expect([level('base'), level('team'), level('project')]).toEqual([0, 1, 2])
  })

  it('routes a line that skips a row around the boxes in that row, never behind one', () => {
    const { placed, edges } = layout(buildHierarchy([frame('base'), frame('team', 'base'), frame('project', 'team', 'base')]))
    const skip = edges.find((e) => e.child === 'project' && e.parent === 'base')
    expect(skip?.via).toHaveLength(1)
    const waypoint = skip?.points[1]
    const team = placed.get('team')
    if (!waypoint || !team) throw new Error('missing')
    // The line passes the team row at the waypoint, outside the team box.
    expect(waypoint.y).toBeGreaterThanOrEqual(team.y)
    expect(waypoint.y).toBeLessThanOrEqual(team.y + NODE_H)
    expect(waypoint.x < team.x || waypoint.x > team.x + NODE_W).toBe(true)
  })

  it('shows a parent outside the list as a box of its own', () => {
    const h = buildHierarchy([frame('team', 'legal')])
    expect(h.nodes.find((n) => n.name === 'legal')?.external).toBe(true)
    expect(h.edges).toEqual([expect.objectContaining({ child: 'team', parent: 'ext:acme/legal' })])
  })

  it('survives a cycle, which Frames should never have', () => {
    const h = buildHierarchy([frame('a', 'b'), frame('b', 'a')])
    expect(h.nodes.map((n) => n.id).sort()).toEqual(['a', 'b'])
  })
})
