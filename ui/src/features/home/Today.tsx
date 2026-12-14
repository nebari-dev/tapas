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
import { useJobs } from '../jobs/queries'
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

/** The small line over the pane's title: where the item sits in the day. */
const EYEBROW: Record<DayItem['status'], string> = {
  next: 'Next up',
  later: 'Later today',
  running: 'Running now',
  now: 'Happening now',
  done: 'Earlier today',
  failed: 'Earlier today',
}

/** What the run did, or when it will: in words, from what the job list carries. */
function about(item: RunItem): string {
  const { job, run } = item
  const schedule = job.schedule ? `Runs ${cronText(job.schedule.cron).replace(/^At/, 'at')}.` : ''
  if (!run) return [`Starts at ${clock(item.at)}.`, schedule].filter(Boolean).join(' ')
  if (item.status === 'running') return [`Running since ${clock(item.at)}.`, schedule].filter(Boolean).join(' ')
  const took = duration(run)
  const outputs = run.outputs?.length ?? 0
  return [
    item.status === 'failed'
      ? `${outcomeLabel(run.outcome)} at ${clock(item.at)}.`
      : `Finished${took ? ` in ${took}` : ''}, started ${clock(item.at)}.`,
    run.message ?? (item.status === 'failed' ? job.problem?.title : undefined),
    outputs > 0 ? `${outputs === 1 ? '1 result file' : `${outputs} result files`} ready.` : undefined,
    schedule,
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

/** The chat button's words: get ready for what is to come, a summary of a run that ran, help with one that failed. */
function askLabel(item: DayItem): string {
  if (item.kind === 'meeting' || !item.run) return 'Prep me'
  return item.status === 'failed' ? 'Help me fix it' : 'Summarize'
}

/** What the chat is asked about the item. */
function prompt(item: DayItem): string {
  if (item.kind === 'meeting') {
    return `Help me get ready for my "${titleOf(item)}" meeting at ${clock(item.at)} today. Look it up in my calendar: what is it about, who is coming, and what should I prepare?`
  }
  const name = titleOf(item)
  if (!item.run) return `Help me get ready for my "${name}" workflow, which runs at ${clock(item.at)} today. What will it do, and is there anything I should check first?`
  if (item.status === 'failed') return `My "${name}" workflow failed today. Look at its latest run and tell me what went wrong and how to fix it.`
  return `Summarize today's run of my "${name}" workflow: what it did and what it produced.`
}

/** Where the pane's main button leads in the app: a chat about the item, or a run's workflow for a person who cannot chat. None for a meeting without chat. */
function mainLink(item: DayItem, chat: boolean): string | undefined {
  if (chat) return chatWithPrompt(prompt(item))
  return item.kind === 'run' ? `/jobs/${encodeURIComponent(item.job.name)}` : undefined
}

function RunDetail({ item, chat }: { item: RunItem; chat: boolean }) {
  const to = `/jobs/${encodeURIComponent(item.job.name)}`
  return (
    <>
      <h3 className="today-detail-h">
        {titleOf(item)} · {clock(item.at)}
      </h3>
      <p className="today-detail-body">{about(item)}</p>
      <div className="today-detail-actions">
        {chat && (
          <Link className="btn ghost" to={to}>
            Open workflow
          </Link>
        )}
        <Link className="btn primary" to={mainLink(item, chat) ?? to}>
          {chat ? askLabel(item) : 'Open workflow'}
        </Link>
      </div>
    </>
  )
}

function MeetingDetail({ item, chat, source }: { item: MeetingItem; chat: boolean; source?: string }) {
  const e = item.event
  const who = attendeesText(e)
  const to = mainLink(item, chat)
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
      <div className="today-detail-actions">
        {to ? (
          <Link className="btn primary" to={to}>
            Prep me
          </Link>
        ) : (
          e.link && (
            <a className="btn primary" href={e.link} target="_blank" rel="noreferrer">
              Open in Google Calendar
            </a>
          )
        )}
      </div>
    </>
  )
}

function Detail({ item, chat, source }: { item: DayItem; chat: boolean; source?: string }) {
  return (
    <div className="today-detail" aria-live="polite">
      {/* Keyed by the item, so a change of item fades its words in; the pane itself stays put. */}
      <div className="today-detail-in" key={item.key}>
        <p className="today-detail-eyebrow">{EYEBROW[item.status]}</p>
        {item.kind === 'meeting' ? <MeetingDetail item={item} chat={chat} source={source} /> : <RunDetail item={item} chat={chat} />}
      </div>
    </div>
  )
}

/** What Home says when the day has nothing on it, for a person with a calendar and one without. */
function Empty({ calendar, connectUrl }: { calendar: boolean; connectUrl?: string }) {
  return (
    <p className="today-empty">
      {calendar ? 'Nothing on your calendar and no workflows run today.' : 'No workflows run today.'} <Link to="/jobs">See your workflows</Link>.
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

export function Today({ now }: { now: Date }) {
  const jobs = useJobs()
  const cal = useCalendarDay(now)
  const chat = useChatStatus().data?.enabled === true
  // A calendar that cannot be read leaves the list to workflow runs.
  const calendar = cal.data?.state === 'ok' ? cal.data : undefined
  const items = dayItems(jobs.data ?? [], now, calendar?.events ?? [])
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
      const to = mainLink(items[at], chat)
      if (!to) return
      e.preventDefault()
      navigate(to)
    } else if (e.key === 'Escape') {
      setHovered(undefined)
      setPinned(undefined)
    }
  }
  // A list that cannot load says nothing here: the Workflows page says why.
  if (jobs.isError && !jobs.data) return null
  return (
    <section className="today home-sec" aria-labelledby="today-h">
      <div className="today-head">
        <div className="today-title">
          <h2 id="today-h" className="today-h">
            Today
          </h2>
          <time className="today-date" dateTime={now.toISOString().slice(0, 10)}>
            {now.toLocaleDateString(undefined, { weekday: 'long' })} {now.getDate()}
          </time>
        </div>
        <WeekStrip now={now} />
      </div>
      {!jobs.data || cal.isPending ? (
        <div className="today-body" aria-busy="true" />
      ) : items.length === 0 ? (
        <Empty calendar={!!calendar} connectUrl={cal.data?.state === 'not_connected' ? cal.data.connectUrl : undefined} />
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
            {shown && <Detail item={shown} chat={chat} source={calendar?.connector} />}
            {calendar?.incomplete && <p className="today-note">Some of today's calendar could not be shown.</p>}
          </div>
        </div>
      )}
    </section>
  )
}
