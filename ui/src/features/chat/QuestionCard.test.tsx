import { render, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import type { DynamicToolUIPart, UIMessage } from 'ai'
import { describe, expect, it, vi } from 'vitest'
import { QuestionCard, zonesOf } from './QuestionCard'
import { isStep } from './WorkSteps'

function ask(input: unknown, over: Partial<DynamicToolUIPart> = {}): DynamicToolUIPart {
  return { type: 'dynamic-tool', toolName: 'ask_person', toolCallId: 'q1', state: 'output-available', input, output: {}, ...over } as DynamicToolUIPart
}
const field = (f: object) => ({ name: 'a', label: 'Colour', kind: 'choice', ...f })

describe('QuestionCard', () => {
  it('sends a choice with one press', async () => {
    const send = vi.fn()
    render(<QuestionCard part={ask({ question: 'Which colour?', fields: [field({ options: [{ label: 'Red' }, { label: 'Blue' }] })] })} open onAnswer={send} />)
    await userEvent.click(screen.getByRole('button', { name: 'Blue' }))
    expect(send).toHaveBeenCalledWith('Blue')
  })

  it('sends a form whole, once what is needed is filled in', async () => {
    const send = vi.fn()
    const q = { question: 'About the call', fields: [field({ name: 'who', label: 'Who', kind: 'choices', options: [{ label: 'Ann' }, { label: 'Bea' }] }), field({ name: 'note', label: 'Note', kind: 'text' }), field({ name: 'x', label: 'Extra', kind: 'text', optional: true })] }
    render(<QuestionCard part={ask(q)} open onAnswer={send} />)
    await userEvent.click(screen.getByRole('checkbox', { name: 'Ann' }))
    const button = screen.getByRole('button', { name: 'Send' })
    expect((button as HTMLButtonElement).disabled).toBe(true)
    await userEvent.type(screen.getByRole('textbox', { name: 'Note' }), 'Bring notes')
    await userEvent.click(button)
    expect(send).toHaveBeenCalledWith('Who: Ann\nNote: Bring notes')
  })

  it('tells the agent a time in UTC, whatever zone the person reads it in', async () => {
    const send = vi.fn()
    render(<QuestionCard part={ask({ question: 'When?', fields: [field({ options: [{ start: '2026-01-05T14:00:00Z', end: '2026-01-05T14:30:00Z' }] })] })} open onAnswer={send} />)
    await userEvent.click(screen.getByRole('button'))
    expect(send).toHaveBeenCalledWith('Mon 5 Jan 2026, 14:00 to 14:30 UTC')
  })

  it('has nothing to press once answered, or when it was refused', () => {
    const q = { question: 'Which colour?', fields: [field({ options: [{ label: 'Red' }] })] }
    const { rerender } = render(<QuestionCard part={ask(q)} open={false} onAnswer={vi.fn()} />)
    screen.getByText('Which colour?')
    expect(screen.queryByRole('button')).toBeNull()
    rerender(<QuestionCard part={ask(q, { state: 'output-error', errorText: 'no' } as Partial<DynamicToolUIPart>)} open onAnswer={vi.fn()} />)
    expect(screen.queryByText('Which colour?')).toBeNull()
  })

  it('is not one of the steps, so it is never folded away', () => {
    expect(isStep(ask({}) as UIMessage['parts'][number])).toBe(false)
  })
})

it('puts people whose clocks agree together, those outside work hours first', () => {
  const people = [{ name: 'Ann', zone: 'America/New_York' }, { name: 'Bea', zone: 'America/Toronto' }, { name: 'Cy', zone: 'Asia/Kolkata' }, { name: 'Gus', zone: 'No/Where' }]
  expect(zonesOf(people, { start: '2026-01-05T14:00:00Z', end: '2026-01-05T14:30:00Z' })).toEqual([
    { city: 'Kolkata', time: 'Mon 7:30 PM', names: 'Cy', off: true },
    { city: 'New York', time: 'Mon 9:00 AM', names: 'Ann, Bea', off: false },
  ])
})
