import { act, renderHook, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import type { DynamicToolUIPart, ReasoningUIPart } from 'ai'
import { useState } from 'react'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { mockApi, renderIn } from '../../test/api'
import type { Live } from './ToolCall'
import { APPEAR_MS, HOLD_MS, type StepPart, WorkSteps, rowsOf, useHeld } from './WorkSteps'

afterEach(() => vi.useRealTimers())

const links = { enabled: false }

function write(id: string, path: string, done: boolean): DynamicToolUIPart {
  return {
    type: 'dynamic-tool',
    toolName: 'write',
    toolCallId: id,
    state: done ? 'output-available' : 'input-streaming',
    input: { path, content: 'import os' },
    output: done ? { content: [{ type: 'text', text: 'ok' }] } : undefined,
  } as DynamicToolUIPart
}

const thought = (text: string, streaming: boolean): ReasoningUIPart => ({ type: 'reasoning', text, state: streaming ? 'streaming' : 'done' })

/** A reply whose steps go from `before` to `after` on a click, as they do while pi works. */
function Reply({ before, after, streaming = true }: { before: StepPart[]; after: StepPart[]; streaming?: boolean }) {
  const [next, setNext] = useState(false)
  return (
    <>
      <WorkSteps id="m1" parts={next ? after : before} streaming={streaming} links={links} />
      <button type="button" onClick={() => setNext(true)}>
        next
      </button>
    </>
  )
}

const title = () => document.querySelector('.work-live-title')?.textContent

describe('WorkSteps', () => {
  it('shows the running step in the live box alone, then as a line once it is done', async () => {
    mockApi({})
    renderIn(<Reply before={[write('w1', 'app.py', false)]} after={[write('w1', 'app.py', true)]} />)
    await waitFor(() => expect(title()).toBe('Writing app.py, running'))
    // The box is the step: no line says the same above it.
    expect(screen.queryByRole('button', { name: /app\.py/ })).toBeNull()
    expect(document.querySelector('.work-live-stream')?.textContent).toContain('import os')
    expect(screen.getByText('Writing code')).toBeTruthy()
    await userEvent.click(screen.getByRole('button', { name: 'next' }))
    const line = await screen.findByRole('button', { name: /Wrote app\.py\s*, done/ })
    expect(line.getAttribute('aria-expanded')).toBe('false')
    // Nothing else runs yet: the box keeps the step, dimmed, and no longer says it runs.
    expect(title()).toBe('Writing app.py')
    expect(document.querySelector('.work-live')?.getAttribute('data-idle')).toBe('true')
  })

  it('keeps one box for every step and turns it from one step to the next', async () => {
    mockApi({})
    renderIn(<Reply before={[thought('Plan the app.', true)]} after={[thought('Plan the app.', false), write('w1', 'app.py', false)]} />)
    await waitFor(() => expect(title()).toBe('Thinking, running'))
    const box = document.querySelector('.work-live')
    await userEvent.click(screen.getByRole('button', { name: 'next' }))
    expect(await screen.findByRole('button', { name: /Thought\s*, done/ })).toBeTruthy()
    await waitFor(() => expect(title()).toBe('Writing app.py, running'))
    expect(document.querySelectorAll('.work-live')).toHaveLength(1)
    expect(document.querySelector('.work-live')).toBe(box)
  })

  it('folds finished steps of one kind into one line while the next is in the box', async () => {
    mockApi({})
    renderIn(<Reply before={[write('w1', 'a.py', true), write('w2', 'b.py', false)]} after={[write('w1', 'a.py', true), write('w2', 'b.py', true)]} />)
    expect(await screen.findByRole('button', { name: /Wrote a\.py\s*, done/ })).toBeTruthy()
    await waitFor(() => expect(title()).toBe('Writing b.py, running'))
    await userEvent.click(screen.getByRole('button', { name: 'next' }))
    expect(await screen.findByRole('button', { name: /Wrote 2 files\s*, done/ })).toBeTruthy()
    expect(screen.queryByRole('button', { name: /Wrote a\.py\s*, done/ })).toBeNull()
  })

  it('keeps what pi says between two steps of one kind from folding them into one line', () => {
    const rows = rowsOf([
      { part: write('w1', 'a.py', true), key: 'w1' },
      { part: { type: 'text', text: 'Now the second file.' }, key: 'm1-1' },
      { part: write('w2', 'b.py', true), key: 'w2' },
    ])
    expect(rows.map((r) => r.key)).toEqual(['w1', 'm1-1', 'w2'])
  })

  it('closes the box once the reply is done, and shows none for a saved reply', async () => {
    mockApi({})
    function Live() {
      const [streaming, setStreaming] = useState(true)
      return (
        <>
          <WorkSteps id="m1" parts={[write('w1', 'app.py', !streaming)]} streaming={streaming} links={links} />
          <button type="button" onClick={() => setStreaming(false)}>
            end
          </button>
        </>
      )
    }
    renderIn(<Live />)
    await waitFor(() => expect(title()).toBe('Writing app.py, running'))
    await userEvent.click(screen.getByRole('button', { name: 'end' }))
    await waitFor(() => expect(document.querySelector('.work-live')).toBeNull(), { timeout: 3000 })
    // A reply written on screen says how long pi worked.
    expect(screen.getByRole('button', { name: /^Worked for \d+s$/ })).toBeTruthy()
  })

  it('shows all of a reply\u2019s reasoning as one line, however many times pi reasoned', async () => {
    mockApi({})
    const read = { ...write('r1', 'app.py', true), toolName: 'read', input: { path: 'app.py' } } as DynamicToolUIPart
    renderIn(<WorkSteps id="m1" parts={[thought('Plan the app.', false), write('w1', 'app.py', true), thought('Check the file.', false), read]} streaming={false} links={links} />)
    await userEvent.click(await screen.findByRole('button', { name: 'Thought, wrote a file and read a file' }))
    const lines = screen.getAllByRole('button', { name: /Thought\s*, done/ })
    expect(lines).toHaveLength(1)
    // The one line opens to everything pi thought, in order.
    await userEvent.click(lines[0])
    const first = await screen.findByText('Plan the app.')
    const second = screen.getByText('Check the file.')
    expect(first.compareDocumentPosition(second) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
  })

  it('keeps reasoning from splitting steps of one kind, and leaves out reasoning with no words', () => {
    const rows = rowsOf([
      { part: thought('Plan.', false), key: 'm1-0' },
      { part: write('w1', 'a.py', true), key: 'w1' },
      { part: thought('  ', false), key: 'm1-2' },
      { part: thought('Now the second file.', false), key: 'm1-3' },
      { part: write('w2', 'b.py', true), key: 'w2' },
    ])
    // The row keeps the key of the first reasoning, so it stays the same row as more is thought.
    expect(rows.map((r) => r.key)).toEqual(['m1-0', 'w1'])
    expect('thoughts' in rows[0] && rows[0].thoughts.map((t) => t.text)).toEqual(['Plan.', 'Now the second file.'])
    expect('kind' in rows[1] && rows[1].parts).toHaveLength(2)
  })

  it('says pi is thinking in the live box without showing what it thinks', async () => {
    mockApi({})
    renderIn(<WorkSteps id="m1" parts={[thought('**Plan the layout**\n\nThe user wants a page.', true)]} streaming links={links} />)
    // The topic pi names is the title; the reasoning itself is not written out.
    await waitFor(() => expect(title()).toBe('Plan the layout, running'))
    expect(document.querySelector('.work-live-stream')?.textContent?.trim()).toBe('')
  })

  it('closes when the reply is done, so the answer is what is left to read', async () => {
    mockApi({})
    function Live() {
      const [streaming, setStreaming] = useState(true)
      return (
        <>
          <WorkSteps id="m1" parts={[write('w1', 'app.py', true), { type: 'text', text: 'Now I check it.' }, write('w2', 'b.py', !streaming)]} streaming={streaming} said links={links} />
          <button type="button" onClick={() => setStreaming(false)}>
            end
          </button>
        </>
      )
    }
    renderIn(<Live />)
    // While pi works, what it said between steps is there to read.
    expect(await screen.findByText('Now I check it.')).toBeTruthy()
    await userEvent.click(screen.getByRole('button', { name: 'end' }))
    const done = await screen.findByRole('button', { name: /^Worked for \d+s$/ })
    await waitFor(() => expect(done.getAttribute('aria-expanded')).toBe('false'))
    // Opening the block brings it back.
    await userEvent.click(done)
    expect(await screen.findByText('Now I check it.')).toBeTruthy()
  })

  it('names a row by its first step, so a line that becomes a group stays the same row', () => {
    const one = rowsOf([{ part: write('w1', 'a.py', true), key: 'w1' }])
    const two = rowsOf([
      { part: write('w1', 'a.py', true), key: 'w1' },
      { part: write('w2', 'b.py', true), key: 'w2' },
    ])
    expect(one.map((r) => r.key)).toEqual(['w1'])
    expect(two.map((r) => r.key)).toEqual(['w1'])
    expect('kind' in two[0]).toBe(true)
  })
})

describe('useHeld', () => {
  const step = (key: string): Live => ({ key, title: key, text: '' })
  const held = (running: Live | undefined, over = false) => renderHook((p: { running: Live | undefined; over: boolean }) => useHeld(p.running, p.over), { initialProps: { running, over } })
  const pass = (ms: number) => act(() => vi.advanceTimersByTime(ms))

  it('turns to a step only once it has run a moment', () => {
    vi.useFakeTimers()
    const h = held(step('a'))
    expect(h.result.current.live).toBeUndefined()
    pass(APPEAR_MS)
    expect(h.result.current).toMatchObject({ live: { key: 'a' }, idle: false })
  })

  it('never shows a step that is over before that', () => {
    vi.useFakeTimers()
    const h = held(step('a'))
    pass(APPEAR_MS)
    h.rerender({ running: step('b'), over: false })
    pass(APPEAR_MS - 50)
    h.rerender({ running: step('c'), over: false })
    pass(HOLD_MS)
    expect(h.result.current.live?.key).not.toBe('b')
    pass(HOLD_MS)
    expect(h.result.current.live?.key).toBe('c')
  })

  it('keeps a step on show for its hold, though the next one runs', () => {
    vi.useFakeTimers()
    const h = held(step('a'))
    pass(APPEAR_MS)
    h.rerender({ running: step('b'), over: false })
    pass(HOLD_MS - 100)
    expect(h.result.current).toMatchObject({ live: { key: 'a' }, idle: true })
    pass(100)
    expect(h.result.current).toMatchObject({ live: { key: 'b' }, idle: false })
  })

  it('keeps the last step, idle, in a gap, and empties when the work is over', () => {
    vi.useFakeTimers()
    const h = held(step('a'))
    pass(APPEAR_MS)
    h.rerender({ running: undefined, over: false })
    pass(HOLD_MS * 3)
    expect(h.result.current).toMatchObject({ live: { key: 'a' }, idle: true })
    h.rerender({ running: undefined, over: true })
    pass(0)
    expect(h.result.current.live).toBeUndefined()
  })
})
