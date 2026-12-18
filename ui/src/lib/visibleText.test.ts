import { describe, expect, it } from 'vitest'
import { visibleLines } from './visibleText'

describe('visibleLines', () => {
  it('keeps line breaks and tabs but shows a hidden direction change', () => {
    expect(visibleLines('a\n\tb‮c\r')).toBe('a\n\tb\\u202ec\\u000d')
  })
})
