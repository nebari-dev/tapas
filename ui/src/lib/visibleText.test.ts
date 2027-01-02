import { describe, expect, it } from 'vitest'
import { visibleLines, visibleText } from './visibleText'

describe('visibleLines', () => {
  it('keeps line breaks and tabs but shows a hidden direction change', () => {
    expect(visibleLines('a\n\tb‮c\r')).toBe('a\n\tb\\u202ec\\u000d')
  })
})

describe('visibleText', () => {
  it('shows every character that draws nothing, but for what an emoji is made of', () => {
    expect(visibleText('a\u034fb\ufffcc\ufe0f\u{e0100}')).toBe('a\\u034fb\\ufffcc\\ufe0f\\ue0100')
    expect(visibleText('\u2764\ufe0f 1\ufe0f\u20e3')).toBe('\u2764\ufe0f 1\ufe0f\u20e3')
  })
  it('shows letters that draw nothing', () => {
    expect(visibleText('aㅤbᅟc⠀')).toBe('a\\u3164b\\u115fc\\u2800')
  })
})
