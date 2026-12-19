// Activity: what waits on the person at the top (approvals to decide, apps
// and workflows that failed), then what happened in the last 30 days, newest
// first and by day: workflow runs, apps shared with them and the approvals
// they decided. The feed is built as Home's New updates is (home/news.ts).
// A kind filter (kept in the address) and a search sit under the title, as
// on Apps and Workflows. The filter narrows the feed only: what waits on the
// person always stays first. While there is a search, the page shows its hits
// in two groups, with a count, in place of the sections.
import { useState } from 'react'
import { Link, useSearchParams } from 'react-router'
import type { AttentionEntry } from '..'
import { Card } from '../../components/Card'
import { CardGroup } from '../../components/CardGroup'
import { More } from '../../components/More'
import { PartTitle } from '../../components/Section'
import { SearchBox } from '../../components/SearchBox'
import { Segmented } from '../../components/Segmented'
import { problemText } from '../../lib/http'
import { count } from '../../lib/plural'
import { useShared } from '../../lib/queries'
import { AttentionItem, useAttention } from '../apps/Attention'
import { ApprovalCard } from '../approvals/ApprovalCard'
import { askedLine, describe } from '../approvals/copy'
import { useToast } from '../approvals/parts'
import { useDecidedPlans } from '../approvals/queries'
import { useInbox } from '../approvals/useInbox'
import { ACTIVITY_MS, decidedUpdates, historyRunUpdates, newest, sharedUpdates, type Update } from '../home/news'
import { KIND_LABEL, UpdateBody, UpdateMarks, UpdateTitle } from '../home/UpdateParts'
import { useJobs } from '../jobs/queries'
import { byDay, clockOf, dayLabel } from './days'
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

/** The failed apps and workflows, the first few and a fold for the rest. */
function Failed({ items }: { items: AttentionEntry[] }) {
  if (items.length === 0) return null
  return (
    <Card className="attn">
      {items.slice(0, SHOWN_FAILED).map((a) => (
        <AttentionItem key={a.key} item={a} />
      ))}
      {items.length > SHOWN_FAILED && (
        <div className="attn-more">
          <More closed={`Show ${count(items.length - SHOWN_FAILED, 'more item')}`} open={`Hide ${count(items.length - SHOWN_FAILED, 'item')}`}>
            {items.slice(SHOWN_FAILED).map((a) => (
              <AttentionItem key={a.key} item={a} />
            ))}
          </More>
        </div>
      )}
    </Card>
  )
}

/** What waits on the person: approvals to decide, then what failed. Says so when nothing does. */
function Waiting({ inbox, attention, toast }: { inbox: Inbox; attention: AttentionEntry[]; toast: (t: string) => void }) {
  const { q, plans, onDecided } = inbox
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
          <ApprovalCard key={p.id} plan={p} onDecided={onDecided} toast={toast} />
        ))}
        <Failed items={attention} />
      </div>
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

/** One thing that happened: its time (with its day, in search results), what it is, and where it came from. */
function FeedRow({ item, read, now }: { item: Update; read: boolean; now?: Date }) {
  const when = item.at ? (now ? `${dayLabel(item.at, now)} · ${clockOf(item.at)}` : clockOf(item.at)) : ''
  return (
    <li className="act-row" data-failed={item.failed || undefined} data-day={now ? true : undefined}>
      <span className="act-time">{when}</span>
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

/** The runs that ask for their agent's words: the newest few, each one more read. */
const readSet = (items: Update[]) => new Set(items.filter((u) => u.kind === 'run').slice(0, READ_RUNS).map((u) => u.key))

/** The last 30 days by day, newest first. */
function Feed({ shown, show, now }: { shown: Update[] | undefined; show: Show; now: Date }) {
  const read = readSet(shown ?? [])
  return (
    <section className="section quiet act-sec" aria-labelledby="feed-h">
      <div className="section-head">
        <PartTitle part="history" id="feed-h">
          Last 30 days
        </PartTitle>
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

type Inbox = ReturnType<typeof useInbox>

export function Activity() {
  const inbox = useInbox()
  const { plans, waiting, onDecided } = inbox
  const attention = useAttention()
  const toast = useToast()
  // The page's time, fixed when it opens: the run history is asked for the 30 days before it.
  const [now] = useState(() => new Date())
  const [params, setParams] = useSearchParams()
  const show = (SHOWS.find((s) => s.value === params.get('show'))?.value ?? 'all') as Show
  const [query, setQuery] = useState('')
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

  const asked = query.trim()
  const matches = (...texts: (string | undefined)[]) => texts.some((t) => t?.toLowerCase().includes(asked.toLowerCase()))
  // What waits on the person stays first whatever the filter: the filter narrows the feed only.
  const planHits = plans.filter((p) => matches(describe(p).questionText, p.planned.summary, p.planned.targetName, askedLine(p)))
  const failedHits = attention.filter((a) => matches(a.name, a.note))
  const feedHits = (shown ?? []).filter((u) => matches(u.title, u.body, u.person, KIND_LABEL[u.kind]))
  const waitingHits = planHits.length + failedHits.length
  const hits = waitingHits + feedHits.length
  const read = readSet(feedHits)

  return (
    <>
      <div className="page-top">
        <div>
          <h1>Activity</h1>
          <p>{waiting > 0 ? `${waiting === 1 ? '1 request needs' : `${waiting} requests need`} your decision. Nothing happens until you decide.` : plans.length > 0 ? 'All decided. Nothing else needs you.' : 'What waits on you, and what happened lately.'}</p>
        </div>
      </div>
      <div className="page-bar">
        {/* Kept on the page while there is no search, so a screen reader hears the count when it comes. */}
        <p role="status" className={asked ? undefined : 'sr-only'}>
          {asked && `${hits === 0 ? 'Nothing matches' : hits === 1 ? '1 item matches' : `${hits} items match`} “${asked}”`}
        </p>
        <div className="page-tools">
          <Segmented label="Show" value={show} options={SHOWS} onChange={choose} />
          <SearchBox label="Search activity" value={query} onChange={setQuery} />
        </div>
      </div>
      {!asked ? (
        <>
          <Waiting inbox={inbox} attention={attention} toast={toast.show} />
          <Feed shown={shown} show={show} now={now} />
        </>
      ) : hits === 0 && shown ? (
        <div className="wf-empty none">
          <h2>Nothing for “{asked}” in the last 30 days</h2>
          <p>Nothing waiting on you or in your activity matches.</p>
          <div className="wf-actions">
            <Link className="btn" to="/jobs">
              See your workflows
            </Link>
            <Link className="btn" to="/apps">
              See your apps
            </Link>
          </div>
        </div>
      ) : (
        <div className="wf-groups act-sec">
          {waitingHits > 0 && (
            <CardGroup title="Waiting on you" count={waitingHits}>
              <div className="rq-stack">
                {planHits.map((p) => (
                  <ApprovalCard key={p.id} plan={p} onDecided={onDecided} toast={toast.show} />
                ))}
                <Failed items={failedHits} />
              </div>
            </CardGroup>
          )}
          {feedHits.length > 0 && (
            <CardGroup title="Last 30 days" count={feedHits.length}>
              <ul className="act-list">
                {feedHits.map((item) => (
                  <FeedRow key={item.key} item={item} read={read.has(item.key)} now={now} />
                ))}
              </ul>
            </CardGroup>
          )}
          {!shown && (
            <p className="muted" role="status">
              Loading activity
            </p>
          )}
        </div>
      )}
      {toast.node}
    </>
  )
}
