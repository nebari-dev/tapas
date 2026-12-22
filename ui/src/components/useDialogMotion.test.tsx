import { render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { useState } from 'react'
import { describe, expect, it, vi } from 'vitest'
import { Dialog, DialogContent, DialogTitle } from '@/components/ui/dialog'
import { useDialogMotion } from './useDialogMotion'

/** A dialog drawn only while it is wanted, as the Admin forms are. */
function Wanted({ onClosed }: { onClosed: () => void }) {
  const { root, close } = useDialogMotion(onClosed)
  return (
    <Dialog {...root} onOpenChange={(open) => !open && close()}>
      <DialogContent>
        <DialogTitle>Add a connector</DialogTitle>
        <button type="button" onClick={() => close()}>
          Save
        </button>
      </DialogContent>
    </Dialog>
  )
}

function Page({ onClosed = () => {} }: { onClosed?: () => void }) {
  const [shown, setShown] = useState(false)
  return (
    <>
      <button type="button" onClick={() => setShown(true)}>
        Add
      </button>
      {shown && (
        <Wanted
          onClosed={() => {
            onClosed()
            setShown(false)
          }}
        />
      )}
    </>
  )
}

describe('useDialogMotion', () => {
  // Base UI marks the first frame of an open change, which motion.css scales and fades in from; a dialog that mounts open gets none.
  it('opens a dialog that mounts with its caller through its starting frame', async () => {
    render(<Page />)
    // The starting frame lasts one animation frame: note it as the dialog goes in, not after.
    let started = false
    const seen = new MutationObserver(() => {
      started ||= document.querySelector('[role=dialog][data-starting-style]') !== null
    })
    seen.observe(document.body, { subtree: true, childList: true, attributes: true })
    await userEvent.click(screen.getByRole('button', { name: 'Add' }))
    const dialog = screen.getByRole('dialog', { name: 'Add a connector' })
    seen.disconnect()
    expect(started).toBe(true)
    await waitFor(() => expect(dialog.hasAttribute('data-starting-style')).toBe(false))
  })

  it('plays the exit before the caller unmounts it, however it closes', async () => {
    const onClosed = vi.fn()
    render(<Page onClosed={onClosed} />)
    await userEvent.click(screen.getByRole('button', { name: 'Add' }))
    await userEvent.click(screen.getByRole('button', { name: 'Save' }))
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
    expect(onClosed).toHaveBeenCalledTimes(1)
    await userEvent.click(screen.getByRole('button', { name: 'Add' }))
    await userEvent.keyboard('{Escape}')
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
    expect(onClosed).toHaveBeenCalledTimes(2)
  })
})
