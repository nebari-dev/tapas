import { useEffect, useRef } from 'react'
import { NavLink, Outlet, useLocation } from 'react-router'
import { Banner } from '../../../components/Banner'
import { PartIcon } from '../../../components/Section'
import { useMe } from '../../../lib/queries'
import { useAdminPlaces } from '../sections'
import { useIsAdmin } from './queries'

/**
 * Admin: the platform's settings, for platform admins, as a page of its own
 * with one tab per subject. A person's own settings are in the Settings
 * dialog instead.
 */
export function Admin() {
  const me = useMe().data
  const admin = useIsAdmin()
  const tabs = useAdminPlaces()
  const nav = useRef<HTMLElement>(null)
  const { pathname } = useLocation()
  // On a narrow screen the tabs scroll sideways: keep the open one in view.
  // Chrome's scrollIntoView returns a promise, which an effect must not return.
  useEffect(() => {
    nav.current?.querySelector('a.active')?.scrollIntoView?.({ block: 'nearest', inline: 'nearest' })
  }, [pathname, tabs.length])
  return (
    <>
      <h1>Admin</h1>
      {!me ? null : !admin ? (
        <Banner tone="info" title="This area is for platform admins.">
          Your own settings are under Settings, in the menu at your name.
        </Banner>
      ) : (
        <>
          <nav ref={nav} className="tablist subnav" aria-label="Admin sections">
            {tabs.map((t) => (
              <NavLink key={t.slug} to={`/admin/${t.slug}`}>
                <PartIcon part={t.icon} size={16} />
                {t.label}
              </NavLink>
            ))}
          </nav>
          {/* Keyed by the path, so each tab's page fades in (motion.css). */}
          <div key={pathname} className="page-panel">
            <Outlet />
          </div>
        </>
      )}
    </>
  )
}
