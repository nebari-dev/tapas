import type { LucideIcon } from 'lucide-react'
import { useEffect, useId, useRef, useState, type ReactNode } from 'react'
import { problemText } from '../lib/http'
import { Button } from './Button'

/**
 * A row or card that asks before it acts: `ask` shows the question in place
 * of the button that asked, `cancel` takes it away and gives that button the
 * focus back, `close` takes it away after the action ran.
 */
export function useAsking() {
  const [asking, setAsking] = useState(false)
  const trigger = useRef<HTMLButtonElement>(null)
  // The button is not drawn while the question is: focus it once it is back.
  const refocus = useRef(false)
  useEffect(() => {
    if (asking || !refocus.current) return
    refocus.current = false
    trigger.current?.focus()
  }, [asking])
  return {
    asking,
    trigger,
    ask: () => setAsking(true),
    cancel: () => {
      refocus.current = true
      setAsking(false)
    },
    close: () => setAsking(false),
  }
}

/**
 * A confirmation inside the row or card that asked, for places that are
 * already in a dialog (Settings), where Confirm would open a second one over
 * it. Cancel is focused first; Escape cancels and goes no further, so the
 * dialog around it stays open.
 */
export function InlineConfirm(props: {
  title: ReactNode
  body: string
  /** More of what the choice means, under the body (read with it by a screen reader). */
  details?: ReactNode
  confirm: string
  /** The cancel button's label; default Cancel. */
  cancel?: string
  icon: LucideIcon
  danger?: boolean
  busy: boolean
  /** Why the confirm button is off, and what fixes it, shown next to it; it is off while set. */
  blocked?: ReactNode
  error?: unknown
  onConfirm: () => void
  onCancel: () => void
}) {
  const ids = { title: useId(), body: useId(), details: useId() }
  const cancel = useRef<HTMLButtonElement>(null)
  const onCancel = useRef(props.onCancel)
  onCancel.current = props.onCancel
  useEffect(() => {
    cancel.current?.focus()
    // On the window, before anything else hears it: a dialog underneath closes on the same key.
    const onKey = (e: KeyboardEvent) => {
      if (e.code !== 'Escape') return
      e.stopPropagation()
      onCancel.current()
    }
    window.addEventListener('keydown', onKey, true)
    return () => window.removeEventListener('keydown', onKey, true)
  }, [])
  return (
    <div
      className={props.danger ? 'inline-confirm danger' : 'inline-confirm'}
      role="alertdialog"
      aria-labelledby={ids.title}
      aria-describedby={props.details ? `${ids.body} ${ids.details}` : ids.body}
    >
      <div className="inline-confirm-text">
        <b id={ids.title}>{props.title}</b>
        <p id={ids.body} className="tight muted small">
          {props.body}
        </p>
        {props.details && (
          <div id={ids.details} className="tight muted small">
            {props.details}
          </div>
        )}
        {props.blocked && <span className="muted small">{props.blocked}</span>}
        {props.error ? <span className="errmsg">{problemText(props.error)}</span> : null}
      </div>
      <div className="row inline-confirm-act">
        <Button ref={cancel} size="sm" onClick={props.onCancel}>
          {props.cancel ?? 'Cancel'}
        </Button>
        <Button size="sm" variant={props.danger ? 'danger' : 'primary'} icon={props.icon} disabled={props.busy || !!props.blocked} onClick={props.onConfirm}>
          {props.confirm}
        </Button>
      </div>
    </div>
  )
}
