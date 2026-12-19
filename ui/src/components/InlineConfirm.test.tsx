import { render, screen, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { Trash2 } from 'lucide-react'
import { describe, expect, it, vi } from 'vitest'
import { Button } from './Button'
import { InlineConfirm, useAsking } from './InlineConfirm'

/** A row that asks before it deletes, as the settings rows do. */
function Row({ onDelete = () => {}, blocked }: { onDelete?: () => void; blocked?: string }) {
  const { asking, trigger, ask, cancel } = useAsking()
  return (
    <li>
      <span>laptop</span>
      {!asking && (
        <Button ref={trigger} onClick={ask}>
          Delete
        </Button>
      )}
      {asking && (
        <InlineConfirm title="Delete laptop?" body="It is gone for good." confirm="Delete" icon={Trash2} danger busy={false} blocked={blocked} onConfirm={onDelete} onCancel={cancel} />
      )}
    </li>
  )
}

describe('InlineConfirm', () => {
  // Settings is a dialog already: the question takes the row's place rather
  // than opening a second dialog over it.
  it('asks inside the row that asked, with Cancel focused, and is not a modal', async () => {
    render(
      <ul>
        <Row />
      </ul>,
    )
    await userEvent.click(screen.getByRole('button', { name: 'Delete' }))
    const ask = screen.getByRole('alertdialog', { name: 'Delete laptop?' })
    expect(screen.getByRole('listitem').contains(ask)).toBe(true)
    expect(ask.getAttribute('aria-modal')).toBeNull()
    expect(ask.textContent).toContain('It is gone for good.')
    expect(document.activeElement?.textContent).toBe('Cancel')
  })

  it('confirms with its own button', async () => {
    const onDelete = vi.fn()
    render(
      <ul>
        <Row onDelete={onDelete} />
      </ul>,
    )
    await userEvent.click(screen.getByRole('button', { name: 'Delete' }))
    await userEvent.click(within(screen.getByRole('alertdialog')).getByRole('button', { name: 'Delete' }))
    expect(onDelete).toHaveBeenCalledTimes(1)
  })

  it('cancels with Cancel and gives focus back to the button that asked', async () => {
    render(
      <ul>
        <Row />
      </ul>,
    )
    await userEvent.click(screen.getByRole('button', { name: 'Delete' }))
    await userEvent.click(screen.getByRole('button', { name: 'Cancel' }))
    expect(screen.queryByRole('alertdialog')).toBeNull()
    expect(document.activeElement).toBe(screen.getByRole('button', { name: 'Delete' }))
  })

  // The first Escape answers the question; whatever holds the row (the
  // Settings dialog) must not close with it.
  it('cancels on Escape and keeps the key from what is underneath', async () => {
    const outer = vi.fn()
    window.addEventListener('keydown', outer)
    render(
      <ul>
        <Row />
      </ul>,
    )
    await userEvent.click(screen.getByRole('button', { name: 'Delete' }))
    await userEvent.keyboard('{Escape}')
    expect(screen.queryByRole('alertdialog')).toBeNull()
    expect(outer).not.toHaveBeenCalled()
    await userEvent.keyboard('{Escape}')
    expect(outer).toHaveBeenCalledTimes(1)
    window.removeEventListener('keydown', outer)
  })

  it('says why it cannot go ahead, with the button off', async () => {
    render(
      <ul>
        <Row blocked="An app still uses it." />
      </ul>,
    )
    await userEvent.click(screen.getByRole('button', { name: 'Delete' }))
    const ask = screen.getByRole('alertdialog')
    expect(within(ask).getByRole('button', { name: 'Delete' })).toHaveProperty('disabled', true)
    expect(ask.textContent).toContain('An app still uses it.')
  })
})
