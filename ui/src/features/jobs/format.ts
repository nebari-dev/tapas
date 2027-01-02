import cronstrue from 'cronstrue'
import type { Engine, JobView, RunView, ScheduleView, Template } from '../../api'
import type { Status } from '../../components/Pill'

/** Whether the locale (the reader's when not given) tells time on a 12 hour clock. */
function uses12Hour(locale?: string): boolean {
  const cycle = new Intl.DateTimeFormat(locale, { hour: 'numeric' }).resolvedOptions().hourCycle
  return cycle === 'h11' || cycle === 'h12'
}

/** The schedule in words on the reader's clock ("At 06:00, only on Monday"); the expression itself when it cannot be read. */
export function cronText(cron: string, locale?: string): string {
  try {
    return cronstrue.toString(cron, { throwExceptionOnParseError: true, use24HourTimeFormat: !uses12Hour(locale) })
  } catch {
    return cron
  }
}

const DAYS = ['Sundays', 'Mondays', 'Tuesdays', 'Wednesdays', 'Thursdays', 'Fridays', 'Saturdays']
const ORDINAL: Partial<Record<Intl.LDMLPluralRule, string>> = { one: 'st', two: 'nd', few: 'rd' }
const ordinal = (n: number) => `${n}${ORDINAL[new Intl.PluralRules('en', { type: 'ordinal' }).select(n)] ?? 'th'}`

/** The days of a cron schedule in words ("Every weekday", "Mondays and Thursdays", "Monthly on the 1st"); undefined for any it has no short words for. */
function cronDays(dom: string, month: string, dow: string): string | undefined {
  if (month !== '*') return undefined
  if (dow === '*') {
    if (dom === '*') return 'Every day'
    return /^([1-9]|[12]\d|3[01])$/.test(dom) ? `Monthly on the ${ordinal(Number(dom))}` : undefined
  }
  if (dom !== '*') return undefined
  if (dow === '1-5' || dow === '1,2,3,4,5') return 'Every weekday'
  if (!/^[0-7](,[0-7])*$/.test(dow)) return undefined
  return new Intl.ListFormat('en').format(dow.split(',').map((d) => DAYS[Number(d) % 7]))
}

/**
 * A schedule in the few words a card has room for: "Every weekday at 7:30 AM",
 * on the reader's clock. The zone is named only when it is not the reader's
 * own. A schedule with no short words reads as cronText has it.
 */
export function scheduleText(
  { cron, timeZone }: Pick<ScheduleView, 'cron' | 'timeZone'>,
  locale?: string,
  readerZone = Intl.DateTimeFormat().resolvedOptions().timeZone,
): string {
  const [minute = '', hour = '', dom = '', month = '', dow = ''] = cron.trim().split(/\s+/)
  const days = cronDays(dom, month, dow)
  const timed = /^[0-5]?\d$/.test(minute) && /^([01]?\d|2[0-3])$/.test(hour)
  const time = new Date(Date.UTC(2000, 0, 1, Number(hour), Number(minute)))
  const text =
    days && timed ? `${days} at ${time.toLocaleTimeString(locale, { hour: 'numeric', minute: '2-digit', timeZone: 'UTC' })}` : cronText(cron, locale)
  return timeZone === readerZone ? text : `${text} ${timeZone}`
}

function inZone(iso: string, timeZone: string, withDate: boolean, withYear = false): string {
  const d = new Date(iso)
  if (Number.isNaN(d.getTime())) return ''
  try {
    const opts: Intl.DateTimeFormatOptions = { hour: '2-digit', minute: '2-digit', hourCycle: 'h23', timeZone }
    if (withDate) Object.assign(opts, { weekday: 'short', day: 'numeric', month: 'short' })
    if (withYear) opts.year = 'numeric'
    return `${new Intl.DateTimeFormat('en-GB', opts).format(d)} ${timeZone}`
  } catch {
    return ''
  }
}

/** A time always with its zone: "Mon 2 Nov, 06:00 Europe/Berlin" (UTC when the job has no schedule). */
export function when(iso: string | undefined, timeZone = 'UTC'): string {
  return iso ? inZone(iso, timeZone, true) : ''
}

/** Whether the job starts no run by itself: its schedule is paused or, for a copy that events start, it is. */
export const isPaused = (job: Pick<JobView, 'paused' | 'schedule'>): boolean => !!(job.paused || job.schedule?.paused)

/** "05:00 UTC" style text for the same instant. */
export function whenUtc(iso: string): string {
  return inZone(iso, 'UTC', true)
}

/** "Sun, 31 Jan 2027, 18:00 UTC": for a date that may be far off, such as when an approval ends. */
export function dateUtc(iso: string): string {
  return inZone(iso, 'UTC', true, true)
}

/** "10 succeeded, 2 failed": the strip's text alternative, counted in the order outcomes first appear. */
export function outcomeSummary(recent: string[]): string {
  const counts = new Map<string, number>()
  for (const o of recent) counts.set(o, (counts.get(o) ?? 0) + 1)
  return [...counts].map(([o, n]) => `${n} ${o.toLowerCase()}`).join(', ')
}

const FAILED = new Set(['Failed', 'TimedOut', 'Lost', 'Missed'])

export const isFailedOutcome = (outcome: string): boolean => FAILED.has(outcome)

/** The pill colour for a run outcome. */
export function outcomeStatus(outcome: string): Status {
  if (outcome === 'Succeeded') return 'running'
  if (outcome === 'Running') return 'starting'
  if (FAILED.has(outcome)) return 'failed'
  if (outcome === 'Skipped' || outcome === 'Cancelled') return 'stopped'
  return 'pending'
}

/** "TimedOut" as "Timed out". */
export function outcomeLabel(outcome: string): string {
  return outcome.replace(/([a-z])([A-Z])/g, '$1 $2').replace(/ [A-Z]/g, (m) => m.toLowerCase())
}

const TRIGGER_LABELS: Record<RunView['trigger'], string> = { answer: 'After an answer', event: 'From an event', manual: 'Started by hand', schedule: 'On schedule' }

/** What started a run, in words. */
export const triggerLabel = (trigger: RunView['trigger']): string => TRIGGER_LABELS[trigger]

/** "1m 30s" between a run's start and finish; empty until both are known. */
export function duration(run: Pick<RunView, 'startTime' | 'finishTime'>): string {
  if (!run.startTime || !run.finishTime) return ''
  return inWords(Date.parse(run.finishTime) - Date.parse(run.startTime))
}

/** A span of milliseconds as "1m 30s", to the second; empty when it is not one. */
export function inWords(ms: number): string {
  const s = Math.round(ms / 1000)
  if (!(s >= 0)) return ''
  if (s < 60) return `${s}s`
  const m = Math.floor(s / 60)
  return m < 60 ? `${m}m ${s % 60}s` : `${Math.floor(m / 60)}h ${m % 60}m`
}

/** Engines a template offers, in the template's order. */
export function templateEngines(t: Template | undefined, engines: Engine[]): Engine[] {
  const ids = t?.jobs?.engines ?? []
  return ids.map((id) => engines.find((e) => e.id === id)).filter((e): e is Engine => !!e)
}

/** The engine that runs a file, chosen by its extension from the template's engines. */
export function engineForFile(path: string, offered: Engine[]): Engine | undefined {
  const lower = path.toLowerCase()
  return offered.find((e) => (e.extensions ?? []).some((x) => lower.endsWith(x.toLowerCase())))
}

/** The kind whose logo stands for an engine; unknown engines get the neutral terminal mark. */
export function engineKind(engine: string): string {
  return engine === 'papermill' ? 'jupyterlab' : engine
}

/** Where one run of a workflow is shown (RunPage). */
export const runPath = (name: string, run: string) => `/jobs/${encodeURIComponent(name)}/runs/${encodeURIComponent(run)}`
