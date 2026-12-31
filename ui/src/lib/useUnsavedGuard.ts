import { useEffect, useRef } from 'react'

/** Whether a click on a link takes this tab elsewhere, rather than opening another tab or saving a file. */
function leavesTab(e: MouseEvent, a: HTMLAnchorElement): boolean {
  if (e.metaKey || e.ctrlKey || e.shiftKey || e.altKey) return false
  return !a.hasAttribute('download') && (a.target === '' || a.target === '_self')
}

/**
 * Asks before leaving the page (reload, close, or a link) while there are
 * unsaved changes. stays says which paths on this site keep them, such as a
 * dialog drawn over the page: a link to one does not ask.
 */
export function useUnsavedGuard(dirty: boolean, stays: (pathname: string) => boolean) {
  const keeps = useRef(stays)
  useEffect(() => {
    keeps.current = stays
  })
  useEffect(() => {
    if (!dirty) return
    const unload = (e: BeforeUnloadEvent) => {
      e.preventDefault()
      e.returnValue = ''
    }
    const click = (e: MouseEvent) => {
      const a = e.target instanceof Element ? e.target.closest<HTMLAnchorElement>('a[href]') : null
      if (!a || !leavesTab(e, a)) return
      if (a.origin === window.location.origin && keeps.current(a.pathname)) return
      if (!window.confirm('Leave without saving your changes?')) {
        e.preventDefault()
        e.stopPropagation()
      }
    }
    window.addEventListener('beforeunload', unload)
    document.addEventListener('click', click, true)
    return () => {
      window.removeEventListener('beforeunload', unload)
      document.removeEventListener('click', click, true)
    }
  }, [dirty])
}
