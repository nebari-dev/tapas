// A person's arrangement of Home: its blocks, where each sits on the grid
// and how each is set. The standard arrangement is here; one the person
// saved comes from GET /api/home, and is read with fromSaved so that
// whatever was stored draws.
import type { HomeBlock as SavedBlock, HomeLayout as SavedLayout } from '../../api'
import { BLOCK_TYPES, blockType, settingsOf, type Settings } from './blockTypes'
import { append, compact, fit, type Placed } from './grid/layout'

export interface HomeBlock extends Placed {
  type: string
  settings: Settings
}

/** The most blocks a layout may hold (the gateway's home.MaxBlocks). */
export const MAX_BLOCKS = 24

/** The layout version this web UI writes (the gateway's home.Version). */
export const VERSION = 1

const standard = (type: string, y: number): HomeBlock => {
  const def = blockType(type)!
  return { id: type, type, x: 0, y, ...def.size, settings: { ...def.defaults } }
}

/** Home as everyone starts with it: the greeting, today, updates and recent apps, each the full width. */
export function standardLayout(): HomeBlock[] {
  let y = 0
  return ['hero', 'today', 'updates', 'recent-apps'].map((type) => {
    const b = standard(type, y)
    y += b.h
    return b
  })
}

/**
 * A saved layout as blocks to draw: each inside the grid and within its
 * type's limits, with settings its type understands, none overlapping. A
 * block of a type this web UI does not know keeps its place and settings,
 * and draws as a block that is not available.
 */
export function fromSaved(saved: SavedLayout): HomeBlock[] {
  const seen = new Set<string>()
  const blocks = (saved.blocks ?? [])
    .filter((b) => !seen.has(b.id) && seen.add(b.id))
    .slice(0, MAX_BLOCKS)
    .map((b): HomeBlock => {
      const def = blockType(b.type)
      return { id: b.id, type: b.type, ...fit(b, def?.limits), settings: def ? settingsOf(def, b.settings) : ((b.settings ?? {}) as Settings) }
    })
  return compact(blocks)
}

/** The layout as PUT /api/home takes it. */
export function toSaved(blocks: HomeBlock[]): SavedLayout {
  return {
    version: VERSION,
    blocks: blocks.map(({ id, type, x, y, w, h, settings }): SavedBlock => ({ id, type, x, y, w, h, settings })),
  }
}

/** Whether two layouts are the same arrangement, whatever order they list their blocks in. */
export function sameLayout(a: HomeBlock[], b: HomeBlock[]): boolean {
  const key = (blocks: HomeBlock[]) => JSON.stringify([...blocks].sort((p, q) => p.id.localeCompare(q.id)).map((p) => [p.id, p.type, p.x, p.y, p.w, p.h, Object.entries(p.settings).sort()]))
  return key(a) === key(b)
}

/** The types a person may add now: all that Home may hold many of, and the others while it holds none. */
export function addable(blocks: HomeBlock[]) {
  if (blocks.length >= MAX_BLOCKS) return []
  return BLOCK_TYPES.filter((t) => t.many || !blocks.some((b) => b.type === t.type))
}

/** The layout with a new block of type under the rest, and that block's id. */
export function withNew(blocks: HomeBlock[], type: string): { blocks: HomeBlock[]; id: string } | undefined {
  const def = blockType(type)
  if (!def || blocks.length >= MAX_BLOCKS) return undefined
  let n = 1
  let id = type
  while (blocks.some((b) => b.id === id)) id = `${type}-${++n}`
  return { blocks: append(blocks, { id, type, x: 0, y: 0, ...def.size, settings: { ...def.defaults } }), id }
}

/** The layout with a copy of block id under the rest, set as it is, and the copy's id. */
export function withCopy(blocks: HomeBlock[], id: string): { blocks: HomeBlock[]; id: string } | undefined {
  const from = blocks.find((b) => b.id === id)
  if (!from || !blockType(from.type)?.many || blocks.length >= MAX_BLOCKS) return undefined
  let n = 1
  let copy = from.type
  while (blocks.some((b) => b.id === copy)) copy = `${from.type}-${++n}`
  return { blocks: append(blocks, { ...from, id: copy, settings: { ...from.settings } }), id: copy }
}
