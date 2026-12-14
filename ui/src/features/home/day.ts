import type { JobView, RunView } from '../../api'
import { isFailedOutcome } from '../jobs/format'
import { isRunning } from '../jobs/queries'

/** Where a run of the day stands: over (Done or Failed), going (Running), the very next one (Next), or later on (Later). */
export type DayStatus = 'done' | 'failed' | 'running' | 'next' | 'later'

/** A workflow run on today's list: the latest run when it was today, or the next one still to come today. */
export interface DayItem {
  key: string
  job: JobView
  at: Date
  status: DayStatus
  /** The run itself, for runs that started; none for one still to come. */
  run?: RunView
}

function sameDay(a: Date, b: Date): boolean {
  return a.getFullYear() === b.getFullYear() && a.getMonth() === b.getMonth() && a.getDate() === b.getDate()
}

function parse(iso: string | undefined): Date | undefined {
  if (!iso) return undefined
  const d = new Date(iso)
  return Number.isNaN(d.getTime()) ? undefined : d
}

/**
 * Today's workflow runs, by time, on the person's clock: each job's latest run
 * when it was today, and its next run when that is still to come today. A
 * job that runs often shows those two, not every run. The first run still to
 * come is Next; the ones after it are Later.
 */
export function dayItems(jobs: JobView[], now = new Date()): DayItem[] {
  const items: DayItem[] = []
  for (const job of jobs) {
    const run = job.lastRun
    const ran = parse(run?.scheduledTime ?? run?.startTime)
    if (run && ran && sameDay(ran, now)) {
      const status: DayStatus = isRunning(run) ? 'running' : isFailedOutcome(run.outcome) ? 'failed' : 'done'
      items.push({ key: `${job.name}:${run.id}`, job, at: ran, status, run })
    }
    if (job.schedule?.paused) continue
    const next = (job.nextRuns ?? [])
      .map((t) => parse(t))
      .find((d): d is Date => !!d && d.getTime() > now.getTime() && sameDay(d, now))
    if (next) items.push({ key: `${job.name}:next`, job, at: next, status: 'later' })
  }
  items.sort((a, b) => a.at.getTime() - b.at.getTime())
  const first = items.find((i) => i.status === 'later')
  if (first) first.status = 'next'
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

/** The row to open first: the next run, else the one running, else the latest. */
export function firstSelected(items: DayItem[]): DayItem | undefined {
  return items.find((i) => i.status === 'next') ?? items.find((i) => i.status === 'running') ?? items.at(-1)
}

/** The weekdays around today, Monday first: Monday to Friday, through Sunday when today is the weekend. */
export function weekDays(now = new Date()): Date[] {
  const monday = new Date(now.getFullYear(), now.getMonth(), now.getDate() - ((now.getDay() + 6) % 7))
  const count = now.getDay() === 0 || now.getDay() === 6 ? 7 : 5
  return Array.from({ length: count }, (_, i) => new Date(monday.getFullYear(), monday.getMonth(), monday.getDate() + i))
}
