import { act } from '@testing-library/react'
import { vi } from 'vitest'
import { requestsInFlight } from './api'

const realTimeout = globalThis.setTimeout
const realNow = performance.now.bind(performance)
const REAL_MS = 4000
const FAKE_MS = 8000

/**
 * Lets the fake clock pass, a step at a time, until check no longer throws,
 * and returns what it returns. Requests are answered and code is loaded in
 * real time, so one long jump can end before the timer it is meant for has
 * even begun (a retry after an answer, a poll after a first read): between
 * the steps real time passes until the mock's requests are answered, up to
 * 4 s in all. The fake clock passes 8 s at most, so that what takes much
 * longer than it should (a poll every minute, not every 2 s) is not found.
 */
export async function passUntil<T>(check: () => T, stepMs = 500): Promise<T> {
  const start = realNow()
  for (let passed = stepMs; ; passed += stepMs) {
    await act(async () => {
      await vi.advanceTimersByTimeAsync(stepMs)
      do await new Promise((r) => realTimeout(r, 20))
      while (requestsInFlight() > 0 && realNow() - start < REAL_MS)
    })
    try {
      return check()
    } catch (e) {
      if (passed >= FAKE_MS || realNow() - start >= REAL_MS) throw e
    }
  }
}
