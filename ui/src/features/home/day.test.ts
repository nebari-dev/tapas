import { describe, expect, it } from 'vitest'
import type { CalendarEvent, JobRuns, JobView, RunView } from '../../api'
import { dayItems, dayKey, dayName, dayWords, firstSelected, olderRunsGone, pickDay, scrollToShow, STATUS_LABEL, weekDays } from './day'

// Thursday, December 3, 2026, at 10:00 local time.
const now = new Date(2026, 11, 3, 10, 0)
const at = (d: number, h: number) => new Date(2026, 11, d, h).toISOString()

const run = (over: Partial<RunView>): RunView => ({ id: 'r1', outcome: 'Succeeded', trigger: 'schedule', outputs: [], ...over })

function job(name: string, over: Partial<JobView> = {}): JobView {
  return {
    name,
    displayName: name,
    engine: 'papermill',
    source: 'a.ipynb',
    template: 'python-jobs',
    phase: 'Ready',
    recent: [],
    nextRuns: [],
    schedule: { cron: '0 9 * * *', timeZone: 'UTC', concurrency: 'Forbid', paused: false },
    ...over,
  }
}

describe('dayItems', () => {
  it('lists today’s latest runs and next runs by time, the first one to come as Next', () => {
    const items = dayItems(
      [
        job('brief', { lastRun: run({ scheduledTime: at(3, 9) }), nextRuns: [at(4, 9)] }),
        job('sync', { nextRuns: [at(3, 15), at(3, 18)] }),
        job('report', { nextRuns: [at(3, 12)] }),
        job('broken', { lastRun: run({ id: 'r2', outcome: 'Failed', startTime: at(3, 8) }) }),
      ],
      now,
    )
    expect(items.map((i) => [i.kind === 'run' && i.job.name, i.status, i.at.getHours()])).toEqual([
      ['broken', 'failed', 8],
      ['brief', 'done', 9],
      ['report', 'next', 12],
      ['sync', 'later', 15],
    ])
  })

  it('leaves out runs of other days, runs already past, and paused schedules', () => {
    const items = dayItems(
      [
        job('yesterday', { lastRun: run({ scheduledTime: at(2, 9) }) }),
        job('past', { nextRuns: [at(3, 8)] }),
        job('paused', { nextRuns: [at(3, 12)], schedule: { cron: '0 12 * * *', timeZone: 'UTC', concurrency: 'Forbid', paused: true } }),
        job('on-demand', { schedule: undefined, nextRuns: null }),
      ],
      now,
    )
    expect(items).toEqual([])
  })

  it('shows a run going now as Running, and opens on the next run first', () => {
    const items = dayItems([job('live', { lastRun: run({ outcome: 'Running', startTime: at(3, 10) }) }), job('later', { nextRuns: [at(3, 14)] })], now)
    expect(items.map((i) => i.status)).toEqual(['running', 'next'])
    expect(firstSelected(items)?.key).toBe('later:next')
    expect(firstSelected(items.slice(0, 1))?.key).toBe('live:r1')
  })
})

const atMin = (d: number, h: number, m = 0) => new Date(2026, 11, d, h, m).toISOString()

function meeting(id: string, from: [number, number], to: [number, number], over: Partial<CalendarEvent> = {}): CalendarEvent {
  return { id, title: id, start: atMin(3, ...from), end: atMin(3, ...to), allDay: false, rsvp: 'going', attendees: [], attendeeCount: 0, ...over }
}

describe('dayItems with meetings', () => {
  it('lists meetings and runs together by time, each kind for what it is', () => {
    const items = dayItems(
      [job('brief', { lastRun: run({ scheduledTime: at(3, 9) }) }), job('sync', { nextRuns: [at(3, 15)] })],
      now,
      [meeting('standup', [9, 30], [9, 45]), meeting('review', [13, 0], [14, 0])],
    )
    expect(items.map((i) => [i.kind, i.kind === 'meeting' ? i.event.id : i.job.name, i.status])).toEqual([
      ['run', 'brief', 'done'],
      ['meeting', 'standup', 'done'],
      ['meeting', 'review', 'next'],
      ['run', 'sync', 'later'],
    ])
  })

  it('marks every item that starts next at the same time as Next, but never a declined meeting', () => {
    const items = dayItems([job('sync', { nextRuns: [at(3, 11)] })], now, [
      meeting('pipeline', [11, 0], [11, 30]),
      meeting('halcyon', [11, 0], [12, 0], { rsvp: 'maybe' }),
      meeting('skipped', [10, 30], [11, 0], { rsvp: 'declined' }),
      meeting('later', [15, 0], [16, 0]),
    ])
    const status = Object.fromEntries(items.map((i) => [i.kind === 'meeting' ? i.event.id : i.job.name, i.status]))
    expect(status).toEqual({ skipped: 'later', pipeline: 'next', halcyon: 'next', sync: 'next', later: 'later' })
  })

  it('shows a meeting going on now as now, and opens on it when nothing is next', () => {
    const items = dayItems([], now, [meeting('earlier', [8, 0], [9, 0]), meeting('call', [9, 30], [10, 30])])
    expect(items.map((i) => i.status)).toEqual(['done', 'now'])
    expect(firstSelected(items)?.key).toBe(items[1].key)
  })

  it('marks overlapping meetings as a clash, unless declined, and never a run', () => {
    const items = dayItems([job('sync', { nextRuns: [at(3, 11)] })], now, [
      meeting('pipeline', [11, 0], [11, 30]),
      meeting('halcyon', [11, 15], [12, 0]),
      meeting('lunch', [11, 0], [12, 0], { rsvp: 'declined' }),
      meeting('after', [12, 0], [12, 30]),
    ])
    const clash = Object.fromEntries(items.map((i) => [i.kind === 'meeting' ? i.event.id : i.job.name, i.kind === 'meeting' && i.clash]))
    expect(clash).toEqual({ pipeline: true, halcyon: true, lunch: false, sync: false, after: false })
  })

  it('opens first on the next meeting not declined, even when a workflow runs before it', () => {
    const items = dayItems([job('sync', { nextRuns: [at(3, 11)] })], now, [
      meeting('over', [9, 0], [9, 30]),
      meeting('skipped', [11, 0], [11, 30], { rsvp: 'declined' }),
      meeting('review', [14, 0], [15, 0]),
    ])
    expect(firstSelected(items)?.key).toBe('meeting:review')
    // A meeting going on now comes before one still to come.
    const live = dayItems([], now, [meeting('call', [9, 30], [10, 30]), meeting('review', [14, 0], [15, 0])])
    expect(firstSelected(live)?.key).toBe('meeting:call')
  })

  it('leaves out all-day events and other days', () => {
    const items = dayItems([], now, [
      { ...meeting('holiday', [0, 0], [0, 0]), allDay: true, start: '2026-12-03', end: '2026-12-04' },
      { ...meeting('tomorrow', [9, 0], [10, 0]), start: atMin(4, 9), end: atMin(4, 10) },
    ])
    expect(items).toEqual([])
  })
})

describe('dayItems on another day of the week', () => {
  const jobs = [
    job('brief', { lastRun: run({ scheduledTime: at(2, 9) }), nextRuns: [at(4, 9)] }),
    job('broken', { lastRun: run({ id: 'r2', outcome: 'Failed', startTime: at(2, 8) }) }),
    job('sync', { nextRuns: [at(3, 15), at(4, 15)] }),
  ]

  it('lists the day before: its latest runs and its meetings, all over', () => {
    const items = dayItems(jobs, now, [{ ...meeting('retro', [0, 0], [0, 0]), start: atMin(2, 14), end: atMin(2, 15) }], new Date(2026, 11, 2))
    expect(items.map((i) => [i.kind === 'meeting' ? i.event.id : i.job.name, i.status])).toEqual([
      ['broken', 'failed'],
      ['brief', 'done'],
      ['retro', 'done'],
    ])
  })

  it('lists the day after: its runs to come and its meetings, none of them Next', () => {
    const items = dayItems(jobs, now, [{ ...meeting('plan', [0, 0], [0, 0]), start: atMin(4, 10), end: atMin(4, 11) }], new Date(2026, 11, 4))
    expect(items.map((i) => [i.kind === 'meeting' ? i.event.id : i.job.name, i.status])).toEqual([
      ['brief', 'later'],
      ['plan', 'later'],
      ['sync', 'later'],
    ])
    expect(firstSelected(items)?.key).toBe('meeting:plan')
  })
})

describe('dayItems on another day, from the runs of that day', () => {
  const hourly = job('hourly', { schedule: { cron: '0 * * * *', timeZone: 'UTC', concurrency: 'Forbid', paused: false }, nextRuns: [at(3, 11), at(3, 12), at(3, 13)] })
  const ranges = (over: Partial<JobRuns>): JobRuns[] => [{ job: 'hourly', runs: [], scheduled: [], moreScheduled: false, ...over }]

  it('shows a job that runs often once on a day to come: at its first time that day', () => {
    const scheduled = [at(4, 0), at(4, 1), at(4, 2)]
    const items = dayItems([hourly], now, [], new Date(2026, 11, 4), ranges({ scheduled }))
    expect(items.map((i) => [i.key, i.status, i.at.getHours()])).toEqual([['hourly:next', 'later', 0]])
  })

  it('shows a job once on a day gone by: its last run that day, as it went', () => {
    const runs = [run({ id: 'r9', outcome: 'Failed', scheduledTime: at(2, 22) }), run({ id: 'r8', scheduledTime: at(2, 21) })]
    const items = dayItems([hourly], now, [], new Date(2026, 11, 2), ranges({ runs }))
    expect(items.map((i) => [i.key, i.status, i.at.getHours()])).toEqual([['hourly:r9', 'failed', 22]])
  })

  it('leaves out a job the range does not list', () => {
    expect(dayItems([hourly, job('gone')], now, [], new Date(2026, 11, 4), ranges({ scheduled: [at(4, 9)] })).map((i) => i.key)).toEqual(['hourly:next'])
  })
})

describe('olderRunsGone', () => {
  it('is true when a job no longer keeps runs from the start of the day', () => {
    const day = new Date(2026, 11, 1)
    const r = (runsFrom?: string): JobRuns => ({ job: 'j', runs: [], scheduled: [], moreScheduled: false, runsFrom })
    expect(olderRunsGone([r(), r(at(1, 6))], day)).toBe(true)
    expect(olderRunsGone([r(), r(new Date(2026, 10, 30, 6).toISOString())], day)).toBe(false)
    expect(olderRunsGone([], day)).toBe(false)
  })
})

describe('the day shown', () => {
  it('is a day of this week by its date, else today', () => {
    expect(dayKey(new Date(2026, 11, 1, 18))).toBe('2026-12-01')
    expect(pickDay('2026-12-01', now)).toEqual(new Date(2026, 11, 1))
    expect(pickDay('2026-12-03', now)).toEqual(new Date(2026, 11, 3))
    // Next week, a weekend day on a weekday, and words are today.
    for (const p of ['2026-12-07', '2026-12-05', 'monday', '', null]) expect(pickDay(p, now)).toEqual(new Date(2026, 11, 3))
  })

  it('is named Today, Yesterday, Tomorrow, or by its weekday', () => {
    const name = (d: number) => [dayName(new Date(2026, 11, d), now), dayWords(new Date(2026, 11, d), now)]
    expect(name(3)).toEqual(['Today', 'today'])
    expect(name(2)).toEqual(['Yesterday', 'yesterday'])
    expect(name(4)).toEqual(['Tomorrow', 'tomorrow'])
    const monday = new Date(2026, 10, 30)
    const long = monday.toLocaleDateString(undefined, { weekday: 'long' })
    expect([dayName(monday, now), dayWords(monday, now)]).toEqual([long, `on ${long}`])
  })
})

describe('STATUS_LABEL', () => {
  it('names only a run to come next, one going now, and one that failed', () => {
    expect(STATUS_LABEL).toEqual({ next: 'Next', running: 'Running', failed: 'Failed' })
  })
})

describe('scrollToShow', () => {
  // A list 300 high that fades out over its last 40.
  const view = { scrollTop: 100, height: 300 }
  it('leaves a row that is in view where it is', () => {
    expect(scrollToShow({ top: 120, bottom: 190 }, view, 40)).toBeUndefined()
  })
  it('scrolls up to a row above the view', () => {
    expect(scrollToShow({ top: 20, bottom: 90 }, view, 40)).toBe(20)
  })
  it('scrolls down until a row below clears the fade', () => {
    expect(scrollToShow({ top: 340, bottom: 410 }, view, 40)).toBe(150)
  })
  it('counts a row under the fade as out of view', () => {
    expect(scrollToShow({ top: 300, bottom: 370 }, view, 40)).toBe(110)
  })
})

describe('weekDays', () => {
  it('is Monday to Friday on a weekday, through Sunday at the weekend', () => {
    expect(weekDays(now).map((d) => d.getDate())).toEqual([30, 1, 2, 3, 4])
    expect(weekDays(new Date(2026, 11, 6, 10)).map((d) => d.getDate())).toEqual([30, 1, 2, 3, 4, 5, 6])
  })
})
