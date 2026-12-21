import { useEffect, useRef } from 'react'
import { NavLink, Outlet, useLocation } from 'react-router'
import { PartIcon } from '../../components/Section'
import { useKnowledgePlaces } from './sections'

/** Knowledge: what the chat and a person's agents know, as a page with one tab per subject. */
export function Knowledge() {
  const tabs = useKnowledgePlaces()
  const nav = useRef<HTMLElement>(null)
  const { pathname } = useLocation()
  // On a narrow screen the tabs scroll sideways: keep the open one in view.
  // Chrome's scrollIntoView returns a promise, which an effect must not return.
  useEffect(() => {
    nav.current?.querySelector('a.active')?.scrollIntoView?.({ block: 'nearest', inline: 'nearest' })
  }, [pathname, tabs.length])
  return (
    <>
      <h1>Knowledge</h1>
      <nav ref={nav} className="tablist subnav" aria-label="Knowledge sections">
        {tabs.map((t) => (
          <NavLink key={t.slug} to={`/knowledge/${t.slug}`}>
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
  )
}
