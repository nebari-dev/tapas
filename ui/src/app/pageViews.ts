import { useEffect } from 'react'
import { useLocation } from 'react-router'
import { sendPageView } from '../lib/analytics'

/** How long an address must stay to count, so one that only leads on to another does not. */
const SETTLE_MS = 300

/** Counts each page opened, by the name pageOf gives its path. A change of the query alone is the same page. */
export function usePageViews(pageOf: (pathname: string) => string): void {
  const { pathname } = useLocation()
  useEffect(() => {
    const timer = setTimeout(() => void sendPageView(pageOf(pathname)), SETTLE_MS)
    return () => clearTimeout(timer)
  }, [pathname, pageOf])
}
