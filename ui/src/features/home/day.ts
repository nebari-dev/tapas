import type { CalendarEvent, JobRuns, JobView, RunView } from '../../api'
import { isFailedOutcome } from '../jobs/format'
import { isRunning } from '../jobs/queries'

/**
 * Where an item of the day stands: over (Done, or Failed for a run), going
 * (Running for a run, Now for a meeting), the very next (Next), or later on
 * (Later).
 */
export type DayStatus = 'done' | 'failed' | 'running' | 'now' | 'next' | 'later'

interface DayBase {
  key: string
  at: Date
  status: DayStatus
}

/** A workflow run on today's list: the latest run when it was today, or the next one still to come today. */
export interface RunItem extends DayBase {
  kind: 'run'
  job: JobView
  /** The run itself, for runs that started; none for one still to come. */
  run?: RunView
}

/** A meeting of today's calendar, timed (all-day events are left out). */
export interface MeetingItem extends DayBase {
  kind: 'meeting'
  event: CalendarEvent
  end: Date
  /** It overlaps another meeting, and neither is declined. */
  clash: boolean
}

export type DayItem = RunItem | MeetingItem

function sameDay(a: Date, b: Date): boolean {
  return a.getFullYear() === b.getFullYear() && a.getMonth() === b.getMonth() && a.getDate() === b.getDate()
}

function parse(iso: string | undefined): Date | undefined {
  if (!iso) return undefined
  const d = new Date(iso)
  return Number.isNaN(d.getTime()) ? undefined : d
}

/** When a run belongs: the slot it was scheduled for, else when it started. */
const runTime = (run: RunView | undefined) => parse(run?.scheduledTime ?? run?.startTime)

/**
 * Each job's latest run and its times to come, from the job list (today),
 * or from the day's runs (another day): the latest run that day, newest
 * first in `runs`, and the times still to come that day.
 */
function runSources(jobs: JobView[], day: Date, ranges?: JobRuns[]): { job: JobView; run?: RunView; next: string[] }[] {
  if (!ranges) return jobs.map((job) => ({ job, run: job.lastRun, next: job.nextRuns ?? [] }))
  const byName = new Map(ranges.map((r) => [r.job, r]))
  return jobs.flatMap((job) => {
    const r = byName.get(job.name)
    if (!r) return []
    const run = (r.runs ?? []).find((x) => {
      const t = runTime(x)
      return !!t && sameDay(t, day)
    })
    return [{ job, run, next: r.scheduled ?? [] }]
  })
}

/** A day's workflow runs: each job's latest run when it was that day, and its next run when that is still to come that day. */
function runItems(jobs: JobView[], now: Date, day: Date, ranges?: JobRuns[]): RunItem[] {
  const items: RunItem[] = []
  for (const { job, run, next: times } of runSources(jobs, day, ranges)) {
    const ran = runTime(run)
    if (run && ran && sameDay(ran, day)) {
      const status: DayStatus = isRunning(run) ? 'running' : isFailedOutcome(run.outcome) ? 'failed' : 'done'
      items.push({ kind: 'run', key: `${job.name}:${run.id}`, job, at: ran, status, run })
    }
    if (job.schedule?.paused) continue
    const next = times
      .map((t) => parse(t))
      .find((d): d is Date => !!d && d.getTime() > now.getTime() && sameDay(d, day))
    if (next) items.push({ kind: 'run', key: `${job.name}:next`, job, at: next, status: 'later' })
  }
  return items
}

/** A day's timed meetings, with where each stands and whether it clashes with another that is not declined. */
function meetingItems(events: CalendarEvent[], now: Date, day: Date): MeetingItem[] {
  const items: MeetingItem[] = []
  for (const event of events) {
    const at = parse(event.start)
    const end = parse(event.end)
    if (event.allDay || !at || !end || !sameDay(at, day)) continue
    const status: DayStatus = end <= now ? 'done' : at <= now ? 'now' : 'later'
    items.push({ kind: 'meeting', key: `meeting:${event.id}`, event, at, end, status, clash: false })
  }
  const going = items.filter((m) => m.event.rsvp !== 'declined')
  for (const m of going) {
    m.clash = going.some((o) => o !== m && o.at < m.end && m.at < o.end)
  }
  return items
}

/**
 * A day's workflow runs and meetings, by time, on the person's clock: today's
 * unless another day of the week is given. A job that runs often shows its
 * latest and its next run that day, not every run: from the job list, or,
 * given `ranges` (the day's runs from GET /api/job-runs), from those. Today, every item still to come that starts
 * at the earliest such time is Next, so two meetings at the same time are
 * both Next; a declined meeting never is. The others still to come are Later.
 */
export function dayItems(jobs: JobView[], now = new Date(), events: CalendarEvent[] = [], day = now, ranges?: JobRuns[]): DayItem[] {
  const items: DayItem[] = [...runItems(jobs, now, day, ranges), ...meetingItems(events, now, day)]
  items.sort((a, b) => a.at.getTime() - b.at.getTime())
  if (!sameDay(day, now)) return items
  const upcoming = items.filter((i) => i.status === 'later' && !(i.kind === 'meeting' && i.event.rsvp === 'declined'))
  const first = upcoming[0]?.at.getTime()
  for (const i of upcoming) if (i.at.getTime() === first) i.status = 'next'
  return items
}

/** The status at the end of a row, for the runs that need one: the next, one going now, and one that failed (shown as a pill). */
export const STATUS_LABEL: Partial<Record<DayStatus, string>> = {
  next: 'Next',
  running: 'Running',
  failed: 'Failed',
}

/**
 * Where to scroll a list so a row shows in full, or undefined when it does
 * already. The last `fade` of the view is under the list's fade, so a row
 * there counts as out of view. Rows and view are in the list's own pixels.
 */
export function scrollToShow(row: { top: number; bottom: number }, view: { scrollTop: number; height: number }, fade = 0): number | undefined {
  if (row.top < view.scrollTop) return row.top
  const end = view.scrollTop + view.height - fade
  if (row.bottom > end) return row.bottom - view.height + fade
  return undefined
}

/**
 * The row to open first: the next meeting, one going on now first, as the
 * design's pane does; else the next item, else one going on now, else the
 * latest. A declined meeting is never opened first.
 */
export function firstSelected(items: DayItem[]): DayItem | undefined {
  return (
    items.find((i) => i.kind === 'meeting' && i.status !== 'done' && i.event.rsvp !== 'declined') ??
    items.find((i) => i.status === 'next') ??
    items.find((i) => i.status === 'running' || i.status === 'now') ??
    items.at(-1)
  )
}

/** The weekdays around today, Monday first: Monday to Friday, through Sunday when today is the weekend. */
export function weekDays(now = new Date()): Date[] {
  const monday = new Date(now.getFullYear(), now.getMonth(), now.getDate() - ((now.getDay() + 6) % 7))
  const count = now.getDay() === 0 || now.getDay() === 6 ? 7 : 5
  return Array.from({ length: count }, (_, i) => new Date(monday.getFullYear(), monday.getMonth(), monday.getDate() + i))
}

/** A day as the address names it: 2026-12-15, on the person's clock. */
export function dayKey(d: Date): string {
  const pad = (n: number) => String(n).padStart(2, '0')
  return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())}`
}

/** The day of the week strip the address names, at its midnight; today for any other or none. */
export function pickDay(key: string | null, now = new Date()): Date {
  const days = weekDays(now)
  return days.find((d) => dayKey(d) === key) ?? days.find((d) => sameDay(d, now)) ?? now
}

/** How many days the day is from today: -1 yesterday, 0 today, 1 tomorrow. */
function daysFrom(day: Date, now: Date): number {
  const midnight = (d: Date) => new Date(d.getFullYear(), d.getMonth(), d.getDate()).getTime()
  return Math.round((midnight(day) - midnight(now)) / 86_400_000)
}

const weekday = (d: Date) => d.toLocaleDateString(undefined, { weekday: 'long' })

/** The day's name as a heading: Today, Yesterday, Tomorrow, or its weekday. */
export function dayName(day: Date, now = new Date()): string {
  return { [-1]: 'Yesterday', 0: 'Today', 1: 'Tomorrow' }[daysFrom(day, now)] ?? weekday(day)
}

/** The day in a sentence: today, yesterday, tomorrow, or "on Monday". */
export function dayWords(day: Date, now = new Date()): string {
  return { [-1]: 'yesterday', 0: 'today', 1: 'tomorrow' }[daysFrom(day, now)] ?? `on ${weekday(day)}`
}

/** Whether some job no longer keeps its runs from the start of the day, so the day may miss runs that happened. */
export function olderRunsGone(ranges: JobRuns[], day: Date): boolean {
  const start = new Date(day.getFullYear(), day.getMonth(), day.getDate()).getTime()
  return ranges.some((r) => {
    const from = parse(r.runsFrom)
    return !!from && from.getTime() > start
  })
}
