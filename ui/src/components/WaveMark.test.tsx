import { render } from '@testing-library/react'
import { describe, expect, it } from 'vitest'
import { WaveMark } from './WaveMark'

describe('WaveMark', () => {
  it('draws the two rings, hidden from screen readers, and says which state it is in', () => {
    const { container } = render(<WaveMark state="done" />)
    const mark = container.querySelector('.wave-mark') as HTMLElement
    expect(mark.getAttribute('aria-hidden')).toBe('true')
    expect(mark.dataset.state).toBe('done')
    expect(mark.querySelectorAll('.wave-outer svg path')).toHaveLength(1)
    expect(mark.querySelectorAll('.wave-inner svg path')).toHaveLength(1)
    expect(mark.querySelector('.wave-current')).toBeNull()
  })

  it('runs a current round both rings while the agent works, and drops it when the agent is done', () => {
    const { container, rerender } = render(<WaveMark state="thinking" />)
    const current = container.querySelector('.wave-current') as HTMLElement
    expect(current.querySelectorAll('.wave-outer svg path, .wave-inner svg path')).toHaveLength(2)
    // One dash pattern runs round either ring, whatever its length.
    expect([...container.querySelectorAll('path')].every((p) => p.getAttribute('pathLength') === '1')).toBe(true)
    const rings = container.querySelector('.wave-mark > .wave-outer')
    rerender(<WaveMark state="done" />)
    expect(container.querySelector('.wave-current')).toBeNull()
    expect(container.querySelector('.wave-mark > .wave-outer')).toBe(rings)
  })

  it('paints in once only where it is asked to', () => {
    const { container, rerender } = render(<WaveMark />)
    expect(container.querySelector('.wave-mark')?.classList.contains('wave-draw')).toBe(false)
    rerender(<WaveMark draw />)
    expect(container.querySelector('.wave-mark')?.classList.contains('wave-draw')).toBe(true)
  })
})
