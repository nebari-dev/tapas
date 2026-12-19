// Home's "New updates": the three newest things that changed for the person
// (news.ts), numbered, each a headline over a few lines of what happened,
// the connectors it came from and the person it is about. A workflow run's
// words are its agent's last reply, read once it shows.
import { Link } from 'react-router'
import type { AttentionEntry } from '..'
import { KindLogo } from '../../components/KindLogo'
import { useShared, useWorkspaces } from '../../lib/queries'
import { useAttention } from '../apps/Attention'
import { askedLine, describe } from '../approvals/copy'
import { usePendingPlans } from '../approvals/queries'
import { useJobs, useRunAgent } from '../jobs/queries'
import { agentSaid, appUpdates, approvalUpdates, newest, runUpdates, sharedUpdates, type Update } from './news'
import { ConnectorLogos, JobLogos, PersonMark } from './Sources'

/** How many updates Home shows. */
const SHOWN = 3

const KIND_LABEL: Record<Update['kind'], string> = { run: 'Workflow', shared: 'Shared with you', approval: 'Approval', app: 'App' }

/** Approvals waiting for the person, oldest first, as attention entries. */
function usePlanAttention(): AttentionEntry[] {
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

/** Everything that waits on the person, for the header's count. Approvals first: they wait on nobody else. */
export function useWaiting(): AttentionEntry[] {
  return [...usePlanAttention(), ...useAttention()]
}

/** A list once read, empty when it could not be: one list that fails leaves the others to show. */
function settled<T>(q: { data?: T; isError: boolean }, empty: T): T | undefined {
  return q.data ?? (q.isError ? empty : undefined)
}

/** The newest updates, or undefined while any of their lists loads. */
function useNews(now: number): Update[] | undefined {
  const jobs = settled(useJobs(), [])
  const shared = settled(useShared(), { items: [] })
  const plans = settled(usePendingPlans(), [])
  const apps = settled(useWorkspaces(), [])
  if (!jobs || !shared || !plans || !apps) return undefined
  return newest(runUpdates(jobs, now), sharedUpdates(shared.items ?? [], now), approvalUpdates(plans), appUpdates(apps)).slice(0, SHOWN)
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

/** A workflow run's agent's last words, in place of the run's own line once read. */
function RunBody({ item }: { item: Update }) {
  const agent = useRunAgent(item.job ?? '', item.run ?? '', false)
  const said = item.failed ? '' : agentSaid(agent.data ?? [])
  return <p className="update-body">{said || item.body}</p>
}

/** The approval's connectors, for a plan that lets a job call them. */
function planSlugs(item: Update, plans: ReturnType<typeof usePendingPlans>['data']): string[] {
  return (plans?.find((p) => p.id === item.plan)?.planned.job?.calls ?? []).map((c) => c.connector)
}

function UpdateItem({ item, n }: { item: Update; n: number }) {
  const plans = usePendingPlans().data
  const title = item.external ? (
    <a className="update-title" href={item.to} target="_blank" rel="noopener">
      {item.title}
    </a>
  ) : (
    <Link className="update-title" to={item.to}>
      {item.title}
    </Link>
  )
  return (
    <li className="update" data-failed={item.failed || undefined}>
      <span className="update-num" aria-hidden="true">
        {String(n).padStart(2, '0')}
      </span>
      <span className="update-main">
        {title}
        {item.kind === 'run' ? <RunBody item={item} /> : <p className="update-body">{item.body}</p>}
        <span className="update-foot">
          {item.kind === 'run' && item.job && <JobLogos job={item.job} className="update-logos" />}
          {item.kind === 'approval' && <ConnectorLogos slugs={planSlugs(item, plans)} className="update-logos" />}
          {item.agentKind && (
            <span className="update-agent" aria-hidden="true">
              <KindLogo kind={item.agentKind} inline />
            </span>
          )}
          {item.person && <PersonMark name={item.person} />}
          <span className="update-kind">{KIND_LABEL[item.kind]}</span>
        </span>
      </span>
    </li>
  )
}

export function Updates({ now }: { now: Date }) {
  const items = useNews(now.getTime())
  return (
    <section className="updates home-sec" aria-labelledby="updates-h">
      <h2 id="updates-h" className="home-sec-h">
        New updates
      </h2>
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
