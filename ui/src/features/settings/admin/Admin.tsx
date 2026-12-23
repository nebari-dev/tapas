import { useEffect, useRef } from 'react'
import { Navigate, NavLink, Outlet, useLocation } from 'react-router'
import { Banner } from '../../../components/Banner'
import { PartIcon } from '../../../components/Section'
import { useMe, useServerInfo } from '../../../lib/queries'
import { useGapStatus } from '../../gaps/queries'
import { useAdminPlaces } from '../sections'
import { useAuditAccess, useIsAdmin } from './queries'

/**
 * Admin: the platform's settings, for platform admins, as a page of its own
 * with one tab per subject. A person's own settings are in the Settings
 * dialog instead. Someone who is not an admin has only the pages they may
 * read, each titled by its own name and with no Admin tabs: Audit for whom the
 * audit route admits, Feedback for a reviewer of gap reports. Anyone else who
 * opens the Audit page by its address is told why they may not read it.
 */
export function Admin() {
  const me = useMe().data
  const admin = useIsAdmin()
  const tabs = useAdminPlaces()
  const info = useServerInfo()
  const audit = info.data?.audit === true
  const access = useAuditAccess()
  const gaps = useGapStatus()
  const nav = useRef<HTMLElement>(null)
  const { pathname } = useLocation()
  const onAudit = /^\/admin\/audit\/?$/.test(pathname)
  // On a narrow screen the tabs scroll sideways: keep the open one in view.
  // Chrome's scrollIntoView returns a promise, which an effect must not return.
  useEffect(() => {
    nav.current?.querySelector('a.active')?.scrollIntoView?.({ block: 'nearest', inline: 'nearest' })
  }, [pathname, tabs.length])
  const panel = (
    // Keyed by the path, so each tab's page fades in (motion.css).
    <div key={pathname} className="page-panel">
      <Outlet />
    </div>
  )
  const open = tabs.find((t) => pathname === `/admin/${t.slug}` || pathname.startsWith(`/admin/${t.slug}/`))
  // What someone who is not an admin may read is not known yet: too early to say Admin is not for them.
  // Only until the first answer: a request that fails is taken as the page off.
  const settling = [info, gaps].some((q) => q.isPending && q.failureCount === 0)
  let body
  if (!me) body = null
  else if (!admin && settling) body = null
  // A page they have, or the Audit page saying why it is not for them: no tabs to choose from.
  else if (!admin && (open || (onAudit && audit))) body = panel
  else if (!admin && tabs.length > 0 && !(audit && access.isPending)) body = <Navigate to={`/admin/${tabs[0].slug}`} replace />
  else if (!admin) {
    // Not answered yet: too early to say Admin is not for them.
    body = audit && access.isPending ? null : (
      <Banner tone="info" title="This area is for platform admins.">
        Your own settings are under Settings, in the menu at your name.
      </Banner>
    )
  } else
    body = (
      <>
        <nav ref={nav} className="tablist subnav" aria-label="Admin sections">
          {tabs.map((t) => (
            <NavLink key={t.slug} to={`/admin/${t.slug}`}>
              <PartIcon part={t.icon} size={16} />
              {t.label}
            </NavLink>
          ))}
        </nav>
        {panel}
      </>
    )
  return (
    <>
      <h1>{admin || !me || settling ? 'Admin' : (open?.label ?? (onAudit && audit ? 'Audit' : 'Admin'))}</h1>
      {body}
    </>
  )
}
