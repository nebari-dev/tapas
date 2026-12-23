import { describe, expect, it } from 'vitest'
import { ago, fromNow } from './ago'

const now = Date.parse('2026-10-31T12:00:00Z')
const before = (seconds: number) => new Date(now - seconds * 1000).toISOString()

describe('ago', () => {
  it('says just now under a minute', () => expect(ago(before(20), now)).toBe('just now'))
  it('counts minutes, hours and days', () => {
    expect(ago(before(60), now)).toBe('1 minute ago')
    expect(ago(before(5 * 60), now)).toBe('5 minutes ago')
    expect(ago(before(3 * 3600), now)).toBe('3 hours ago')
    expect(ago(before(2 * 86400), now)).toBe('2 days ago')
  })
  it('says just now for a time a little ahead of the clock', () => expect(ago(before(-30), now)).toBe('just now'))
  it('gives an empty text for no or a broken time', () => {
    expect(ago(undefined, now)).toBe('')
    expect(ago('not a time', now)).toBe('')
  })
})

describe('fromNow', () => {
  const after = (seconds: number) => new Date(now + seconds * 1000).toISOString()
  it('counts days, hours and minutes ahead', () => {
    expect(fromNow(after(6 * 86400 + 60), now)).toBe('in 6 days')
    expect(fromNow(after(3 * 3600), now)).toBe('in 3 hours')
    expect(fromNow(after(5 * 60), now)).toBe('in 5 minutes')
  })
  it('says under a minute for a time about to come', () => expect(fromNow(after(20), now)).toBe('in under a minute'))
  it('gives an empty text for a time gone, or no or a broken time', () => {
    expect(fromNow(after(-5), now)).toBe('')
    expect(fromNow(undefined, now)).toBe('')
    expect(fromNow('not a time', now)).toBe('')
  })
})
