import { useLayoutEffect, useRef, useState } from 'react'

/**
 * Motion for a Base UI dialog that is drawn only while it is wanted (a form,
 * a preview, Settings, Search). Base UI animates a change of open, not a
 * dialog that mounts already open, so this one mounts closed and opens before
 * the first paint: it scales in (motion.css). `close` plays the exit first,
 * then runs `then`, or `onClosed`, which takes the dialog away.
 *
 * Spread `root` on the Dialog and send every close through `close`.
 */
export function useDialogMotion(onClosed: () => void) {
  const [open, setOpen] = useState(false)
  const closed = useRef(onClosed)
  closed.current = onClosed
  // What runs once the exit has played: onClosed, or what close was given.
  const next = useRef<(() => void) | undefined>(undefined)
  useLayoutEffect(() => setOpen(true), [])
  // The same function on every render, so an effect may depend on it.
  const close = useRef((then?: () => void) => {
    next.current = then
    setOpen(false)
  }).current
  return {
    root: {
      open,
      onOpenChangeComplete: (isOpen: boolean) => {
        if (isOpen) return
        const then = next.current ?? closed.current
        next.current = undefined
        then()
      },
    },
    close,
  }
}
