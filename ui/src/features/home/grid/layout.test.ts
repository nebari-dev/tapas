import { describe, expect, it } from 'vitest'
import { append, compact, fit, gridHeight, overlaps, place, remove, rows, toCell, toPixels, toSpan, type Placed } from './layout'

const b = (id: string, x: number, y: number, w: number, h: number): Placed => ({ id, x, y, w, h })
const at = (blocks: Placed[]) => Object.fromEntries(blocks.map((p) => [p.id, [p.x, p.y, p.w, p.h]]))
const clean = (blocks: Placed[]) => blocks.every((p, i) => blocks.every((q, j) => i === j || !overlaps(p, q)))

describe('the grid', () => {
  it('knows when two blocks overlap, and that touching is not overlapping', () => {
    expect(overlaps(b('a', 0, 0, 6, 2), b('b', 5, 1, 6, 2))).toBe(true)
    expect(overlaps(b('a', 0, 0, 6, 2), b('b', 6, 0, 6, 2))).toBe(false)
    expect(overlaps(b('a', 0, 0, 6, 2), b('b', 0, 2, 6, 2))).toBe(false)
  })

  it.each([
    ['a block past the last column moves in', { x: 9, y: 0, w: 6, h: 2 }, undefined, { x: 6, y: 0, w: 6, h: 2 }],
    ['a block wider than the grid is the grid wide', { x: 3, y: 1, w: 20, h: 2 }, undefined, { x: 0, y: 1, w: 12, h: 2 }],
    ['a block before the first cell starts there', { x: -2, y: -3, w: 4, h: 2 }, undefined, { x: 0, y: 0, w: 4, h: 2 }],
    ['a block smaller than its least is its least', { x: 0, y: 0, w: 1, h: 1 }, { minW: 3, minH: 2 }, { x: 0, y: 0, w: 3, h: 2 }],
    ['a block taller than its most is its most', { x: 0, y: 0, w: 4, h: 30 }, { minW: 1, minH: 1, maxH: 8 }, { x: 0, y: 0, w: 4, h: 8 }],
    ['parts of a cell round to the nearest', { x: 1.4, y: 2.6, w: 3.5, h: 1.2 }, undefined, { x: 1, y: 3, w: 4, h: 1 }],
  ])('%s', (_, from, limits, want) => {
    expect(fit(from, limits)).toEqual(want)
  })

  it('lets blocks rise into the room above them, each as far as it can', () => {
    const got = compact([b('a', 0, 3, 12, 2), b('b', 0, 9, 6, 2), b('c', 6, 7, 6, 1)])
    expect(at(got)).toEqual({ a: [0, 0, 12, 2], b: [0, 2, 6, 2], c: [6, 2, 6, 1] })
  })

  it('separates blocks that a stored layout left overlapping', () => {
    const got = compact([b('a', 0, 0, 12, 4), b('b', 0, 2, 12, 4)])
    expect(clean(got)).toBe(true)
    expect(at(got)).toEqual({ a: [0, 0, 12, 4], b: [0, 4, 12, 4] })
  })

  it('moves a block down past its neighbor, which rises into its place', () => {
    const start = [b('hero', 0, 0, 12, 4), b('today', 0, 4, 12, 6), b('apps', 0, 10, 12, 4)]
    const got = place(start, 'hero', { x: 0, y: 7, w: 12, h: 4 })
    expect(at(got)).toEqual({ today: [0, 0, 12, 6], hero: [0, 6, 12, 4], apps: [0, 10, 12, 4] })
    expect(got.map((p) => p.id)).toEqual(['hero', 'today', 'apps'])
  })

  it('keeps a held block on its row while it has not passed the middle of its neighbor', () => {
    const start = [b('hero', 0, 0, 12, 4), b('today', 0, 4, 12, 6)]
    expect(at(place(start, 'hero', { x: 0, y: 1, w: 12, h: 4 }))).toEqual({ hero: [0, 0, 12, 4], today: [0, 4, 12, 6] })
  })

  it('puts a block beside another when both fit the row', () => {
    const start = [b('a', 0, 0, 12, 4), b('b', 0, 4, 12, 4)]
    const narrow = place(start, 'a', { x: 0, y: 0, w: 6, h: 4 })
    const got = place(narrow, 'b', { x: 6, y: 0, w: 6, h: 4 })
    expect(at(got)).toEqual({ a: [0, 0, 6, 4], b: [6, 0, 6, 4] })
  })

  it('pushes down the blocks a widened block reaches, and the ones under those', () => {
    const start = [b('a', 0, 0, 6, 4), b('b', 6, 0, 6, 4), b('c', 6, 4, 6, 2)]
    const got = place(start, 'a', { x: 0, y: 0, w: 9, h: 4 })
    expect(at(got)).toEqual({ a: [0, 0, 9, 4], b: [6, 4, 6, 4], c: [6, 8, 6, 2] })
    expect(clean(got)).toBe(true)
  })

  it('keeps a resized block within its limits and the grid', () => {
    const got = place([b('a', 8, 0, 4, 4)], 'a', { x: 8, y: 0, w: 9, h: 0 }, { minW: 3, minH: 2 })
    expect(at(got)).toEqual({ a: [3, 0, 9, 2] })
  })

  it('never leaves two blocks overlapping, wherever a block is dropped', () => {
    const start = [b('a', 0, 0, 12, 3), b('b', 0, 3, 4, 5), b('c', 4, 3, 8, 2), b('d', 4, 5, 4, 3), b('e', 8, 5, 4, 6), b('f', 0, 11, 12, 2)]
    for (const p of start) {
      for (let y = 0; y < 14; y += 3) {
        for (let x = 0; x < 12; x += 2) {
          const got = place(start, p.id, { x, y, w: p.w, h: p.h })
          expect(clean(got), `${p.id} to ${x},${y}`).toBe(true)
          expect(got.every((q) => q.x >= 0 && q.x + q.w <= 12 && q.y >= 0)).toBe(true)
        }
      }
    }
  })

  it('answers the layout as it was for a block it does not hold', () => {
    const start = [b('a', 0, 0, 12, 3)]
    expect(place(start, 'nope', { x: 0, y: 0, w: 1, h: 1 })).toBe(start)
  })

  it('closes up after a removed block, and adds a new one under the rest', () => {
    const start = [b('a', 0, 0, 12, 3), b('b', 0, 3, 12, 2), b('c', 0, 5, 12, 2)]
    expect(at(remove(start, 'b'))).toEqual({ a: [0, 0, 12, 3], c: [0, 3, 12, 2] })
    expect(at(append(start, b('new', 5, 0, 6, 4))).new).toEqual([0, 7, 6, 4])
    expect(rows(start)).toBe(7)
  })

  it('turns cells into pixels and back', () => {
    // 12 columns of 80px with 20px between them.
    const m = { width: 12 * 80 + 11 * 20, row: 30, gap: 20 }
    expect(toPixels({ x: 3, y: 2, w: 6, h: 4 }, m)).toEqual({ left: 300, top: 100, width: 580, height: 180 })
    expect(toCell(310, 88, m)).toEqual({ x: 3, y: 2 })
    expect(toCell(349, 126, m)).toEqual({ x: 3, y: 3 })
    expect(toSpan(580, 180, m)).toEqual({ w: 6, h: 4 })
    expect(toSpan(640, 150, m)).toEqual({ w: 7, h: 3 })
    expect(gridHeight(4, m)).toBe(180)
    expect(gridHeight(0, m)).toBe(0)
  })
})
