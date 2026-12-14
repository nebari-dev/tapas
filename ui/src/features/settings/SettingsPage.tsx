import { useId, type ReactNode } from 'react'
import { PartTitle, type Part } from '../../components/Section'

/**
 * One settings page: a line saying what the page is for, the page's actions
 * at its right, then the content. Every page, and its loading and error
 * states, starts at the same place and spaces its blocks the same way.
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
      {children}
    </section>
  )
}

/**
 * A titled part of a settings page: its icon and title, an action at the
 * right, a line under the title, then its content.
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
  return (
    <section className="settings-section" aria-labelledby={id}>
      <div className="settings-section-head">
        <PartTitle part={part} id={id}>
          {title}
        </PartTitle>
        {actions && <div className="right row">{actions}</div>}
      </div>
      {sub && <p className="sub">{sub}</p>}
      {children}
    </section>
  )
}
