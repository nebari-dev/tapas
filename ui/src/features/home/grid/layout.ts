// Home's grid: blocks on COLUMNS columns and as many rows as they need, and
// the arithmetic of moving one. Nothing here touches the page: Grid.tsx
// draws what these functions answer.
//
// Blocks never overlap. A block that is moved or resized keeps the place it
// was given, the blocks in its way move down, and then every block rises as
// far as it can, so the grid has no holes a person did not make with a
// taller neighbor: what Grafana and most dashboards do.

export const COLUMNS = 12

/** A block's place: its column and row, from 0, and how many of each it spans. */
export interface Rect {
  x: number
  y: number
  w: number
  h: number
}

/** A block as a layout holds it. */
export interface Placed extends Rect {
  id: string
}

/** The smallest and largest a block may be made. */
export interface Limits {
  minW: number
  minH: number
  maxH?: number
}

export const MAX_ROWS = 400

export function overlaps(a: Rect, b: Rect): boolean {
  return a.x < b.x + b.w && b.x < a.x + a.w && a.y < b.y + b.h && b.y < a.y + a.h
}

/** r kept inside the grid and within limits. */
export function fit(r: Rect, limits: Limits = { minW: 1, minH: 1 }): Rect {
  const w = Math.min(COLUMNS, Math.max(limits.minW, Math.round(r.w)))
  const h = Math.min(limits.maxH ?? MAX_ROWS, Math.max(limits.minH, Math.round(r.h)))
  const x = Math.min(COLUMNS - w, Math.max(0, Math.round(r.x)))
  const y = Math.min(MAX_ROWS, Math.max(0, Math.round(r.y)))
  return { x, y, w, h }
}

const byPlace = (a: Placed, b: Placed) => a.y - b.y || a.x - b.x

/** How many rows the blocks take. */
export function rows(blocks: Rect[]): number {
  return blocks.reduce((n, b) => Math.max(n, b.y + b.h), 0)
}

/**
 * Every block as high as it can go without passing through another, taken
 * from the top row down. first, when given, goes before a block that starts
 * on its row, so the block a person holds keeps its place against it.
 */
export function compact<T extends Placed>(blocks: T[], first?: string): T[] {
  const order = [...blocks].sort((a, b) => a.y - b.y || (a.id === first ? -1 : b.id === first ? 1 : 0) || a.x - b.x)
  const done: T[] = []
  for (const b of order) {
    let y = b.y
    while (y > 0 && !done.some((d) => overlaps({ ...b, y: y - 1 }, d))) y--
    // Never inside a block already placed: a layout read from storage may overlap.
    while (done.some((d) => overlaps({ ...b, y }, d))) y++
    done.push(y === b.y ? b : { ...b, y })
  }
  const at = new Map(done.map((b) => [b.id, b]))
  return blocks.map((b) => at.get(b.id) as T)
}

/**
 * The layout with block id at to. A block in its way steps above it when
 * there is room there (so a block dragged down past a neighbor changes
 * places with it), and otherwise moves down, pushing what is under it. Then
 * everything rises. Answers the blocks unchanged when id is not one of them.
 */
export function place<T extends Placed>(blocks: T[], id: string, to: Rect, limits?: Limits): T[] {
  const moving = blocks.find((b) => b.id === id)
  if (!moving) return blocks
  const moved = { ...moving, ...fit(to, limits) }
  // Top to bottom, so a pushed block pushes the ones under it in turn.
  const rest = blocks.filter((b) => b.id !== id).sort(byPlace)
  const settled: Placed[] = [moved]
  const hits = (r: Rect) => settled.find((s) => overlaps(r, s))
  for (const b of rest) {
    let y = b.y
    if (overlaps(b, moved)) {
      const above = Math.max(moved.y - b.h, 0)
      if (!hits({ ...b, y: above })) y = above
    }
    for (let hit = hits({ ...b, y }); hit; hit = hits({ ...b, y })) y = hit.y + hit.h
    settled.push(y === b.y ? b : { ...b, y })
  }
  const at = new Map(compact(settled, id).map((b) => [b.id, b]))
  return blocks.map((b) => at.get(b.id) as T)
}

/** The layout without block id, closed up. */
export function remove<T extends Placed>(blocks: T[], id: string): T[] {
  return compact(blocks.filter((b) => b.id !== id))
}

/** The layout with a new block under everything else. */
export function append<T extends Placed>(blocks: T[], block: T): T[] {
  return compact([...blocks, { ...block, ...fit({ ...block, x: 0, y: rows(blocks) }) }])
}

/** Pixels of the grid: a column's width for the grid's width, and a row's height. */
export interface Metrics {
  width: number
  row: number
  gap: number
}

export const colWidth = (m: Metrics) => (m.width - m.gap * (COLUMNS - 1)) / COLUMNS

/** Where a block is drawn, in pixels from the grid's top left. */
export function toPixels(r: Rect, m: Metrics): { left: number; top: number; width: number; height: number } {
  const col = colWidth(m)
  return {
    left: r.x * (col + m.gap),
    top: r.y * (m.row + m.gap),
    width: r.w * col + (r.w - 1) * m.gap,
    height: r.h * m.row + (r.h - 1) * m.gap,
  }
}

/** The cell nearest a point in pixels, for a block dragged to left, top. */
export function toCell(left: number, top: number, m: Metrics): { x: number; y: number } {
  return { x: Math.round(left / (colWidth(m) + m.gap)), y: Math.round(top / (m.row + m.gap)) }
}

/** The span nearest a size in pixels, for a block resized to width, height. */
export function toSpan(width: number, height: number, m: Metrics): { w: number; h: number } {
  return { w: Math.round((width + m.gap) / (colWidth(m) + m.gap)), h: Math.round((height + m.gap) / (m.row + m.gap)) }
}

/** The grid's height in pixels for that many rows. */
export const gridHeight = (n: number, m: Metrics) => (n === 0 ? 0 : n * m.row + (n - 1) * m.gap)
