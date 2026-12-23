// Activity: what waits on the person at the top (approvals to decide, requests
// from apps, apps and workflows that failed), then what happened in the last 30 days, newest
// first and by day: workflow runs, apps shared with them and the approvals
// they decided. The feed is built as Home's New updates is (home/news.ts).
// A kind filter (kept in the address) and a search sit under the title, as
// on Apps and Workflows. The filter narrows the feed only: what waits on the
// person always stays first. While there is a search, the page shows its hits
// in two groups, with a count, in place of the sections.
import { useEffect, useState } from 'react'
import { Link, useSearchParams } from 'react-router'
import type { AttentionEntry } from '..'
import type { PersonQuestion } from '../../api'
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
import { RequestCard } from '../approvals/RequestCard'
import { Together } from '../approvals/Together'
import { useInbox, useRequestInbox } from '../approvals/useInbox'
import { ACTIVITY_MS, decidedUpdates, historyRunUpdates, newest, sharedUpdates, type Update } from '../home/news'
import { KIND_LABEL, UpdateBody, UpdateMarks, UpdateTitle } from '../home/UpdateParts'
import { useJobs } from '../jobs/queries'
import { QuestionLine } from '../questions/QuestionLine'
import { noticeUpdates } from '../questions/notices'
import { useNotices, useQuestions } from '../questions/queries'
import { byDay, clockOf, dayLabel } from './days'
import { prunedJobs, useRunHistory } from './queries'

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

/** The failed apps and workflows, the first few and a fold for the rest; all of them when fold is off (search hits). */
function Failed({ items, fold = true }: { items: AttentionEntry[]; fold?: boolean }) {
  if (items.length === 0) return null
  const first = fold ? items.slice(0, SHOWN_FAILED) : items
  return (
    <Card className="attn">
      {first.map((a) => (
        <AttentionItem key={a.key} item={a} />
      ))}
      {fold && items.length > SHOWN_FAILED && (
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

/** The questions workflows asked the person, one line each. */
function Questions({ items }: { items: PersonQuestion[] }) {
  if (items.length === 0) return null
  return (
    <Card className="attn">
      {items.map((q) => (
        <QuestionLine key={q.id} q={q} />
      ))}
    </Card>
  )
}

/** What waits on the person: approvals to decide, requests from apps, questions to answer, then what failed. Says so when nothing does. */
function Waiting({ inbox, fromApps, questions, attention, toast }: { inbox: Inbox; fromApps: RequestInbox; questions: PersonQuestion[]; attention: AttentionEntry[]; toast: (t: string) => void }) {
  const { q, plans, onDecided } = inbox
  const { requests } = fromApps
  return (
    <section className="section quiet act-sec" aria-labelledby="waiting-h">
      <div className="section-head">
        <PartTitle part="attention" id="waiting-h">
          Waiting on you
        </PartTitle>
      </div>
      <div className="rq-stack">
        {q.isError && <Card className="empty">{problemText(q.error)}</Card>}
        {fromApps.q.isError && <Card className="empty">{problemText(fromApps.q.error)}</Card>}
        {q.isSuccess && !fromApps.q.isPending && plans.length === 0 && requests.length === 0 && questions.length === 0 && attention.length === 0 && (
          <p className="muted">Nothing waits on you. Agents ask here before they change your apps or use your secrets, and workflows ask here when they need your answer.</p>
        )}
        {plans.map((p) => (
          <ApprovalCard key={p.id} plan={p} onDecided={onDecided} toast={toast} />
        ))}
        {requests.map((r) => (
          <RequestCard key={r.id} request={r} onDecided={fromApps.onDecided} />
        ))}
        <Questions items={questions} />
        <Failed items={attention} />
      </div>
    </section>
  )
}

interface FeedState {
  /** Newest first; undefined while any of its lists loads. */
  items?: Update[]
  /** The first list that could not be read: the feed shows the rest and says so. */
  error?: unknown
  /** Workflows whose older runs in the span are no longer kept, by name. */
  pruned: string[]
}

/** The feed: what happened in the last 30 days, and what of it could not be read. */
function useFeed(now: number): FeedState {
  const history = useRunHistory(now, ACTIVITY_MS)
  const jobs = useJobs()
  const shared = useShared()
  const decided = useDecidedPlans()
  const notices = useNotices()
  const ready = <T,>(q: { data?: T; isError: boolean }, empty: T) => q.data ?? (q.isError ? empty : undefined)
  const jobList = ready(jobs, [])
  const sharedList = ready(shared, { items: [] })
  const decidedList = ready(decided, [])
  const noticeList = ready(notices, [])
  const error = [jobs, shared, decided, notices].find((q) => q.isError)?.error ?? history?.error
  if (!history || !jobList || !sharedList || !decidedList || !noticeList) return { error, pruned: [] }
  const name = (job: string) => jobList.find((j) => j.name === job)?.displayName || job
  return {
    items: newest(historyRunUpdates(history.runs, jobList), sharedUpdates(sharedList.items ?? [], now, ACTIVITY_MS), decidedUpdates(decidedList), noticeUpdates(noticeList)),
    error,
    pruned: prunedJobs(history.runs, now, ACTIVITY_MS).map(name),
  }
}

/** "Older runs of A, B and 2 more are no longer kept." */
function prunedNote(names: string[]): string {
  const shown = names.length > 3 ? [...names.slice(0, 2), `${names.length - 2} more`] : names
  const list = shown.length < 2 ? shown[0] : `${shown.slice(0, -1).join(', ')} and ${shown[shown.length - 1]}`
  return `Older runs of ${list} are no longer kept: a workflow keeps only its newest runs.`
}

/** What the feed could not show: a list it could not read, and runs no longer kept. */
function FeedNotes({ feed }: { feed: FeedState }) {
  return (
    <>
      {feed.error !== undefined && <p className="errmsg">Some activity could not be read, so this list may be missing items: {problemText(feed.error)}</p>}
      {feed.pruned.length > 0 && <p className="muted small">{prunedNote(feed.pruned)}</p>}
    </>
  )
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
function Feed({ shown, show, now, feed }: { shown: Update[] | undefined; show: Show; now: Date; feed: FeedState }) {
  const read = readSet(shown ?? [])
  return (
    <section className="section quiet act-sec" aria-labelledby="feed-h">
      <div className="section-head">
        <PartTitle part="history" id="feed-h">
          Last 30 days
        </PartTitle>
      </div>
      <FeedNotes feed={feed} />
      {!shown && (
        <p className="muted" role="status">
          Loading activity
        </p>
      )}
      {shown?.length === 0 && <p className="muted">{show === 'all' ? 'Nothing happened in the last 30 days.' : `No ${SHOWS.find((s) => s.value === show)?.label.toLowerCase()} in the last 30 days.`}</p>}
      {shown && shown.length > 0 && (
        <div className="act-days">
          {byDay(shown, now).map((g) => (
            <div key={g.day} className="act-day">
              <h3 className="act-day-h">{g.day}</h3>
              <ul className="act-list">
                {g.items.map((item) => (
                  <FeedRow key={item.key} item={item} read={read.has(item.key)} />
                ))}
              </ul>
            </div>
          ))}
        </div>
      )}
    </section>
  )
}

type Inbox = ReturnType<typeof useInbox>
type RequestInbox = ReturnType<typeof useRequestInbox>

/** The page's line under its title: what waits on the person, or that nothing does. */
function headline(waiting: number, questions: number, plans: number): string {
  const parts = []
  if (waiting > 0) parts.push(`${waiting === 1 ? '1 request needs' : `${waiting} requests need`} your decision`)
  if (questions > 0) parts.push(`${questions === 1 ? '1 question waits' : `${questions} questions wait`} on your answer`)
  if (parts.length > 0) return `${parts.join(', and ')}. Nothing happens until you decide.`
  return plans > 0 ? 'All decided. Nothing else needs you.' : 'What waits on you, and what happened lately.'
}

/** How often an open page moves its time on, so new runs come in and Today stays today. */
const TICK_MS = 5 * 60_000

/** The page's time: the run history is asked for the 30 days before it. */
function usePageTime(): Date {
  const [now, setNow] = useState(() => new Date())
  useEffect(() => {
    const timer = window.setInterval(() => setNow(new Date()), TICK_MS)
    return () => window.clearInterval(timer)
  }, [])
  return now
}

export function Activity() {
  const inbox = useInbox()
  const fromApps = useRequestInbox()
  const { plans, onDecided } = inbox
  const waiting = inbox.waiting + fromApps.waiting
  const asks = plans.length + fromApps.requests.length
  const attention = useAttention()
  const questions = useQuestions().data ?? []
  const toast = useToast()
  const now = usePageTime()
  const [params, setParams] = useSearchParams()
  const show = (SHOWS.find((s) => s.value === params.get('show'))?.value ?? 'all') as Show
  const [query, setQuery] = useState('')
  const feed = useFeed(now.getTime())
  // What a workflow told the person shows with the workflows.
  const shown = feed.items?.filter((u) => show === 'all' || u.kind === show || (show === 'run' && u.kind === 'notice'))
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
  const requestHits = fromApps.requests.filter((r) => matches(r.title, r.details, r.app.displayName, r.app.name, r.requestedBy?.displayName))
  const failedHits = attention.filter((a) => matches(a.name, a.note))
  const questionHits = questions.filter((x) => matches(x.question, x.workflow, x.owner, x.context))
  const feedHits = (shown ?? []).filter((u) => matches(u.title, u.body, u.person, KIND_LABEL[u.kind]))
  const waitingHits = planHits.length + requestHits.length + questionHits.length + failedHits.length
  const hits = waitingHits + feedHits.length
  const read = readSet(feedHits)

  return (
    <>
      <div className="page-top">
        <div>
          <h1>Activity</h1>
          <p>{headline(waiting, questions.length, asks)}</p>
        </div>
        <Together plans={plans} onDecided={onDecided} />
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
          <Waiting inbox={inbox} fromApps={fromApps} questions={questions} attention={attention} toast={toast.show} />
          <Feed shown={shown} show={show} now={now} feed={feed} />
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
          <FeedNotes feed={feed} />
          {waitingHits > 0 && (
            <CardGroup title="Waiting on you" count={waitingHits}>
              <div className="rq-stack">
                {planHits.map((p) => (
                  <ApprovalCard key={p.id} plan={p} onDecided={onDecided} toast={toast.show} />
                ))}
                {requestHits.map((r) => (
                  <RequestCard key={r.id} request={r} onDecided={fromApps.onDecided} />
                ))}
                <Questions items={questionHits} />
                <Failed items={failedHits} fold={false} />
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
