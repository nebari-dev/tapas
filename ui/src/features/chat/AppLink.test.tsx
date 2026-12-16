import { screen, waitFor } from '@testing-library/react'
import { describe, expect, it } from 'vitest'
import { MessageResponse } from '../../components/ai-elements/message'
import { mockApi, renderIn } from '../../test/api'
import { allReady, ws } from '../../test/fixtures'
import { isAppLink, useAppLinks } from './AppLink'

const counter = ws('click-counter', 'Click Counter', 'Running', allReady())

describe('isAppLink', () => {
  it('is true for the address of one of the person’s apps, with or without its host or last slash', () => {
    expect(isAppLink('/u/alice/click-counter/', [counter])).toBe(true)
    expect(isAppLink('/u/alice/click-counter', [counter])).toBe(true)
    expect(isAppLink(`${window.location.origin}/u/alice/click-counter/`, [counter])).toBe(true)
    expect(isAppLink('http://apps.example.com/u/alice/sales/', [{ url: 'http://apps.example.com/u/alice/sales/' }])).toBe(true)
  })

  it('is false for a page under an app, another app, another host, and no address', () => {
    expect(isAppLink('/u/alice/click-counter/docs', [counter])).toBe(false)
    expect(isAppLink('/u/alice/click', [counter])).toBe(false)
    expect(isAppLink('https://example.com/u/alice/click-counter/', [counter])).toBe(false)
    expect(isAppLink(undefined, [counter])).toBe(false)
    expect(isAppLink('/u/alice/click-counter/', [{ url: '' }])).toBe(false)
  })
})

function Answer({ text }: { text: string }) {
  return <MessageResponse components={useAppLinks()}>{text}</MessageResponse>
}

describe('useAppLinks', () => {
  it('draws a link to one of the person’s apps as a button, once, and leaves other links as they are', async () => {
    mockApi({ 'GET /api/workspaces': { body: { items: [counter] } } })
    renderIn(<Answer text="[Click Counter](/u/alice/click-counter/) is live. See [the docs](https://example.com/docs)." />)
    // The apps come after the first draw: the reply is drawn again with them.
    await waitFor(() => expect(document.querySelector('.app-link')).toBeTruthy())
    const app = document.querySelector('.app-link')!
    expect(app.textContent).toBe('Click Counter')
    expect(app.querySelector('svg')).toBeTruthy()
    expect(screen.getAllByText('Click Counter')).toHaveLength(1)
    expect(screen.getByText('the docs').closest('.app-link')).toBeNull()
  })
})
