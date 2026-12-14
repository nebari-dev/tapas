// Home's "Today": the week strip, the day's workflow runs and, beside them,
// a reading pane with one run's detail, its workflow and a chat about it. The
// pane shows the next run until a row is hovered (a preview) or clicked (it
// stays). Meetings join the list once the gateway serves calendar events.
import { Zap } from 'lucide-react'
import { type KeyboardEvent, useCallback, useLayoutEffect, useRef, useState } from 'react'
import { Link, useNavigate } from 'react-router'
import ringDark from '../../assets/home/ring-dark.svg?raw'
import ringLight from '../../assets/home/ring-light.svg?raw'
import { useDark } from '../../lib/useDark'
import { useChatStatus } from '../chat/queries'
import { chatWithPrompt } from '../chat/shell'
import { cronText, duration, outcomeLabel } from '../jobs/format'
import { useJobs } from '../jobs/queries'
import { Brushed } from './Brushed'
import { dayItems, firstSelected, scrollToShow, STATUS_LABEL, weekDays, type DayItem } from './day'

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

function DayRow({ item, selected, onSelect, onPreview }: { item: DayItem; selected: boolean; onSelect: () => void; onPreview: () => void }) {
  const label = STATUS_LABEL[item.status]
  return (
    <li>
      <button
        type="button"
        className={`today-row${selected ? ' on' : ''}`}
        aria-pressed={selected}
        data-key={item.key}
        onClick={onSelect}
        onMouseEnter={onPreview}
      >
        <span className="today-row-time">
          {item.status === 'failed' && <span className="today-row-dot" aria-hidden="true" />}
          {clock(item.at)}
        </span>
        <span className="today-row-main">
          <span className="today-row-title">{item.job.displayName || item.job.name}</span>
          <span className="today-row-meta">
            <Zap size={14} strokeWidth={1.6} aria-hidden="true" />
            Scheduled workflow
          </span>
        </span>
        {label && <span className={item.status === 'failed' ? 'today-row-pill' : `today-row-status${item.status === 'next' ? ' is-next' : ''}`}>{label}</span>}
      </button>
    </li>
  )
}

/** The small line over the pane's title: where the run sits in the day. */
const EYEBROW: Record<DayItem['status'], string> = {
  next: 'Next up',
  later: 'Later today',
  running: 'Running now',
  done: 'Earlier today',
  failed: 'Earlier today',
}

/** What the run did, or when it will: in words, from what the job list carries. */
function about(item: DayItem): string {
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

/** The chat button's words: get ready for a run to come, a summary of one that ran, help with one that failed. */
function askLabel(item: DayItem): string {
  if (!item.run) return 'Prep me'
  return item.status === 'failed' ? 'Help me fix it' : 'Summarize'
}

/** What the chat is asked about the run. */
function prompt(item: DayItem): string {
  const name = item.job.displayName || item.job.name
  if (!item.run) return `Help me get ready for my "${name}" workflow, which runs at ${clock(item.at)} today. What will it do, and is there anything I should check first?`
  if (item.status === 'failed') return `My "${name}" workflow failed today. Look at its latest run and tell me what went wrong and how to fix it.`
  return `Summarize today's run of my "${name}" workflow: what it did and what it produced.`
}

/** Where the pane's main button leads: a chat about the run, or its workflow for a person who cannot chat. */
function mainLink(item: DayItem, chat: boolean): string {
  return chat ? chatWithPrompt(prompt(item)) : `/jobs/${encodeURIComponent(item.job.name)}`
}

function Detail({ item, chat }: { item: DayItem; chat: boolean }) {
  const name = item.job.displayName || item.job.name
  const to = `/jobs/${encodeURIComponent(item.job.name)}`
  return (
    <div className="today-detail" aria-live="polite">
      {/* Keyed by the run, so a change of run fades its words in; the pane itself stays put. */}
      <div className="today-detail-in" key={item.key}>
        <p className="today-detail-eyebrow">{EYEBROW[item.status]}</p>
        <h3 className="today-detail-h">
          {name} · {clock(item.at)}
        </h3>
        <p className="today-detail-body">{about(item)}</p>
        <div className="today-detail-actions">
          {chat && (
            <Link className="btn ghost" to={to}>
              Open workflow
            </Link>
          )}
          <Link className="btn primary" to={mainLink(item, chat)}>
            {chat ? askLabel(item) : 'Open workflow'}
          </Link>
        </div>
      </div>
    </div>
  )
}

export function Today({ now }: { now: Date }) {
  const jobs = useJobs()
  const chat = useChatStatus().data?.enabled === true
  const items = dayItems(jobs.data ?? [], now)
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
      e.preventDefault()
      navigate(mainLink(items[at], chat))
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
      {!jobs.data ? (
        <div className="today-body" aria-busy="true" />
      ) : items.length === 0 ? (
        <p className="today-empty">
          No workflows run today. <Link to="/jobs">See your workflows</Link>.
        </p>
      ) : (
        <div className="today-body">
          <ul
            className={`today-list${fade ? ' fade' : ''}`}
            aria-label="Today's runs"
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
          {shown && <Detail item={shown} chat={chat} />}
        </div>
      )}
    </section>
  )
}
