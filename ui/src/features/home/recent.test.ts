import { describe, expect, it } from 'vitest'
import type { Workspace } from '../../api'
import { allReady, ws } from '../../test/fixtures'
import { recentApps, usedLabel } from './recent'

// Thursday, December 3, 2026, at 10:00 local time.
const now = new Date(2026, 11, 3, 10, 0)
const at = (y: number, m: number, d: number, h = 9) => new Date(y, m, d, h).toISOString()

describe('usedLabel', () => {
  it('names the day in the person’s calendar', () => {
    expect(usedLabel(at(2026, 11, 3, 1), now)).toBe('Today')
    expect(usedLabel(at(2026, 11, 2, 23), now)).toBe('Yesterday')
    expect(usedLabel(at(2026, 10, 30), now)).toBe('This week') // Monday
    expect(usedLabel(at(2026, 10, 28), now)).toBe('Last 7 days') // the Saturday before
    expect(usedLabel(at(2026, 10, 20), now)).toMatch(/Nov/)
    expect(usedLabel(at(2025, 10, 20), now)).toMatch(/2025/)
  })

  it('says an app nobody opened yet was not opened', () => {
    expect(usedLabel(undefined, now)).toBe('Not opened yet')
    expect(usedLabel('not a date', now)).toBe('Not opened yet')
  })
})

describe('recentApps', () => {
  const app = (name: string, over: Partial<Workspace>) => ws(name, name, 'Running', allReady(), over)

  it('puts the most recently used first, falls back to when an app was made, and leaves out previews and the chat app', () => {
    const items = [
      app('old', { createdAt: at(2026, 0, 1), lastActiveAt: at(2026, 5, 1) }),
      app('fresh', { createdAt: at(2026, 11, 2) }),
      app('busy', { createdAt: at(2025, 0, 1), lastActiveAt: at(2026, 11, 3) }),
      app('preview', { createdAt: at(2026, 11, 3), lastActiveAt: at(2026, 11, 3, 11), previewOf: { name: 'busy', pullNumber: 4 } }),
      app('mid', { createdAt: at(2026, 0, 1), lastActiveAt: at(2026, 10, 1) }),
      app('last', { createdAt: at(2024, 0, 1) }),
      app('chat', { createdAt: at(2026, 11, 3), lastActiveAt: at(2026, 11, 3, 12), kind: 'chat' }),
    ]
    expect(recentApps(items).map((w) => w.name)).toEqual(['busy', 'fresh', 'mid'])
  })

  it('puts running apps first, each group the most recently used first', () => {
    const stopped = (name: string, over: Partial<Workspace>) => ws(name, name, 'Stopped', allReady(), over)
    const items = [
      stopped('latest', { lastActiveAt: at(2026, 11, 3) }),
      app('older', { lastActiveAt: at(2026, 10, 1) }),
      stopped('next', { lastActiveAt: at(2026, 11, 2) }),
      app('newer', { lastActiveAt: at(2026, 11, 1) }),
    ]
    expect(recentApps(items).map((w) => w.name)).toEqual(['newer', 'older', 'latest'])
  })
})
