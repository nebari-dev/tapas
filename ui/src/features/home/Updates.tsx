// Home's "New updates": the three newest things that changed for the person
// (news.ts), numbered, each a headline over a few lines of what happened,
// the connectors it came from and the person it is about. A workflow run's
// words are its agent's last reply, read once it shows.
import type { CSSProperties } from 'react'
import { Link } from 'react-router'
import type { AttentionEntry } from '..'
import { useShared, useWorkspaces } from '../../lib/queries'
import { useAttention } from '../apps/Attention'
import { askedLine, askedSentence, describe } from '../approvals/copy'
import { usePendingPlans, useWaitingRequests } from '../approvals/queries'
import { appName } from '../approvals/RequestCard'
import { useJobs } from '../jobs/queries'
import { appUpdates, approvalUpdates, newest, requestUpdates, runUpdates, sharedUpdates, type Update } from './news'
import { KIND_LABEL, UpdateBody, UpdateMarks, UpdateTitle } from './UpdateParts'

/** How many updates Home shows. */
const SHOWN = 3

/** Approvals waiting for the person, oldest first, as attention entries. */
function usePlanAttention(): AttentionEntry[] {
  return (usePendingPlans().data ?? [])
    .filter((p) => p.state === 'pending')
    .sort((a, b) => Date.parse(a.createdAt) - Date.parse(b.createdAt))
    .map((p) => ({
      key: `plan:${p.id}`,
      to: `/approvals/${encodeURIComponent(p.id)}`,
      name: describe(p).questionText,
      note: askedSentence(askedLine(p)),
      failed: false,
      action: 'Review',
    }))
}

/** Requests from apps waiting for the person, oldest first, as attention entries. */
function useRequestAttention(): AttentionEntry[] {
  return (useWaitingRequests().data ?? []).map((r) => ({
    key: `request:${r.id}`,
    to: `/approvals/requests/${encodeURIComponent(r.id)}`,
    name: r.title,
    note: `Asked through ${appName(r)}, ${r.app.ownerName || r.app.owner}'s app`,
    failed: false,
    action: 'Review',
  }))
}

/** Everything that waits on the person, for the header's count. Approvals first: they wait on nobody else. */
export function useWaiting(): AttentionEntry[] {
  return [...usePlanAttention(), ...useRequestAttention(), ...useAttention()]
}

/** A list once read, empty when it could not be: one list that fails leaves the others to show. */
function settled<T>(q: { data?: T; isError: boolean }, empty: T): T | undefined {
  return q.data ?? (q.isError ? empty : undefined)
}

/** The newest `count` updates, or undefined while any of their lists loads. */
function useNews(now: number, count: number): Update[] | undefined {
  const jobs = settled(useJobs(), [])
  const shared = settled(useShared(), { items: [] })
  const plans = settled(usePendingPlans(), [])
  const requests = settled(useWaitingRequests(), [])
  const apps = settled(useWorkspaces(), [])
  if (!jobs || !shared || !plans || !requests || !apps) return undefined
  return newest(runUpdates(jobs, now), sharedUpdates(shared.items ?? [], now), approvalUpdates(plans), requestUpdates(requests), appUpdates(apps)).slice(0, count)
}

/** Widths of the placeholder titles, so the three do not read as one block. */
const SKELETON_TITLES = ['62%', '78%', '54%']

/**
 * Three updates' shapes while the lists load, so the page below does not jump
 * when they come. They pulse, and show only once the wait is long enough to
 * notice; with reduced motion they hold still.
 */
function UpdatesSkeleton() {
  return (
    <div className="updates-skeleton" role="status" aria-label="Loading new updates">
      <ol className="updates-list" aria-hidden="true">
        {SKELETON_TITLES.map((w, i) => (
          <li key={w} className="update">
            <span className="update-num">{String(i + 1).padStart(2, '0')}</span>
            <span className="update-main">
              <span className="today-skeleton-title" style={{ width: w }} />
              <span className="today-skeleton-line" style={{ width: '100%' }} />
              <span className="today-skeleton-line" style={{ width: '92%' }} />
              <span className="today-skeleton-line" style={{ width: '48%' }} />
              <span className="today-skeleton-meta" />
            </span>
          </li>
        ))}
      </ol>
    </div>
  )
}

function UpdateItem({ item, n }: { item: Update; n: number }) {
  return (
    <li className="update" data-failed={item.failed || undefined}>
      <span className="update-num" aria-hidden="true">
        {String(n).padStart(2, '0')}
      </span>
      <span className="update-main">
        <UpdateTitle item={item} className="update-title" />
        <UpdateBody item={item} className="update-body" />
        <span className="update-foot">
          <UpdateMarks item={item} />
          <span className="update-kind">{KIND_LABEL[item.kind]}</span>
        </span>
      </span>
    </li>
  )
}

/** count is how many updates show, and columns how many sit side by side. showTitle false hides the title and its link. */
export function Updates({
  now,
  count = SHOWN,
  columns = 3,
  title = 'New updates',
  showTitle = true,
}: {
  now: Date
  count?: number
  columns?: number
  title?: string
  showTitle?: boolean
}) {
  const items = useNews(now.getTime(), count)
  return (
    <section className="updates home-sec" aria-labelledby="updates-h" style={{ '--updates-cols': columns } as CSSProperties}>
      <div className={showTitle ? 'home-sec-head' : 'sr-only'}>
        <h2 id="updates-h" className="home-sec-h">
          {title || 'New updates'}
        </h2>
        {showTitle && (
          <Link className="home-all" to="/activity">
            View all
          </Link>
        )}
      </div>
      {items === undefined && <UpdatesSkeleton />}
      {items?.length === 0 && <p className="home-empty">Nothing new this week.</p>}
      {items && items.length > 0 && (
        <ol className="updates-list">
          {items.map((item, i) => (
            <UpdateItem key={item.key} item={item} n={i + 1} />
          ))}
        </ol>
      )}
    </section>
  )
}
