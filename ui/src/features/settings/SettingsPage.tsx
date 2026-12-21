import { createContext, useContext, useId, type ReactNode } from 'react'
import { PartTitle, type Part } from '../../components/Section'

/** How deep in a settings page this is: 0 outside one, 1 in a page, 2 in a section of it. */
const Depth = createContext(0)

/**
 * One settings page, which is an entry of the Settings dialog or a tab of
 * Admin: a line saying what the page is for, the page's actions at its
 * right, then the content. Every page, and its loading and error states,
 * starts at the same place and spaces its blocks the same way. The dialog or
 * the tab shows the page's name, so the page has no heading of its own.
 */
export function SettingsPage({ label, intro, actions, children }: { label: string; intro?: ReactNode; actions?: ReactNode; children?: ReactNode }) {
  return (
    <section className="section settings-page" aria-label={label}>
      {(intro || actions) && (
        <div className="settings-intro">
          {intro && <p className="sub">{intro}</p>}
          {actions && <div className="right row">{actions}</div>}
        </div>
      )}
      <Depth.Provider value={1}>{children}</Depth.Provider>
    </section>
  )
}

/**
 * A titled part of a settings page: its icon and title, an action at the
 * right, a line under the title, then its content. A section inside a
 * section takes the next heading level.
 */
export function SettingsSection({
  part,
  title,
  sub,
  actions,
  children,
}: {
  part: Part
  title: string
  sub?: ReactNode
  actions?: ReactNode
  children?: ReactNode
}) {
  const id = useId()
  const depth = useContext(Depth)
  return (
    <section className={depth > 1 ? 'settings-section nested' : 'settings-section'} aria-labelledby={id}>
      <div className="settings-section-head">
        <PartTitle part={part} id={id} as={depth > 1 ? 'h3' : 'h2'}>
          {title}
        </PartTitle>
        {actions && <div className="right row">{actions}</div>}
      </div>
      {sub && <p className="sub">{sub}</p>}
      <Depth.Provider value={Math.max(depth, 1) + 1}>{children}</Depth.Provider>
    </section>
  )
}
