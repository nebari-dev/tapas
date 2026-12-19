// Activity: what waits on the person at the top (approvals to decide, apps
// and workflows that failed), then what happened in the last 30 days, newest
// first and by day: workflow runs, apps shared with them and the approvals
// they decided. The feed is built as Home's New updates is (home/news.ts).
import { useState } from 'react'
import { useSearchParams } from 'react-router'
import { Card } from '../../components/Card'
import { More } from '../../components/More'
import { PartTitle } from '../../components/Section'
import { Segmented } from '../../components/Segmented'
import { problemText } from '../../lib/http'
import { count } from '../../lib/plural'
import { useShared } from '../../lib/queries'
import { AttentionItem, useAttention } from '../apps/Attention'
import { ApprovalCard } from '../approvals/ApprovalCard'
import { useToast } from '../approvals/parts'
import { useDecidedPlans } from '../approvals/queries'
import { useInbox } from '../approvals/useInbox'
import { ACTIVITY_MS, decidedUpdates, historyRunUpdates, newest, sharedUpdates, type Update } from '../home/news'
import { KIND_LABEL, UpdateBody, UpdateMarks, UpdateTitle } from '../home/UpdateParts'
import { useJobs } from '../jobs/queries'
import { byDay, clockOf } from './days'
import { useRunHistory } from './queries'

type Show = 'all' | 'run' | 'approval' | 'shared'

const SHOWS: { value: Show; label: string }[] = [
  { value: 'all', label: 'All' },
  { value: 'run', label: 'Workflows' },
  { value: 'approval', label: 'Approvals' },
  { value: 'shared', label: 'Shared' },
]

/** How many failed apps and workflows show before the rest fold away. */
const SHOWN_FAILED = 3

/** How many runs in the feed show their agent's words: each is one more read. */
const READ_RUNS = 10

/** What waits on the person: approvals to decide, then what failed. Says so when nothing does. */
function Waiting({ inbox }: { inbox: ReturnType<typeof useInbox> }) {
  const { q, plans, onDecided } = inbox
  const attention = useAttention()
  const toast = useToast()
  return (
    <section className="section quiet act-sec" aria-labelledby="waiting-h">
      <div className="section-head">
        <PartTitle part="attention" id="waiting-h">
          Waiting on you
        </PartTitle>
      </div>
      <div className="rq-stack">
        {q.isError && <Card className="empty">{problemText(q.error)}</Card>}
        {q.isSuccess && plans.length === 0 && attention.length === 0 && <p className="muted">Nothing waits on you. Agents ask here before they change your apps or use your secrets.</p>}
        {plans.map((p) => (
          <ApprovalCard key={p.id} plan={p} onDecided={onDecided} toast={toast.show} />
        ))}
        {attention.length > 0 && (
          <Card className="attn">
            {attention.slice(0, SHOWN_FAILED).map((a) => (
              <AttentionItem key={a.key} item={a} />
            ))}
            {attention.length > SHOWN_FAILED && (
              <div className="attn-more">
                <More closed={`Show ${count(attention.length - SHOWN_FAILED, 'more item')}`} open={`Hide ${count(attention.length - SHOWN_FAILED, 'item')}`}>
                  {attention.slice(SHOWN_FAILED).map((a) => (
                    <AttentionItem key={a.key} item={a} />
                  ))}
                </More>
              </div>
            )}
          </Card>
        )}
      </div>
      {toast.node}
    </section>
  )
}

/** The feed, newest first, or undefined while any of its lists loads. */
function useFeed(now: number): Update[] | undefined {
  const runs = useRunHistory(now, ACTIVITY_MS)
  const jobs = useJobs()
  const shared = useShared()
  const decided = useDecidedPlans()
  const ready = <T,>(q: { data?: T; isError: boolean }, empty: T) => q.data ?? (q.isError ? empty : undefined)
  const jobList = ready(jobs, [])
  const sharedList = ready(shared, { items: [] })
  const decidedList = ready(decided, [])
  if (!runs || !jobList || !sharedList || !decidedList) return undefined
  return newest(historyRunUpdates(runs, jobList), sharedUpdates(sharedList.items ?? [], now, ACTIVITY_MS), decidedUpdates(decidedList))
}

function FeedRow({ item, read }: { item: Update; read: boolean }) {
  return (
    <li className="act-row" data-failed={item.failed || undefined}>
      <span className="act-time">{item.at ? clockOf(item.at) : ''}</span>
      <span className="act-main">
        <UpdateTitle item={item} className="act-title" />
        <UpdateBody item={item} className="act-body" read={read} />
      </span>
      <span className="act-foot">
        <UpdateMarks item={item} />
        <span className="update-kind">{KIND_LABEL[item.kind]}</span>
      </span>
    </li>
  )
}

function Feed({ now }: { now: Date }) {
  const [params, setParams] = useSearchParams()
  const show = (SHOWS.find((s) => s.value === params.get('show'))?.value ?? 'all') as Show
  const feed = useFeed(now.getTime())
  const shown = feed?.filter((u) => show === 'all' || u.kind === show)
  const choose = (v: Show) =>
    setParams(
      (p) => {
        if (v === 'all') p.delete('show')
        else p.set('show', v)
        return p
      },
      { replace: true },
    )
  // Only the newest runs ask for their agent's words.
  const read = new Set((shown ?? []).filter((u) => u.kind === 'run').slice(0, READ_RUNS).map((u) => u.key))
  return (
    <section className="section quiet act-sec" aria-labelledby="feed-h">
      <div className="section-head act-head">
        <PartTitle part="history" id="feed-h">
          Last 30 days
        </PartTitle>
        <Segmented label="Show" value={show} options={SHOWS} onChange={choose} />
      </div>
      {!shown && (
        <p className="muted" role="status">
          Loading activity
        </p>
      )}
      {shown?.length === 0 && <p className="muted">{show === 'all' ? 'Nothing happened in the last 30 days.' : `No ${SHOWS.find((s) => s.value === show)?.label.toLowerCase()} in the last 30 days.`}</p>}
      {shown && shown.length > 0 && (
        <div className="act-days">
          {byDay(shown, now).map((g) => (
            <section key={g.day} className="act-day" aria-label={g.day}>
              <h3 className="act-day-h">{g.day}</h3>
              <ul className="act-list">
                {g.items.map((item) => (
                  <FeedRow key={item.key} item={item} read={read.has(item.key)} />
                ))}
              </ul>
            </section>
          ))}
        </div>
      )}
    </section>
  )
}

export function Activity() {
  const inbox = useInbox()
  const { plans, waiting } = inbox
  // The page's time, fixed when it opens: the run history is asked for the 30 days before it.
  const [now] = useState(() => new Date())
  return (
    <>
      <div className="page-top">
        <div>
          <h1>Activity</h1>
          <p>{waiting > 0 ? `${waiting === 1 ? '1 request needs' : `${waiting} requests need`} your decision. Nothing happens until you decide.` : plans.length > 0 ? 'All decided. Nothing else needs you.' : 'What waits on you, and what happened lately.'}</p>
        </div>
      </div>
      <Waiting inbox={inbox} />
      <Feed now={now} />
    </>
  )
}
