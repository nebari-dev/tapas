import { act } from '@testing-library/react'
import { vi } from 'vitest'

const realTimeout = globalThis.setTimeout
const realNow = performance.now.bind(performance)

/**
 * Lets the fake clock pass, a step at a time, until check no longer throws,
 * and returns what it returns. Requests are answered and code is loaded in
 * real time, so one long jump can end before the timer it is meant for has
 * even begun (a retry after an answer, a poll after a first read): between
 * the steps real time passes too, up to 4 s in all.
 */
export async function passUntil<T>(check: () => T, stepMs = 500): Promise<T> {
  const start = realNow()
  for (;;) {
    await act(async () => {
      await vi.advanceTimersByTimeAsync(stepMs)
      await new Promise((r) => realTimeout(r, 20))
    })
    try {
      return check()
    } catch (e) {
      if (realNow() - start > 4000) throw e
    }
  }
}
