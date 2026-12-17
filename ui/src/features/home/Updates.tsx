// Home's "New updates": the first few things that need the person (apps
// that failed or are stuck, workflows whose last run failed, approvals
// waiting), numbered, each leading to where it is handled.
import type { CSSProperties } from 'react'
import { Link } from 'react-router'
import type { AttentionEntry } from '..'
import { useAttention } from '../apps/Attention'
import { askedLine, describe } from '../approvals/copy'
import { usePendingPlans } from '../approvals/queries'

/** How many updates Home shows; the Apps page lists them all. */
const SHOWN = 3

/** The kind of item, from its key ("app:sales", "job:weekly"). */
function kindOf(key: string): string {
  const kind = key.split(':')[0]
  return kind === 'app' ? 'App' : kind === 'job' ? 'Workflow' : kind === 'plan' ? 'Approval' : ''
}

/** Approvals waiting for the person, oldest first, as updates. */
function usePlanUpdates(): AttentionEntry[] {
  return (usePendingPlans().data ?? [])
    .filter((p) => p.state === 'pending')
    .sort((a, b) => Date.parse(a.createdAt) - Date.parse(b.createdAt))
    .map((p) => ({
      key: `plan:${p.id}`,
      to: `/approvals/${encodeURIComponent(p.id)}`,
      name: describe(p).questionText,
      note: `Asked ${askedLine(p)}`,
      failed: false,
      action: 'Review',
    }))
}

/** Everything that waits on the person. Approvals first: they wait on nobody else. */
export function useUpdates(): AttentionEntry[] {
  return [...usePlanUpdates(), ...useAttention()]
}

/**
 * count is how many updates show, and columns how many sit side by side.
 * With nothing waiting it draws nothing, unless empty is given to say so.
 */
export function Updates({ count = SHOWN, columns = 3, empty, title = 'New updates', showTitle = true }: { count?: number; columns?: number; empty?: string; title?: string; showTitle?: boolean }) {
  const items = useUpdates().slice(0, count)
  if (items.length === 0 && !empty) return null
  return (
    <section className="updates home-sec" aria-labelledby="updates-h" style={{ '--updates-cols': columns } as CSSProperties}>
      <h2 id="updates-h" className={showTitle ? 'home-sec-h' : 'sr-only'}>
        {title || 'New updates'}
      </h2>
      {items.length === 0 && <p className="home-empty">{empty}</p>}
      <ol className="updates-list" hidden={items.length === 0}>
        {items.map((item, i) => (
          <li key={item.key} className="update">
            <span className="update-num" aria-hidden="true">
              {String(i + 1).padStart(2, '0')}
            </span>
            <span className="update-main">
              <Link className="update-title" to={item.to}>
                {item.name}
              </Link>
              {item.note && <span className="update-note">{item.note}</span>}
              {kindOf(item.key) && <span className="update-kind">{kindOf(item.key)}</span>}
            </span>
          </li>
        ))}
      </ol>
    </section>
  )
}
