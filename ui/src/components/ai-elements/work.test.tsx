import { render, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { describe, expect, it } from 'vitest'
import { Work, WorkContent, WorkHeader } from './work'

describe('Work', () => {
  it('says the reply is working, then what was done, and opens its steps on a click', async () => {
    const { rerender } = render(
      <Work defaultOpen={false}>
        <WorkHeader working workingText="Working…" summary="Thought and ran a command" />
        <WorkContent>steps</WorkContent>
      </Work>,
    )
    const head = screen.getByRole('button')
    expect(head.textContent).toBe('Working…')
    rerender(
      <Work defaultOpen={false}>
        <WorkHeader working={false} workingText="Working…" summary="Thought and ran a command" />
        <WorkContent>steps</WorkContent>
      </Work>,
    )
    expect(head.textContent).toBe('Thought and ran a command')
    expect(screen.queryByText('steps')).toBeNull()
    await userEvent.click(head)
    expect(head.getAttribute('aria-expanded')).toBe('true')
    expect(screen.getByText('steps')).toBeTruthy()
  })

  it('runs a current round its ring while pi works, then keeps the same ring and leaves it still', () => {
    const { container, rerender } = render(
      <Work>
        <WorkHeader working workingText="Working…" summary="Thought" mark="thinking" />
      </Work>,
    )
    const mark = container.querySelector('.wave-mark')
    expect(mark?.getAttribute('data-state')).toBe('thinking')
    rerender(
      <Work>
        <WorkHeader working={false} workingText="Working…" summary="Thought" mark="done" />
      </Work>,
    )
    expect(container.querySelector('.wave-mark')).toBe(mark)
    expect(mark?.getAttribute('data-state')).toBe('done')
  })

  it('has no mark when the ring is beside the answer', () => {
    const { container } = render(
      <Work>
        <WorkHeader working={false} workingText="Working…" summary="Thought" />
      </Work>,
    )
    expect(container.querySelector('.wave-mark')).toBeNull()
  })
})
