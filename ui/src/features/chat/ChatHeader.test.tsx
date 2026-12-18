import { cleanup, render, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import type { UIMessage } from 'ai'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { ChatHeader, exportName, toMarkdown } from './ChatHeader'

const text = (id: string, role: UIMessage['role'], t: string): UIMessage => ({ id, role, parts: [{ type: 'text', text: t }] })
const messages: UIMessage[] = [
  text('1', 'user', 'Which tapas?'),
  { id: '2', role: 'assistant', parts: [{ type: 'reasoning', text: 'Thinking of plates.' }, { type: 'text', text: 'Small plates.' }] },
  text('3', 'system', 'hidden'),
]

afterEach(() => {
  cleanup()
  vi.restoreAllMocks()
})

describe('the chat header', () => {
  it('writes the conversation as Markdown: the title, then what each side said', () => {
    expect(toMarkdown('Which tapas?', messages)).toBe('# Which tapas?\n\n**You**\n\nWhich tapas?\n\n**PowerShift**\n\nSmall plates.\n')
  })

  it("names the file after the conversation's title", () => {
    expect(exportName('Chart sales.csv by month')).toBe('chart-sales-csv-by-month.md')
    expect(exportName('¿?')).toBe('conversation.md')
  })

  it('shows the title, and exports once there is something said', async () => {
    const { rerender } = render(<ChatHeader title="Which tapas?" />)
    expect(screen.getByRole('heading', { name: 'Which tapas?' })).toBeTruthy()
    const button = screen.getByRole('button', { name: 'Export the conversation' }) as HTMLButtonElement
    expect(button.disabled).toBe(true)

    let saved: Blob | undefined
    URL.createObjectURL = vi.fn((b: Blob) => {
      saved = b
      return 'blob:x'
    })
    URL.revokeObjectURL = vi.fn()
    let name = ''
    vi.spyOn(HTMLAnchorElement.prototype, 'click').mockImplementation(function (this: HTMLAnchorElement) {
      name = this.download
    })
    rerender(<ChatHeader title="Which tapas?" messages={messages} />)
    expect(button.disabled).toBe(false)
    await userEvent.click(button)
    expect(name).toBe('which-tapas.md')
    expect(await saved?.text()).toContain('**PowerShift**\n\nSmall plates.')
  })
})
