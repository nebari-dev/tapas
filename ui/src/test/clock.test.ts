import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { passUntil } from './clock'

beforeEach(() => {
  vi.useFakeTimers()
})
afterEach(() => {
  vi.useRealTimers()
})

/** A page that shows its news at its next poll, every ms. */
function polled(ms: number) {
  let shown = false
  const timer = setInterval(() => (shown = true), ms)
  return {
    stop: () => clearInterval(timer),
    check: () => {
      if (!shown) throw new Error('not shown yet')
      return 'shown'
    },
  }
}

it('waits for a poll of a few seconds', async () => {
  const page = polled(2000)
  expect(await passUntil(page.check)).toBe('shown')
  page.stop()
})

it('gives up on a poll a person would wait a minute for, however fast the test runs', async () => {
  const page = polled(60_000)
  await expect(passUntil(page.check)).rejects.toThrow('not shown yet')
  page.stop()
})
