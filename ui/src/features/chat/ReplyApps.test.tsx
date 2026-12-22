import { screen, waitFor } from '@testing-library/react'
import type { UIMessage } from 'ai'
import { describe, expect, it } from 'vitest'
import { mockApi, renderIn } from '../../test/api'
import { allReady, stepsAt, ws } from '../../test/fixtures'
import { ReplyApps, linkedApps, useReplyApps, withoutLinks, wroteToApi } from './ReplyApps'

type Part = UIMessage['parts'][number]

const bash = (command: string): Part => ({ type: 'dynamic-tool', toolName: 'bash', toolCallId: command, state: 'output-available', input: { command }, output: {} }) as Part
const text = (t: string): Part => ({ type: 'text', text: t, state: 'done' })

const counter = ws('click-counter', 'Click Counter', 'Running', allReady(), { template: 'static-site', kind: 'static' })
const sales = ws('sales', 'Sales', 'Running', allReady())

describe('wroteToApi', () => {
  it('is true for a reply that made or changed something through the API', () => {
    expect(wroteToApi([bash(`javo-api POST /api/workspaces '{"displayName":"Click Counter"}'`)])).toBe(true)
    expect(wroteToApi([bash('cd ~/agents && javo-api PATCH "/api/workspaces/sales" \'{"command":"x"}\'')])).toBe(true)
    expect(wroteToApi([bash(`javo-api POST /api/plans '{"proposal":{"action":"restart","target":"sales"}}'`)])).toBe(true)
  })

  it('is false for a reply that only read', () => {
    expect(wroteToApi([bash('javo-api /api/workspaces'), bash('javo-api GET /api/workspaces/sales'), text('javo-api POST /api/workspaces')])).toBe(false)
    expect(wroteToApi([{ ...bash('javo-api POST /api/workspaces'), toolName: 'read' } as Part])).toBe(false)
  })
})

describe('linkedApps', () => {
  it('finds the person’s apps an answer links to, in the order it names them, once each', () => {
    const answer = 'See [Sales](http://localhost:3000/u/alice/sales/) and [Click Counter](/u/alice/click-counter/). Again: /u/alice/sales/'
    expect(linkedApps(answer, [counter, sales]).map((a) => a.name)).toEqual(['sales', 'click-counter'])
  })

  it('does not take an app for another whose name starts the same, nor one the answer does not link', () => {
    const short = ws('click', 'Click', 'Running', allReady())
    expect(linkedApps('Open [it](/u/alice/click-counter/).', [short, counter, sales]).map((a) => a.name)).toEqual(['click-counter'])
    expect(linkedApps('Open [it](/u/alice/click).', [short]).map((a) => a.name)).toEqual(['click'])
  })
})

describe('withoutLinks', () => {
  it('takes out a link that is alone on its line, with the line', () => {
    expect(withoutLinks('It counts clicks.\n\n[Click Counter](/u/alice/click-counter/)', [counter])).toBe('It counts clicks.')
    expect(withoutLinks('[Click Counter](http://apps.example.com/u/alice/click-counter/)\n\nIt counts clicks.', [counter])).toBe('It counts clicks.')
    expect(withoutLinks('It counts clicks.\n\nhttp://apps.example.com/u/alice/click-counter/', [counter])).toBe('It counts clicks.')
  })

  it('leaves the words of a link in a sentence, and every other link', () => {
    const text = '[Click Counter](/u/alice/click-counter/) is live. See [Sales](/u/alice/sales/) and [the docs](https://example.com/u/alice/click-counter-docs).'
    expect(withoutLinks(text, [counter])).toBe('Click Counter is live. See [Sales](/u/alice/sales/) and [the docs](https://example.com/u/alice/click-counter-docs).')
  })
})

describe('ReplyApps', () => {
  const made = [bash(`javo-api POST /api/workspaces '{"displayName":"Click Counter"}'`)]
  const answer = 'It counts clicks.\n\n[Click Counter](/u/alice/click-counter/)'
  function Cards({ parts = made, text = answer, done = true }: { parts?: Part[]; text?: string; done?: boolean }) {
    return <ReplyApps apps={useReplyApps(parts, text, done)} />
  }

  it('gives the app a reply made a card with a button that opens it in a new tab', async () => {
    mockApi({ 'GET /api/workspaces': { body: { items: [counter, sales] } } })
    renderIn(<Cards />)
    const open = await screen.findByRole('link', { name: 'Open Click Counter' })
    expect(open.getAttribute('href')).toBe('/u/alice/click-counter/')
    expect(open.getAttribute('target')).toBe('_blank')
    expect(open.getAttribute('rel')).toContain('noopener')
    expect(screen.getByText('Running')).toBeTruthy()
    // Only the app the answer links to.
    expect(screen.queryByText('Sales')).toBeNull()
  })

  it('says an app that is not running is not, and links to its page instead', async () => {
    const failed = { ...counter, phase: 'Failed', steps: stepsAt(1, 'Starting') }
    mockApi({ 'GET /api/workspaces': { body: { items: [failed] } } })
    renderIn(<Cards />)
    expect(await screen.findByText('Failed')).toBeTruthy()
    expect(screen.queryByRole('link', { name: 'Open Click Counter' })).toBeNull()
    expect(screen.getByRole('link', { name: 'View Click Counter in Apps' }).getAttribute('href')).toBe('/apps/click-counter')
  })

  it('draws none for a reply that only read, or one pi still writes', async () => {
    const calls = mockApi({ 'GET /api/workspaces': { body: { items: [counter] } } })
    const { container } = renderIn(
      <>
        <Cards parts={[bash('javo-api /api/workspaces')]} />
        <Cards done={false} />
      </>,
    )
    await waitFor(() => expect(calls.count('GET', '/api/workspaces')).toBe(1))
    expect(container.querySelector('.reply-apps')).toBeNull()
  })
})
