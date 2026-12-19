import { describe, expect, it } from 'vitest'
import type { Update } from '../home/news'
import { byDay, dayLabel } from './days'
import { prunedJobs, weeks } from './queries'

// Saturday, December 19, 2026, at noon.
const NOW = new Date(2026, 11, 19, 12)
const at = (d: number, h = 9) => new Date(2026, 11, d, h).getTime()

describe('dayLabel', () => {
  it('names today, yesterday, the days of the week, then the date', () => {
    expect(dayLabel(at(19), NOW)).toBe('Today')
    expect(dayLabel(at(18, 23), NOW)).toBe('Yesterday')
    expect(dayLabel(at(14), NOW)).toBe('Monday')
    expect(dayLabel(at(2), NOW)).toBe('December 2')
    expect(dayLabel(new Date(2025, 10, 30).getTime(), NOW)).toBe('November 30, 2025')
  })
})

describe('byDay', () => {
  it('groups updates, newest first, by their day', () => {
    const u = (key: string, t: number) => ({ key, at: t }) as Update
    expect(byDay([u('a', at(19, 10)), u('b', at(19, 8)), u('c', at(17)), u('d', 0)], NOW).map((g) => [g.day, g.items.map((i) => i.key)])).toEqual([
      ['Today', ['a', 'b']],
      ['Thursday', ['c']],
      ['Earlier', ['d']],
    ])
  })
})

describe('weeks', () => {
  it('covers the span before now in ranges of at most a week, newest first', () => {
    const now = Date.parse('2026-12-19T12:00:00Z')
    const got = weeks(now, 30 * 86400_000)
    expect(got).toHaveLength(5)
    expect(got[0].to).toBe('2026-12-19T12:00:00.000Z')
    expect(got[got.length - 1].from).toBe('2026-11-19T12:00:00.000Z')
    for (const r of got) expect(Date.parse(r.to) - Date.parse(r.from)).toBeLessThanOrEqual(7 * 86400_000)
  })

  it('rounds now down to the minute, so visits within it ask for the same ranges', () => {
    const a = weeks(Date.parse('2026-12-19T12:00:05Z'), 30 * 86400_000)
    const b = weeks(Date.parse('2026-12-19T12:00:55Z'), 30 * 86400_000)
    expect(a).toEqual(b)
    expect(a[0].to).toBe('2026-12-19T12:00:00.000Z')
  })
})

describe('prunedJobs', () => {
  it('names the jobs whose kept runs start inside the span, each once', () => {
    const now = Date.parse('2026-12-19T12:00:00Z')
    const r = (job: string, runsFrom?: string) => ({ job, runsFrom, runs: [], scheduled: [], moreScheduled: false })
    expect(prunedJobs([r('hourly', '2026-12-18T10:00:00Z'), r('hourly', '2026-12-18T10:00:00Z'), r('weekly'), r('old', '2026-10-01T00:00:00Z')], now, 30 * 86400_000)).toEqual(['hourly'])
  })
})
