// Home's "Today": the week strip, the day's workflow runs and calendar
// meetings by time and, beside them, a reading pane with one item's detail
// and a chat about it. The pane shows the next item until a row is hovered
// (a preview) or clicked (it stays). Meetings come from the person's own
// Google Calendar connection; without one, the list is workflow runs only.
import { Zap } from 'lucide-react'
import { type KeyboardEvent, useCallback, useLayoutEffect, useRef, useState } from 'react'
import { Link, useNavigate } from 'react-router'
import ringDark from '../../assets/home/ring-dark.svg?raw'
import ringLight from '../../assets/home/ring-light.svg?raw'
import type { CalendarEvent } from '../../api'
import { ConnectorLogo } from '../../components/KindLogo'
import { useDark } from '../../lib/useDark'
import { useChatStatus } from '../chat/queries'
import { chatWithPrompt } from '../chat/shell'
import { cronText, duration, outcomeLabel } from '../jobs/format'
import { useJob, useJobs } from '../jobs/queries'
import { useMyConnectors } from '../../lib/queries'
import { Brushed } from './Brushed'
import { useCalendarDay } from './calendar'
import { dayItems, firstSelected, scrollToShow, STATUS_LABEL, weekDays, type DayItem, type MeetingItem, type RunItem } from './day'

const clock = (d: Date) => d.toLocaleTimeString(undefined, { hour: 'numeric', minute: '2-digit' })

/** How far the list fades out at its foot, in pixels, as in `.today-list.fade`. */
const FADE = 40
/** The list's padding, which keeps a row's focus ring and shadow from being cut off, as in `.today-list`. */
const PAD = 4

/** How long the ring round today takes to paint in, as the design's Brush ring does. */
const RING_SECONDS = 0.75

function WeekStrip({ now }: { now: Date }) {
  const ring = useDark() ? ringDark : ringLight
  return (
    <ol className="today-week" aria-label="This week">
      {weekDays(now).map((d) => {
        const today = d.toDateString() === now.toDateString()
        return (
          <li key={d.toISOString()} className={today ? 'on' : undefined} aria-current={today ? 'date' : undefined}>
            {today && <Brushed className="today-week-ring" svg={ring} seconds={RING_SECONDS} />}
            <span className="today-week-day" aria-hidden="true">
              {d.toLocaleDateString(undefined, { weekday: 'narrow' })}
            </span>
            <span className="today-week-num" aria-hidden="true">
              {d.getDate()}
            </span>
            <span className="sr-only">{d.toLocaleDateString(undefined, { weekday: 'long', month: 'long', day: 'numeric' })}</span>
          </li>
        )
      })}
    </ol>
  )
}

/** A meeting's answer, as the dot before its time shows it. Not yet answered reads as Maybe. */
const RSVP_DOT: Partial<Record<CalendarEvent['rsvp'], string>> = { going: 'going', maybe: 'maybe', invited: 'maybe', declined: 'declined' }
const RSVP_WORDS: Record<CalendarEvent['rsvp'], string> = {
  going: 'Going',
  maybe: 'Maybe',
  invited: 'Not answered',
  declined: 'Declined',
  none: '',
}

const titleOf = (item: DayItem) => (item.kind === 'meeting' ? item.event.title || '(No title)' : item.job.displayName || item.job.name)

function DayRow({ item, selected, onSelect, onPreview }: { item: DayItem; selected: boolean; onSelect: () => void; onPreview: () => void }) {
  const label = STATUS_LABEL[item.status]
  const meeting = item.kind === 'meeting' ? item : undefined
  const dot = meeting ? RSVP_DOT[meeting.event.rsvp] : item.status === 'failed' ? 'failed' : undefined
  const declined = meeting?.event.rsvp === 'declined'
  return (
    <li>
      <button
        type="button"
        className={`today-row${selected ? ' on' : ''}${declined ? ' declined' : ''}`}
        aria-pressed={selected}
        data-key={item.key}
        onClick={onSelect}
        onMouseEnter={onPreview}
      >
        <span className="today-row-time">
          {dot && <span className={`today-row-dot ${dot}`} aria-hidden="true" />}
          {clock(item.at)}
        </span>
        <span className="today-row-main">
          <span className="today-row-title">{titleOf(item)}</span>
          <span className="today-row-meta">
            {meeting ? (
              <>
                Meeting
                {meeting.event.rsvp !== 'none' && <span className="sr-only">, {RSVP_WORDS[meeting.event.rsvp]}</span>}
              </>
            ) : (
              <>
                <Zap size={14} strokeWidth={1.6} aria-hidden="true" />
                Scheduled workflow
              </>
            )}
          </span>
        </span>
        {meeting?.clash && <span className="today-row-clash">Clash</span>}
        {label && <span className={item.status === 'failed' ? 'today-row-pill' : 'today-row-status'}>{label}</span>}
      </button>
    </li>
  )
}

/** How long after a meeting ends it has "just finished". */
const JUST_FINISHED_MS = 60 * 60_000

/** The small line over the pane's title: a workflow says what it is; a meeting, where it sits in the day. */
function eyebrow(item: DayItem, now: Date): string {
  if (item.kind === 'run') return 'Scheduled workflow'
  switch (item.status) {
    case 'next':
      return 'Next up'
    case 'now':
      return 'Happening now'
    case 'done':
      return now.getTime() - item.end.getTime() <= JUST_FINISHED_MS ? 'Just finished' : 'Earlier today'
    default:
      return 'Later today'
  }
}

/** When a workflow runs, for the pane's title: its schedule in words, else the time of this run. */
function whenText(item: RunItem): string {
  const cron = item.job.schedule?.cron
  if (!cron) return clock(item.at)
  const words = cronText(cron)
  return words === cron ? clock(item.at) : words.charAt(0).toLowerCase() + words.slice(1)
}

/** What the run did, or when it will: in words, from what the job list carries. */
function about(item: RunItem): string {
  const { job, run } = item
  if (!run) return `Next run at ${clock(item.at)}.`
  if (item.status === 'running') return `Running since ${clock(item.at)}.`
  const took = duration(run)
  const outputs = run.outputs?.length ?? 0
  return [
    item.status === 'failed'
      ? `${outcomeLabel(run.outcome)} at ${clock(item.at)}.`
      : `Finished${took ? ` in ${took}` : ''}, started ${clock(item.at)}.`,
    run.message ?? (item.status === 'failed' ? job.problem?.title : undefined),
    outputs > 0 ? `${outputs === 1 ? '1 result file' : `${outputs} result files`} ready.` : undefined,
  ]
    .filter(Boolean)
    .join(' ')
}

/** A meeting's length in words: "30 minutes", "1 hour", "1 hour 30 minutes". */
export function meetingLength(m: MeetingItem): string {
  const mins = Math.round((m.end.getTime() - m.at.getTime()) / 60_000)
  const h = Math.floor(mins / 60)
  const rest = mins % 60
  const hours = h === 0 ? '' : h === 1 ? '1 hour' : `${h} hours`
  const minutes = rest === 0 ? '' : rest === 1 ? '1 minute' : `${rest} minutes`
  return [hours, minutes].filter(Boolean).join(' ') || '0 minutes'
}

/** Who else is invited, in words: "With Bob and Carol", "With Bob, Carol and 3 others". */
export function attendeesText(e: CalendarEvent): string {
  const names = e.attendees ?? []
  if (names.length === 0) return ''
  const others = Math.max(e.attendeeCount, names.length) - Math.min(names.length, 2)
  const shown = names.slice(0, 2)
  if (others <= 0) return `With ${shown.join(' and ')}`
  return `With ${shown.join(', ')} and ${others === 1 ? '1 other' : `${others} others`}`
}

/** What the chat is asked about a meeting: to get ready for one to come, to follow up on one that is over. */
function prompt(item: MeetingItem): string {
  const title = titleOf(item)
  if (item.status === 'done') {
    return `Help me follow up on my "${title}" meeting at ${clock(item.at)} today. Look it up in my calendar: what was it about, who was there, and what should I send or do next?`
  }
  return `Help me get ready for my "${title}" meeting at ${clock(item.at)} today. Look it up in my calendar: what is it about, who is coming, and what should I prepare?`
}

/** The pane's main button for an item: its words and where it leads; none for a meeting without chat or a link. */
interface Action {
  label: string
  to: string
  /** Leaves the app, to Google Calendar. */
  external?: boolean
}

/** A meeting's button: Prep me for one to come, Review follow-up for one that is over, or the event itself without chat. */
function meetingAction(item: MeetingItem, chat: boolean): Action | undefined {
  if (chat) return { label: item.status === 'done' ? 'Review follow-up' : 'Prep me', to: chatWithPrompt(prompt(item)) }
  return item.event.link ? { label: 'Open in Google Calendar', to: item.event.link, external: true } : undefined
}

/** A workflow's button: read the run today made, get help with one that failed, or, before it runs, edit it. */
function runAction(item: RunItem, chat: boolean): Action {
  const page = `/jobs/${encodeURIComponent(item.job.name)}`
  if (!item.run) return { label: 'Edit workflow', to: `${page}/edit` }
  if (item.status === 'failed' && chat) {
    const name = titleOf(item)
    return { label: 'Help me fix it', to: chatWithPrompt(`My "${name}" workflow failed today. Look at its latest run and tell me what went wrong and how to fix it.`) }
  }
  return { label: "Read today's run", to: page }
}

function mainAction(item: DayItem, chat: boolean): Action | undefined {
  return item.kind === 'meeting' ? meetingAction(item, chat) : runAction(item, chat)
}

function ActionLink({ action }: { action: Action }) {
  return action.external ? (
    <a className="btn primary" href={action.to} target="_blank" rel="noreferrer">
      {action.label}
    </a>
  ) : (
    <Link className="btn primary" to={action.to}>
      {action.label}
    </Link>
  )
}

/** The connectors a workflow's approved calls use, by their logos, once each and in the order first called. */
function UsesLogos({ job }: { job: string }) {
  const calls = useJob(job).data?.connectors?.calls ?? []
  const mine = useMyConnectors({ enabled: calls.length > 0 }).data ?? []
  const slugs = [...new Set(calls.map((c) => c.tool.split('__')[0]))]
  const used = slugs.map((slug) => mine.find((c) => c.slug === slug)).filter((c) => c !== undefined)
  if (used.length === 0) return null
  return (
    <ul className="today-detail-logos" aria-label="Uses">
      {used.map((c) => (
        <li key={c.slug} title={c.name}>
          <ConnectorLogo catalogId={c.catalogId} inline />
        </li>
      ))}
    </ul>
  )
}

function RunDetail({ item, chat }: { item: RunItem; chat: boolean }) {
  const action = runAction(item, chat)
  const edit = `/jobs/${encodeURIComponent(item.job.name)}/edit`
  return (
    <>
      <h3 className="today-detail-h">
        {titleOf(item)} · {whenText(item)}
      </h3>
      <p className="today-detail-body">{about(item)}</p>
      <UsesLogos job={item.job.name} />
      <div className="today-detail-actions">
        {action.to !== edit && (
          <Link className="btn ghost" to={edit}>
            Edit workflow
          </Link>
        )}
        <ActionLink action={action} />
      </div>
    </>
  )
}

function MeetingDetail({ item, chat, source }: { item: MeetingItem; chat: boolean; source?: string }) {
  const e = item.event
  const who = attendeesText(e)
  const action = meetingAction(item, chat)
  return (
    <>
      <h3 className="today-detail-h">
        {titleOf(item)} · {clock(item.at)}–{clock(item.end)}
      </h3>
      <ul className="today-detail-facts">
        <li>
          {meetingLength(item)}
          {e.rsvp !== 'none' && <> · {RSVP_WORDS[e.rsvp]}</>}
        </li>
        {who && <li>{who}</li>}
        {e.location && <li className="today-detail-where">{e.location}</li>}
      </ul>
      <p className="today-detail-source">
        <ConnectorLogo catalogId="google-calendar" inline />
        From {source || 'Google Calendar'}
      </p>
      {action && (
        <div className="today-detail-actions">
          <ActionLink action={action} />
        </div>
      )}
    </>
  )
}

function Detail({ item, chat, source, now }: { item: DayItem; chat: boolean; source?: string; now: Date }) {
  return (
    <div className="today-detail" aria-live="polite">
      {/* Keyed by the item, so a change of item fades its words in; the pane itself stays put. */}
      <div className="today-detail-in" key={item.key}>
        <p className="today-detail-eyebrow">{eyebrow(item, now)}</p>
        {item.kind === 'meeting' ? <MeetingDetail item={item} chat={chat} source={source} /> : <RunDetail item={item} chat={chat} />}
      </div>
    </div>
  )
}

/** Title widths for the placeholder rows, so they read as different items. */
const SKELETON_ROWS = ['58%', '72%', '46%', '64%']

/**
 * Stands in for the day while the job list and the calendar load: four rows,
 * as many as the list shows before it scrolls, and the pane's lines, at their
 * real sizes, so a full day does not push the page down when it comes in. It
 * shows only once the wait is long enough to notice.
 */
function TodaySkeleton() {
  return (
    <div className="today-body today-skeleton" role="status" aria-label="Loading today">
      <ul className="today-list" aria-hidden="true">
        {SKELETON_ROWS.map((w) => (
          <li key={w} className="today-skeleton-row">
            <span className="today-skeleton-time" />
            <span className="today-row-main">
              <span className="today-skeleton-title" style={{ width: w }} />
              <span className="today-skeleton-meta" />
            </span>
          </li>
        ))}
      </ul>
      <div className="today-side" aria-hidden="true">
        <div className="today-detail today-skeleton-pane">
          <span className="today-skeleton-meta" />
          <span className="today-skeleton-title" style={{ width: '70%' }} />
          <span className="today-skeleton-line" style={{ width: '45%' }} />
          <span className="today-skeleton-line" style={{ width: '60%' }} />
        </div>
      </div>
    </div>
  )
}

/** What Home says when the day has nothing on it, for a person with a calendar and one without. */
function Empty({ runs, calendar, connectUrl }: { runs: boolean; calendar: boolean; connectUrl?: string }) {
  return (
    <p className="today-empty">
      {runs ? (
        <>
          {calendar ? 'Nothing on your calendar and no workflows run today.' : 'No workflows run today.'} <Link to="/jobs">See your workflows</Link>.
        </>
      ) : calendar ? (
        'Nothing on your calendar today.'
      ) : connectUrl ? null : (
        'Your calendar could not be shown.'
      )}
      {connectUrl && (
        <>
          {' '}
          <Link to={connectionsPath(connectUrl)}>Connect Google Calendar</Link> to see your meetings here.
        </>
      )}
    </p>
  )
}

/** The path of the connections page the gateway named, so it opens in the app. */
function connectionsPath(url: string): string {
  try {
    return new URL(url, window.location.origin).pathname
  } catch {
    return '/settings/connections'
  }
}

/** How Today lays out the day: the list beside what it says of one item, over it, or alone. */
export type TodayLayout = 'split' | 'stacked' | 'list'

/** What Today lists: the day's workflow runs, the calendar's events, or both. */
export type TodayContent = 'both' | 'events' | 'workflows'

/** week false leaves out the strip of this week's days; showTitle false, the title and the date beside it. */
export function Today({
  now,
  layout = 'split',
  week = true,
  content = 'both',
  title = 'Today',
  showTitle = true,
  declined = true,
}: {
  now: Date
  layout?: TodayLayout
  week?: boolean
  content?: TodayContent
  title?: string
  showTitle?: boolean
  /** Whether meetings the person declined are listed. */
  declined?: boolean
}) {
  const jobs = useJobs()
  const runs = content !== 'events'
  const meetings = content !== 'workflows'
  const calDay = useCalendarDay(now, meetings)
  // A Today of workflows alone waits on no calendar and says nothing of one.
  const cal = meetings ? calDay : { data: undefined, isPending: false }
  const chat = useChatStatus().data?.enabled === true
  // A calendar that cannot be read leaves the list to workflow runs.
  const calendar = cal.data?.state === 'ok' ? cal.data : undefined
  const events = (calendar?.events ?? []).filter((e) => declined || e.rsvp !== 'declined')
  const items = dayItems(runs ? (jobs.data ?? []) : [], now, events)
  const navigate = useNavigate()
  const list = useRef<HTMLUListElement>(null)
  // A clicked row stays in the pane; a hovered one shows there until the pointer leaves the list.
  const [pinned, setPinned] = useState<string>()
  const [hovered, setHovered] = useState<string>()
  const selected = items.find((i) => i.key === pinned) ?? firstSelected(items)
  const shown = items.find((i) => i.key === hovered) ?? selected
  // The list fades at its foot while more rows wait below.
  const [fade, setFade] = useState(false)
  const measure = useCallback(() => {
    const el = list.current
    setFade(!!el && el.scrollTop + el.clientHeight < el.scrollHeight - 1)
  }, [])
  const rowKeys = items.map((i) => i.key).join('|')
  useLayoutEffect(() => {
    const el = list.current
    if (!el) return
    measure()
    if (typeof ResizeObserver === 'undefined') return
    const ro = new ResizeObserver(measure)
    ro.observe(el)
    return () => ro.disconnect()
  }, [measure, rowKeys])
  /** Scrolls the list, and only the list, until the row shows clear of the fade. */
  const reveal = useCallback((key: string) => {
    const el = list.current
    const row = el?.querySelector<HTMLElement>(`[data-key="${CSS.escape(key)}"]`)
    if (!el || !row) return
    const top = scrollToShow({ top: row.offsetTop - PAD, bottom: row.offsetTop + row.offsetHeight + PAD }, { scrollTop: el.scrollTop, height: el.clientHeight }, FADE)
    if (top !== undefined) el.scrollTop = top
  }, [])
  // The run that opens first is in view once the list is in.
  const revealed = useRef(false)
  const firstKey = firstSelected(items)?.key
  useLayoutEffect(() => {
    if (revealed.current || !firstKey) return
    revealed.current = true
    reveal(firstKey)
  }, [firstKey, reveal])

  /** Up and Down move the selection, Enter follows the pane's button, Escape goes back to the next run. */
  const onKeyDown = (e: KeyboardEvent<HTMLUListElement>) => {
    const key = (e.target as HTMLElement).closest<HTMLElement>('[data-key]')?.dataset.key
    const at = items.findIndex((i) => i.key === key)
    if (at < 0) return
    if (e.key === 'ArrowDown' || e.key === 'ArrowUp') {
      const to = items[at + (e.key === 'ArrowDown' ? 1 : -1)]
      if (!to) return
      e.preventDefault()
      setHovered(undefined)
      setPinned(to.key)
      list.current?.querySelector<HTMLElement>(`[data-key="${CSS.escape(to.key)}"]`)?.focus({ preventScroll: true })
      reveal(to.key)
    } else if (e.key === 'Enter') {
      const action = mainAction(items[at], chat)
      if (!action) return
      e.preventDefault()
      if (action.external) window.open(action.to, '_blank', 'noreferrer')
      else navigate(action.to)
    } else if (e.key === 'Escape') {
      setHovered(undefined)
      setPinned(undefined)
    }
  }
  // A list that cannot load says nothing here: the Workflows page says why.
  if (runs && jobs.isError && !jobs.data) return null
  return (
    <section className="today home-sec" data-layout={layout} aria-labelledby="today-h">
      {showTitle || week ? (
        <div className="today-head">
          <div className={showTitle ? 'today-title' : 'sr-only'}>
            <h2 id="today-h" className="today-h">
              {title || 'Today'}
            </h2>
            <time className="today-date" dateTime={now.toISOString().slice(0, 10)}>
              {now.toLocaleDateString(undefined, { weekday: 'long' })} {now.getDate()}
            </time>
          </div>
          {week && <WeekStrip now={now} />}
        </div>
      ) : (
        <h2 id="today-h" className="sr-only">
          {title || 'Today'}
        </h2>
      )}
      {(runs && !jobs.data) || cal.isPending ? (
        <TodaySkeleton />
      ) : items.length === 0 ? (
        <Empty runs={runs} calendar={!!calendar} connectUrl={cal.data?.state === 'not_connected' ? cal.data.connectUrl : undefined} />
      ) : (
        <div className="today-body">
          <ul
            className={`today-list${fade ? ' fade' : ''}`}
            aria-label="Today's schedule"
            ref={list}
            onKeyDown={onKeyDown}
            onScroll={measure}
            onMouseLeave={() => setHovered(undefined)}
          >
            {items.map((i) => (
              <DayRow
                key={i.key}
                item={i}
                selected={i.key === selected?.key}
                onSelect={() => setPinned(i.key)}
                onPreview={() => setHovered(i.key)}
              />
            ))}
          </ul>
          <div className="today-side">
            {shown && layout !== 'list' && <Detail item={shown} chat={chat} source={calendar?.connector} now={now} />}
            {calendar?.incomplete && <p className="today-note">Some of today's calendar could not be shown.</p>}
          </div>
        </div>
      )}
    </section>
  )
}
