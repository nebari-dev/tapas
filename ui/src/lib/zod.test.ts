import { afterEach, describe, expect, it, vi } from 'vitest'

afterEach(() => {
  vi.restoreAllMocks()
})

describe('zod setup', () => {
  // The page policy has no 'unsafe-eval', so the browser logs every call to Function as a violation.
  it('never asks the page whether eval is allowed', async () => {
    const fn = vi.spyOn(globalThis, 'Function')
    await import('./zod')
    const { z } = await import('zod')

    z.object({ id: z.string(), count: z.number() }).parse({ id: 'a', count: 1 })

    expect(fn).not.toHaveBeenCalled()
  })
})
