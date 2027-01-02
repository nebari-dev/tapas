import { describe, expect, it } from 'vitest'
import { MAX_REMEMBER, rememberText, tooLongToRemember } from './remember'

describe('rememberText', () => {
  it('reads what follows "remember that" or "remember:", as the gateway does', () => {
    expect(rememberText('remember: I prefer Polars')).toBe('I prefer Polars')
    expect(rememberText('  Remember that\nI work in Go ')).toBe('I work in Go')
    expect(rememberText('please remember that I work in Go')).toBeUndefined()
    expect(rememberText('remember:')).toBeUndefined()
    expect(rememberText('Chart sales by month')).toBeUndefined()
  })
})

describe('tooLongToRemember', () => {
  it('takes text up to the gateway\'s limit, counting characters as it does', () => {
    expect(tooLongToRemember('x'.repeat(MAX_REMEMBER))).toBeUndefined()
    // Two code units each in JavaScript, one character to the gateway and to a person.
    expect(tooLongToRemember('😀'.repeat(MAX_REMEMBER))).toBeUndefined()
    expect(tooLongToRemember('x'.repeat(MAX_REMEMBER + 1))).toBe('A memory holds at most 1,000 characters, and this has 1,001.')
  })
})
