// Lays out the inheritance of Frames as layers: a Frame that inherits from
// nothing sits in the top row, and every Frame sits below all of its parents.
// Each row is ordered by the mean column of what is above it, to cross fewer
// lines. A line that skips rows passes each of them at a waypoint of its own,
// so it runs between the boxes of that row, never behind one. The layering
// follows nebari-frames' own hierarchy view (web/src/lib/frame-hierarchy.ts,
// Apache-2.0, main as of 2026-12-04), written again for the names the list
// gives here, with the waypoints added.
import type { FrameSummary } from '../../api'

export const NODE_W = 208
export const NODE_H = 64
/** The width a waypoint takes in its row. */
const WAY_W = 16
const COL_GAP = 40
const ROW_GAP = 72
const STEP_Y = NODE_H + ROW_GAP

/** One slot of a row: a Frame of the list, a parent that is not in it, or a waypoint of a line. */
export interface HierarchyNode {
  id: string
  name: string
  version: string
  /** The parents' names, for the box's accessible name. */
  parents: string[]
  /** A parent the person cannot open: from another organization, or one Frames does not let them read. */
  external: boolean
  /** A point a line passes in a row it skips; drawn as nothing. */
  waypoint: boolean
  level: number
  col: number
}

/** A line from a Frame up to one of its parents, through the waypoints of the rows between, nearest the child first. */
export interface HierarchyEdge {
  child: string
  parent: string
  via: string[]
}

export interface Hierarchy {
  nodes: HierarchyNode[]
  edges: HierarchyEdge[]
  rows: HierarchyNode[][]
}

const node = (id: string, name: string, version: string, external = false, waypoint = false): HierarchyNode => ({
  id,
  name,
  version,
  parents: [],
  external,
  waypoint,
  level: 0,
  col: 0,
})

/**
 * The hierarchy of frames. A parent is matched to a Frame of the list by its
 * name, as the list gives no organization; one that matches none is a box of
 * its own, by its full reference.
 */
export function buildHierarchy(frames: FrameSummary[]): Hierarchy {
  const nodes = new Map<string, HierarchyNode>()
  for (const f of frames) nodes.set(f.name, node(f.name, f.name, f.version))
  const edges: HierarchyEdge[] = []
  const parentsOf = new Map<string, string[]>()
  for (const f of frames) {
    for (const p of f.parents ?? []) {
      const listed = nodes.get(p.name)
      const id = listed && !listed.external ? p.name : `ext:${p.ref}`
      if (!nodes.has(id)) nodes.set(id, node(id, p.name, p.version, true))
      if (id === f.name || parentsOf.get(f.name)?.includes(id)) continue
      edges.push({ child: f.name, parent: id, via: [] })
      parentsOf.set(f.name, [...(parentsOf.get(f.name) ?? []), id])
      nodes.get(f.name)?.parents.push(p.name)
    }
  }

  // A Frame's level is one more than its deepest parent's; a cycle, which
  // Frames should never have, is cut where it is found.
  const level = new Map<string, number>()
  const visiting = new Set<string>()
  const visit = (id: string): number => {
    const known = level.get(id)
    if (known !== undefined) return known
    if (visiting.has(id)) return 0
    visiting.add(id)
    const deepest = Math.max(-1, ...(parentsOf.get(id) ?? []).map(visit))
    visiting.delete(id)
    level.set(id, deepest + 1)
    return deepest + 1
  }
  for (const id of nodes.keys()) visit(id)
  for (const n of nodes.values()) n.level = level.get(n.id) ?? 0

  // A waypoint in each row a line skips. What sits above each slot, for
  // ordering the rows: a waypoint's next slot up, and for a Frame its
  // parents, or the waypoints that lead to them.
  const above = new Map<string, string[]>()
  for (const e of edges) {
    const from = nodes.get(e.child)
    const to = nodes.get(e.parent)
    if (!from || !to) continue
    let below = e.child
    for (let l = from.level - 1; l > to.level; l--) {
      const id = `way:${e.child}>${e.parent}@${l}`
      nodes.set(id, { ...node(id, '', '', false, true), level: l })
      e.via.push(id)
      above.set(below, [...(above.get(below) ?? []), id])
      below = id
    }
    above.set(below, [...(above.get(below) ?? []), e.parent])
  }

  const all = [...nodes.values()]
  const rows: HierarchyNode[][] = []
  const colOf = new Map<string, number>()
  const center = (id: string) => {
    const cols = (above.get(id) ?? []).flatMap((p) => (colOf.has(p) ? [colOf.get(p) as number] : []))
    return cols.length ? cols.reduce((a, b) => a + b, 0) / cols.length : Number.POSITIVE_INFINITY
  }
  const depth = Math.max(0, ...all.map((n) => n.level))
  for (let l = 0; l <= depth; l++) {
    const row = all.filter((n) => n.level === l)
    row.sort((a, b) => center(a.id) - center(b.id) || a.id.localeCompare(b.id))
    row.forEach((n, i) => {
      n.col = i
      colOf.set(n.id, i)
    })
    rows.push(row)
  }
  return { nodes: all, edges, rows }
}

export interface Placed extends HierarchyNode {
  x: number
  y: number
  w: number
}

export interface Point {
  x: number
  y: number
}

/** Where each slot sits, each row centered under the widest, and each line's points from the child's top up to the parent's bottom. */
export function layout(h: Hierarchy) {
  const widthOf = (n: HierarchyNode) => (n.waypoint ? WAY_W : NODE_W)
  const rowWidth = (row: HierarchyNode[]) => Math.max(0, row.reduce((sum, n) => sum + widthOf(n) + COL_GAP, -COL_GAP))
  const width = Math.max(NODE_W, ...h.rows.map(rowWidth))
  const placed = new Map<string, Placed>()
  for (const row of h.rows) {
    let x = (width - rowWidth(row)) / 2
    for (const n of row) {
      placed.set(n.id, { ...n, x, y: n.level * STEP_Y, w: widthOf(n) })
      x += widthOf(n) + COL_GAP
    }
  }
  const mid = (p: Placed) => p.x + p.w / 2
  const edges = h.edges.flatMap((e) => {
    const child = placed.get(e.child)
    const parent = placed.get(e.parent)
    if (!child || !parent) return []
    const points: Point[] = [{ x: mid(child), y: child.y }]
    for (const id of e.via) {
      const w = placed.get(id)
      if (w) points.push({ x: mid(w), y: w.y + NODE_H }, { x: mid(w), y: w.y })
    }
    points.push({ x: mid(parent), y: parent.y + NODE_H })
    return [{ ...e, points }]
  })
  return { placed, edges, width, height: Math.max(NODE_H, h.rows.length * STEP_Y - ROW_GAP) }
}

/** The path through points: a curve across each gap between rows, straight down through a row a waypoint passes. */
export function path(points: Point[]): string {
  let d = `M ${points[0].x} ${points[0].y}`
  for (let i = 1; i < points.length; i++) {
    const a = points[i - 1]
    const b = points[i]
    if (a.x === b.x && i % 2 === 0) {
      d += ` L ${b.x} ${b.y}`
      continue
    }
    const k = Math.max(24, (a.y - b.y) / 2)
    d += ` C ${a.x} ${a.y - k} ${b.x} ${b.y + k} ${b.x} ${b.y}`
  }
  return d
}
