// Home's grid, drawn. Blocks sit where the layout puts them (layout.ts) and
// glide when it changes. While Home is arranged, a block is picked up
// anywhere on its face and dragged, pulled by an edge or a corner to resize,
// or moved with the keyboard: arrow keys move a focused block a cell, and
// with Shift resize it. The block follows the pointer exactly; a marker
// shows the cells it will take, and the blocks in its way move out of them
// as it goes. Escape puts everything back.
//
// On a narrow page the blocks stack in reading order at their own heights,
// and are not arranged: there is one column to arrange them in.
import { GripVertical, Settings2, Trash2 } from 'lucide-react'
import { type CSSProperties, type KeyboardEvent, type PointerEvent as ReactPointerEvent, type ReactNode, useCallback, useEffect, useLayoutEffect, useRef, useState } from 'react'
import { COLUMNS, colWidth, gridHeight, type Limits, type Metrics, type Placed, place, type Rect, rows, toCell, toPixels, toSpan } from './layout'

/** A row's height and the space between cells, in pixels. */
export const ROW = 24
export const GAP = 24
/**
 * Below this width the blocks stack. It is the width under which a block lays itself out as on a narrow page
 * (the cell container rules in pages.css), where the heights of the standard layout no longer hold what is in them.
 */
export const STACK_BELOW = 840

type Edge = 'e' | 's' | 'se'
interface Pixels {
  left: number
  top: number
  width: number
  height: number
}

interface Drag<T> {
  id: string
  /** Moving the block, or resizing it by an edge. */
  edge?: Edge
  pointer: number
  startX: number
  startY: number
  scrollY: number
  from: Pixels
  at: Pixels
  /** The layout as it will be if the block is let go now. */
  preview: T[]
}

export interface GridProps<T extends Placed> {
  blocks: T[]
  editing: boolean
  /** What a block is called, for its controls. */
  nameOf: (block: T) => string
  limitsOf: (block: T) => Limits
  render: (block: T) => ReactNode
  onChange: (blocks: T[]) => void
  onSettings: (id: string) => void
  onRemove: (id: string) => void
  /** A block just added: it pops in and is scrolled to. */
  fresh?: string
  /** A class of the block's own on its cell, for how it is set to look. */
  classOf?: (block: T) => string
  /** The block whose settings are open, drawn as the one picked. */
  selected?: string
  /** Called with whether the blocks are stacked, when that changes. */
  onStacked?: (stacked: boolean) => void
}

const STEP: Record<string, [number, number]> = { ArrowLeft: [-1, 0], ArrowRight: [1, 0], ArrowUp: [0, -1], ArrowDown: [0, 1] }

const sameRect = (a: Rect, b: Rect) => a.x === b.x && a.y === b.y && a.w === b.w && a.h === b.h

/** How far the page scrolls each frame while a block is held near its top or bottom edge. */
const EDGE = 72
const SPEED = 14

export function Grid<T extends Placed>({ blocks, editing, nameOf, limitsOf, render, onChange, onSettings, onRemove, fresh, selected, classOf, onStacked }: GridProps<T>) {
  const box = useRef<HTMLDivElement>(null)
  const [width, setWidth] = useState(0)
  const [drag, setDragState] = useState<Drag<T>>()
  // The block in hand, as the pointer's handlers see it: a move can come before the draw that follows the press.
  const hand = useRef<Drag<T> | undefined>(undefined)
  const setDrag = useCallback((d: Drag<T> | undefined) => {
    hand.current = d
    setDragState(d)
  }, [])
  const [said, setSaid] = useState('')
  // The last pointer position, for the frames that scroll the page under a held block.
  const pointer = useRef({ x: 0, y: 0 })

  useLayoutEffect(() => {
    const el = box.current
    if (!el) return
    setWidth(el.clientWidth)
    if (typeof ResizeObserver === 'undefined') return
    const seen = new ResizeObserver(() => setWidth(el.clientWidth))
    seen.observe(el)
    return () => seen.disconnect()
  }, [])

  const stacked = width < STACK_BELOW
  useEffect(() => onStacked?.(stacked), [stacked, onStacked])

  const m: Metrics = { width, row: ROW, gap: GAP }
  const shown = drag?.preview ?? blocks

  /** Where the held block is for the pointer at x, y, and the layout that follows. */
  const track = useCallback(
    (d: Drag<T>, x: number, y: number): Drag<T> => {
      const block = blocks.find((b) => b.id === d.id)
      if (!block) return d
      const dx = x - d.startX
      const dy = y - d.startY + (window.scrollY - d.scrollY)
      const limits = limitsOf(block)
      let at: Pixels
      let to: Rect
      if (!d.edge) {
        at = { ...d.from, left: Math.min(Math.max(d.from.left + dx, -GAP), width - d.from.width + GAP), top: Math.max(d.from.top + dy, -GAP) }
        to = { ...block, ...toCell(at.left, at.top, m) }
      } else {
        const least = toPixels({ x: 0, y: 0, w: limits.minW, h: limits.minH }, m)
        at = {
          ...d.from,
          width: d.edge === 's' ? d.from.width : Math.min(Math.max(d.from.width + dx, least.width), width - d.from.left),
          height: d.edge === 'e' ? d.from.height : Math.max(d.from.height + dy, least.height),
        }
        to = { ...block, ...toSpan(at.width, at.height, m) }
      }
      const was = d.preview.find((b) => b.id === d.id)
      const next = place(blocks, d.id, to, limits)
      const now = next.find((b) => b.id === d.id)
      return { ...d, at, preview: was && now && sameRect(was, now) ? d.preview : next }
    },
    // m is made of width alone.
    // eslint-disable-next-line react-hooks/exhaustive-deps
    [blocks, limitsOf, width],
  )

  const begin = (e: ReactPointerEvent<HTMLElement>, block: T, edge?: Edge) => {
    if (!editing || e.button !== 0) return
    e.preventDefault()
    e.currentTarget.setPointerCapture(e.pointerId)
    pointer.current = { x: e.clientX, y: e.clientY }
    const from = toPixels(block, m)
    setDrag({ id: block.id, edge, pointer: e.pointerId, startX: e.clientX, startY: e.clientY, scrollY: window.scrollY, from, at: from, preview: blocks })
  }

  const move = (e: ReactPointerEvent<HTMLElement>) => {
    const d = hand.current
    if (!d || e.pointerId !== d.pointer) return
    pointer.current = { x: e.clientX, y: e.clientY }
    setDrag(track(d, e.clientX, e.clientY))
  }

  const end = (e: ReactPointerEvent<HTMLElement>, keep: boolean) => {
    const d = hand.current
    if (!d || e.pointerId !== d.pointer) return
    // Where the pointer is let go counts, even with no move since the last one seen.
    const last = keep ? track(d, e.clientX, e.clientY).preview : blocks
    if (last !== blocks) onChange(last)
    setDrag(undefined)
  }

  // A block held near the top or bottom of the window scrolls the page, and keeps its place under the pointer.
  const held = drag !== undefined
  const latest = useRef(track)
  latest.current = track
  useEffect(() => {
    if (!held) return
    let frame = 0
    const tick = () => {
      const { x, y } = pointer.current
      const by = y < EDGE ? -SPEED : y > window.innerHeight - EDGE ? SPEED : 0
      if (by !== 0) {
        const before = window.scrollY
        window.scrollBy(0, by)
        const d = hand.current
        if (d && window.scrollY !== before) setDrag(latest.current(d, x, y))
      }
      frame = requestAnimationFrame(tick)
    }
    frame = requestAnimationFrame(tick)
    const onKey = (e: globalThis.KeyboardEvent) => {
      if (e.key !== 'Escape') return
      e.stopPropagation()
      setDrag(undefined)
    }
    window.addEventListener('keydown', onKey, true)
    return () => {
      cancelAnimationFrame(frame)
      window.removeEventListener('keydown', onKey, true)
    }
  }, [held, setDrag])

  const onKeyDown = (e: KeyboardEvent<HTMLElement>, block: T) => {
    const step = STEP[e.key]
    if (!step || drag) return
    e.preventDefault()
    const [dx, dy] = step
    const to: Rect = e.shiftKey ? { ...block, w: block.w + dx, h: block.h + dy } : { ...block, x: block.x + dx, y: block.y + dy }
    const next = place(blocks, block.id, to, limitsOf(block))
    const now = next.find((b) => b.id === block.id)
    if (!now || sameRect(now, block)) return
    onChange(next)
    setSaid(`${nameOf(block)}: column ${now.x + 1}, row ${now.y + 1}, ${now.w} wide, ${now.h} tall.`)
  }

  // A new block is brought into view once it is drawn.
  useEffect(() => {
    if (!fresh) return
    const el = box.current?.querySelector<HTMLElement>(`[data-block="${CSS.escape(fresh)}"]`)
    el?.scrollIntoView?.({ block: 'center', behavior: 'smooth' })
  }, [fresh])

  if (stacked) {
    const ordered = [...blocks].sort((a, b) => a.y - b.y || a.x - b.x)
    return (
      <div ref={box} className="home-grid stacked">
        {ordered.map((b) => (
          <div key={b.id} className={`home-cell ${classOf?.(b) ?? ''}`} data-block={b.id} style={{ '--cell-h': `${gridHeight(b.h, m)}px` } as CSSProperties}>
            <div className="home-cell-body">{render(b)}</div>
          </div>
        ))}
      </div>
    )
  }

  const target = drag && shown.find((b) => b.id === drag.id)
  const style = { height: gridHeight(rows(shown), m), '--col': `${colWidth(m)}px`, '--gap': `${GAP}px`, '--row': `${ROW}px` } as CSSProperties
  return (
    <div ref={box} className={`home-grid${editing ? ' editing' : ''}${drag ? ' holding' : ''}`} style={style} data-columns={COLUMNS}>
      {target && <div className="home-drop" style={boxStyle(toPixels(target, m))} aria-hidden="true" />}
      {blocks.map((block) => {
        const now = shown.find((b) => b.id === block.id) ?? block
        const mine = drag?.id === block.id
        const px = mine ? drag.at : toPixels(now, m)
        const name = nameOf(block)
        return (
          <div
            key={block.id}
            className={`home-cell${mine ? (drag.edge ? ' sizing' : ' dragging') : ''}${fresh === block.id ? ' fresh' : ''}${selected === block.id ? ' selected' : ''} ${classOf?.(block) ?? ''}`}
            data-block={block.id}
            style={boxStyle(px)}
          >
            {/* Not live while Home is arranged: a click picks the block up, and a frame takes no pointer. */}
            <div className="home-cell-body" inert={editing}>
              {render(block)}
            </div>
            {editing && (
              <>
                <button
                  type="button"
                  className="home-cell-grab"
                  aria-label={`Move ${name}`}
                  aria-description="Drag to move. Arrow keys move it one cell, and with Shift resize it."
                  onPointerDown={(e) => begin(e, block)}
                  onPointerMove={move}
                  onPointerUp={(e) => end(e, true)}
                  onPointerCancel={(e) => end(e, false)}
                  onKeyDown={(e) => onKeyDown(e, block)}
                />
                <div className="home-cell-bar">
                  <span className="home-cell-name">
                    <GripVertical size={14} aria-hidden="true" />
                    {name}
                  </span>
                  <button type="button" className="home-cell-btn" aria-label={`${name} settings`} aria-expanded={selected === block.id} title="Settings" onClick={() => onSettings(block.id)}>
                    <Settings2 size={14} aria-hidden="true" />
                  </button>
                  <button type="button" className="home-cell-btn danger" aria-label={`Remove ${name}`} title="Remove" onClick={() => onRemove(block.id)}>
                    <Trash2 size={14} aria-hidden="true" />
                  </button>
                </div>
                {(['e', 's', 'se'] as const).map((edge) => (
                  <span
                    key={edge}
                    className={`home-cell-size ${edge}`}
                    aria-hidden="true"
                    onPointerDown={(e) => begin(e, block, edge)}
                    onPointerMove={move}
                    onPointerUp={(e) => end(e, true)}
                    onPointerCancel={(e) => end(e, false)}
                  />
                ))}
                {mine && (
                  <span className="home-cell-dims" aria-hidden="true">
                    {now.w} × {now.h}
                  </span>
                )}
              </>
            )}
          </div>
        )
      })}
      <span className="sr-only" role="status">
        {said}
      </span>
    </div>
  )
}

function boxStyle(px: Pixels): CSSProperties {
  return { transform: `translate3d(${px.left}px, ${px.top}px, 0)`, width: px.width, height: px.height }
}
