import { describe, expect, it } from 'vitest'
import { cronText, scheduleText } from './format'

describe('cronText', () => {
  it('reads times on the reader clock: 24 hour where the locale uses it', () => {
    expect(cronText('30 1 * * *', 'en-GB')).toBe('At 01:30')
    expect(cronText('0 18 * * 1', 'de-DE')).toBe('At 18:00, only on Monday')
  })

  it('and 12 hour where the locale uses that', () => {
    expect(cronText('30 1 * * *', 'en-US')).toBe('At 01:30 AM')
  })

  it('gives back an expression it cannot read', () => {
    expect(cronText('nope', 'en-GB')).toBe('nope')
  })
})

describe('scheduleText', () => {
  // Intl puts a narrow no-break space before AM and PM.
  const say = (cron: string, locale = 'en-US', timeZone = 'UTC') => scheduleText({ cron, timeZone }, locale, 'UTC').replace(/\s/g, ' ')

  it('says everyday schedules the way people do', () => {
    expect(say('30 7 * * 1-5')).toBe('Every weekday at 7:30 AM')
    expect(say('30 7 * * 1,2,3,4,5')).toBe('Every weekday at 7:30 AM')
    expect(say('0 9 * * *')).toBe('Every day at 9:00 AM')
    expect(say('0 16 * * 5')).toBe('Fridays at 4:00 PM')
    expect(say('0 16 * * 7')).toBe('Sundays at 4:00 PM')
    expect(say('0 8 * * 1,4')).toBe('Mondays and Thursdays at 8:00 AM')
    expect(say('0 8 1 * *')).toBe('Monthly on the 1st at 8:00 AM')
    expect(say('0 8 12 * *')).toBe('Monthly on the 12th at 8:00 AM')
    expect(say('0 8 23 * *')).toBe('Monthly on the 23rd at 8:00 AM')
  })

  it('uses the reader clock, and names a zone that is not the reader one', () => {
    expect(say('0 16 * * 5', 'en-GB')).toBe('Fridays at 16:00')
    expect(say('0 16 * * 5', 'en-GB', 'Europe/Berlin')).toBe('Fridays at 16:00 Europe/Berlin')
  })

  it('leaves the rest to cronText', () => {
    expect(say('*/5 * * * *')).toBe('Every 5 minutes')
    expect(say('0 8 1 * 1')).toBe(cronText('0 8 1 * 1', 'en-US'))
    expect(say('0 25 * * *')).toBe(cronText('0 25 * * *', 'en-US'))
    expect(say('nope')).toBe('nope')
  })
})
