import { useEffect, useRef } from 'react'
import { Navigate, NavLink, Outlet, useLocation } from 'react-router'
import { Banner } from '../../../components/Banner'
import { PartIcon } from '../../../components/Section'
import { useMe, useServerInfo } from '../../../lib/queries'
import { useAdminPlaces } from '../sections'
import { useAuditAccess, useIsAdmin } from './queries'

/**
 * Admin: the platform's settings, for platform admins, as a page of its own
 * with one tab per subject. A person's own settings are in the Settings
 * dialog instead. Someone the audit route admits, who is not an admin, has
 * the Audit tab alone; anyone else who opens the Audit page by its address
 * is told why they may not read it.
 */
export function Admin() {
  const me = useMe().data
  const admin = useIsAdmin()
  const tabs = useAdminPlaces()
  const audit = useServerInfo().data?.audit === true
  const access = useAuditAccess()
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
  let body
  if (!me) body = null
  else if (!admin && tabs.length > 0 && !onAudit) body = <Navigate to="/admin/audit" replace />
  else if (!admin && tabs.length === 0 && onAudit && audit) body = panel // The Audit page says why it is not for them.
  else if (!admin && tabs.length === 0) {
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
      <h1>Admin</h1>
      {body}
    </>
  )
}
