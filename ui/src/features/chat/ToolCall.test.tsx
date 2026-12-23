import { act, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import type { DynamicToolUIPart } from 'ai'
import type { Plan } from '../../api'
import { useState } from 'react'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { mockApi, renderIn } from '../../test/api'
import { jobConnectorsPlan, me, plan } from '../../test/fixtures'
import { ToolNotice, ToolStep, actionName, followUpOf, markOf, toolOf } from './ToolCall'

/** A tool call as a reply shows it: its line among the steps, and what it asks of the person under them. */
function ToolCall({ part, onFollowUp }: { part: DynamicToolUIPart; onFollowUp?: (text: string) => void }) {
  return (
    <>
      <ToolStep part={part} />
      <ToolNotice part={part} onFollowUp={onFollowUp} />
    </>
  )
}

afterEach(() => vi.useRealTimers())


const notion = {
  id: 'c1',
  slug: 'notion',
  name: 'Notion',
  catalogId: 'notion',
  connectUrl: '',
  connected: true,
  tools: [
    { name: 'notion__notion-search', mode: 'read' },
    { name: 'notion__notion-create-pages', mode: 'write' },
  ],
}

/** A tool call part as the chat bridge sends it. */
function part(toolName: string, over: Partial<DynamicToolUIPart> & Record<string, unknown> = {}): DynamicToolUIPart {
  return {
    type: 'dynamic-tool',
    toolName,
    toolCallId: 't1',
    state: 'output-available',
    input: { title: 'Notes' },
    output: { content: [{ type: 'text', text: 'done' }] },
    ...over,
  } as DynamicToolUIPart
}

/** Pi, in the person's chat app, asks to create a Notion page. */
const held = (over: Record<string, unknown> = {}) =>
  plan({
    id: 'p4',
    source: 'mcp:pi',
    requestedBy: { app: 'pi-chat', appName: 'pi chat', appKind: 'chat' },
    planned: {
      action: 'connector-call',
      target: 'notion__notion-create-pages',
      targetName: 'Notion',
      params: { arguments: '{"title":"Notes"}' },
      summary: 'Notion: notion-create-pages',
      destructive: false,
      changes: [{ field: 'title', from: '', to: '"Notes"' }],
    },
    ...over,
  })

const approval = { tapas: { kind: 'approval', planId: 'p4', approveUrl: 'https://tapas.example.org/approvals/p4' } }
/** The mark of a call Tapas keeps open until the person decides. */
const heldOpen = { tapas: { kind: 'approval', planId: 'p4', held: true } }
/** That call while it waits: its output so far is the plan, as Tapas said it. */
const waiting = { toolMetadata: heldOpen, preliminary: true, output: { content: [{ type: 'text', text: '{"planId":"p4","state":"awaiting_approval"}' }] } }
const denial = { tapas: { kind: 'denied', message: "Not allowed by the platform's policy: Duplicating Notion pages is turned off." } }

describe('tool names', () => {
  it('tells connector tools, Tapas tools and pi tools apart', () => {
    expect(toolOf('mcp__tapas__notion__notion-search')).toEqual({ tapas: true, connector: 'notion', tool: 'notion-search' })
    expect(toolOf('mcp__tapas__list_workspaces')).toEqual({ tapas: true, tool: 'list_workspaces' })
    expect(toolOf('bash')).toEqual({ tapas: false, tool: 'bash' })
    expect(toolOf('mcp__frames__get_frame')).toEqual({ tapas: false, tool: 'mcp__frames__get_frame' })
  })

  it('says the action in words, without the service name in front', () => {
    expect(actionName('notion-create-pages', 'notion')).toBe('Create pages')
    expect(actionName('post_message', 'slack')).toBe('Post message')
    expect(actionName('notional', 'notion')).toBe('Notional')
    expect(actionName('list_workspaces')).toBe('List workspaces')
  })

  it('reads only marks with their fields', () => {
    expect(markOf(part('x', { toolMetadata: approval }))).toEqual({ kind: 'approval', planId: 'p4', held: false })
    expect(markOf(part('x', { toolMetadata: heldOpen }))).toEqual({ kind: 'approval', planId: 'p4', held: true })
    expect(markOf(part('x', { toolMetadata: { tapas: { kind: 'approval' } } }))).toBeUndefined()
    expect(markOf(part('x', { toolMetadata: { tapas: { kind: 'other' } } }))).toBeUndefined()
    expect(markOf(part('x'))).toBeUndefined()
  })
})

describe('ToolCall', () => {
  it("names a connector's call by its service and action, and says it reads", async () => {
    mockApi({ 'GET /api/connectors': { body: { items: [notion] } } })
    renderIn(<ToolCall part={part('mcp__tapas__notion__notion-search')} />)
    // The title reads right away; the mode waits for the person's connectors.
    const header = await screen.findByRole('button', { name: /Notion: Search.*Reads/ })
    expect(within(header).getByText('Reads')).toBeTruthy()
    expect(within(header).getByText(', done')).toBeTruthy()
  })

  it("names a connector missing from the person's list by its slug in words", async () => {
    // The built-in Frames connector is never on GET /api/connectors.
    mockApi({ 'GET /api/connectors': { body: { items: [notion] } } })
    renderIn(<ToolCall part={part('mcp__tapas__frames__get_frame')} />)
    expect(await screen.findByRole('button', { name: /^Frames: Get frame/ })).toBeTruthy()
  })

  it('finds the mode of a tool whose - pi wrote as _', async () => {
    mockApi({ 'GET /api/connectors': { body: { items: [notion] } } })
    renderIn(<ToolCall part={part('mcp__tapas__notion__notion_search')} />)
    expect(within(await screen.findByRole('button', { name: /Notion: Search.*Reads/ })).getByText('Reads')).toBeTruthy()
  })

  it("names pi's own tools as work steps, without asking for connectors", async () => {
    const calls = mockApi({})
    renderIn(<ToolCall part={part('bash')} />)
    expect(await screen.findByRole('button', { name: /Ran a command/ })).toBeTruthy()
    expect(calls.count('GET', '/api/connectors')).toBe(0)
  })

  it('opens a step that wrote a file to the file, named and colored, not to raw input', async () => {
    mockApi({})
    renderIn(<ToolCall part={part('write', { input: { path: '/home/user/app.py', content: 'print("hi")\n' }, output: { content: [{ type: 'text', text: 'Wrote 12 bytes' }] } })} />)
    await userEvent.click(await screen.findByRole('button', { name: /Wrote app\.py/ }))
    const code = await screen.findByRole('region', { name: 'Contents of app.py' })
    expect(code.textContent).toContain('print("hi")')
    expect(screen.queryByText('Input')).toBeNull()
    expect(screen.queryByText(/"path"/)).toBeNull()
  })

  it('opens a step that read a file to what it read, and an edit to the text it put in', async () => {
    mockApi({})
    const { unmount } = renderIn(<ToolCall part={part('read', { input: { path: 'data/sales.csv' }, output: { content: [{ type: 'text', text: 'month,revenue' }] } })} />)
    await userEvent.click(await screen.findByRole('button', { name: /Read sales\.csv/ }))
    expect((await screen.findByRole('region', { name: 'Contents of sales.csv' })).textContent).toContain('month,revenue')
    unmount()
    renderIn(<ToolCall part={part('edit', { input: { path: 'app.py', edits: [{ oldText: 'a', newText: 'x = 1' }, { oldText: 'b', newText: 'y = 2' }] } })} />)
    await userEvent.click(await screen.findByRole('button', { name: /Edited app\.py/ }))
    const edit = await screen.findByRole('region', { name: 'Contents of app.py' })
    expect(edit.textContent).toContain('x = 1')
    expect(edit.textContent).toContain('y = 2')
  })

  it('opens a command to the command and its result', async () => {
    mockApi({})
    renderIn(<ToolCall part={part('bash', { input: { command: 'ls -la' }, output: { content: [{ type: 'text', text: 'app.py' }] } })} />)
    await userEvent.click(await screen.findByRole('button', { name: /Ran ls -la/ }))
    expect(await screen.findByText('Command')).toBeTruthy()
    expect(screen.getByText('Result')).toBeTruthy()
  })

  it('says a call was stopped when its reply ended before it finished', async () => {
    mockApi({})
    renderIn(<ToolCall part={part('bash', { state: 'input-available', input: { command: 'sleep 60' }, output: undefined })} />)
    const head = await screen.findByRole('button', { name: /Running sleep 60\s*, stopped/ })
    expect(head.textContent).toContain('Stopped')
  })

  it('shows a change held for approval as the Approvals card, approves it there, and tells pi to go on', async () => {
    const calls = mockApi({
      'GET /api/me': { body: me },
      'GET /api/connectors': { body: { items: [notion] } },
      'GET /api/plans/p4': { body: held() },
      'POST /api/plans/p4/approve': { body: held({ state: 'applied' }) },
    })
    const followUp = vi.fn()
    renderIn(<ToolCall part={part('mcp__tapas__notion__notion-create-pages', { toolMetadata: approval })} onFollowUp={followUp} />)
    const header = await screen.findByRole('button', { name: /Notion: Create pages/ })
    expect(within(header).getByText('Writes')).toBeTruthy()
    expect(within(header).getByText(', waiting for you')).toBeTruthy()
    const card = await screen.findByRole('article', { name: /Create pages in Notion/ })
    await userEvent.click(within(card).getByRole('button', { name: 'Create pages' }))
    await waitFor(() => expect(calls.count('POST', '/api/plans/p4/approve')).toBe(1))
    expect(await within(card).findByText('Done. Notion took the call.')).toBeTruthy()
    expect(within(header).getByText(', done')).toBeTruthy()
    expect(followUp).toHaveBeenCalledTimes(1)
    expect(followUp.mock.calls[0][0]).toMatch(/^I approved notion-create-pages in Notion, and it ran\./)
  })

  it('shows a workflow pi proposed with propose_plan as its approval card, and tells pi the change by its summary', async () => {
    const id = jobConnectorsPlan.id
    const calls = mockApi({
      'GET /api/me': { body: me },
      [`GET /api/plans/${id}`]: { body: jobConnectorsPlan },
      [`POST /api/plans/${id}/approve`]: { body: { ...jobConnectorsPlan, state: 'applied' } },
    } as Parameters<typeof mockApi>[0])
    const followUp = vi.fn()
    const mark = { tapas: { kind: 'approval', planId: id } }
    renderIn(<ToolCall part={part('mcp__tapas__propose_plan', { toolMetadata: mark, input: { action: 'job-connectors', target: 'nightly-sync' } })} onFollowUp={followUp} />)
    const header = await screen.findByRole('button', { name: /PowerShift: Propose plan/ })
    expect(within(header).getByText(', waiting for you')).toBeTruthy()
    const card = await screen.findByRole('article', { name: 'Create the job nightly-sync and let it call Fake?' })
    await userEvent.click(within(card).getByRole('button', { name: 'Create job' }))
    await waitFor(() => expect(calls.count('POST', `/api/plans/${id}/approve`)).toBe(1))
    await waitFor(() => expect(followUp).toHaveBeenCalledTimes(1))
    expect(followUp.mock.calls[0][0]).toBe(`I approved "${jobConnectorsPlan.planned.summary}", and it was applied. Continue with what you were doing.`)
    // Read again as decided, it is not told twice.
    await waitFor(() => expect(calls.count('GET', `/api/plans/${id}`)).toBeGreaterThan(0))
    expect(followUp).toHaveBeenCalledTimes(1)
  })

  it('tells pi once when a change it proposed is decided elsewhere, such as on the Activity page', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true })
    const id = jobConnectorsPlan.id
    mockApi({
      'GET /api/me': { body: me },
      [`GET /api/plans/${id}`]: [{ body: jobConnectorsPlan }, { body: { ...jobConnectorsPlan, state: 'rejected' } }],
    } as Parameters<typeof mockApi>[0])
    const followUp = vi.fn()
    renderIn(<ToolCall part={part('mcp__tapas__propose_plan', { toolMetadata: { tapas: { kind: 'approval', planId: id } } })} onFollowUp={followUp} />)
    await screen.findByRole('article', { name: 'Create the job nightly-sync and let it call Fake?' })
    expect(followUp).not.toHaveBeenCalled()
    await act(() => vi.advanceTimersByTimeAsync(5_000))
    await waitFor(() => expect(followUp).toHaveBeenCalledTimes(1))
    expect(followUp.mock.calls[0][0]).toBe(`I declined "${jobConnectorsPlan.planned.summary}". Don't make that change.`)
    await act(() => vi.advanceTimersByTimeAsync(10_000))
    expect(followUp).toHaveBeenCalledTimes(1)
  })

  it('tells pi nothing about a change that was already decided when the conversation opened', async () => {
    const id = jobConnectorsPlan.id
    const calls = mockApi({
      'GET /api/me': { body: me },
      [`GET /api/plans/${id}`]: { body: { ...jobConnectorsPlan, state: 'applied' } },
    } as Parameters<typeof mockApi>[0])
    const followUp = vi.fn()
    renderIn(<ToolCall part={part('mcp__tapas__propose_plan', { toolMetadata: { tapas: { kind: 'approval', planId: id } } })} onFollowUp={followUp} />)
    await waitFor(() => expect(calls.count('GET', `/api/plans/${id}`)).toBeGreaterThan(0))
    await screen.findByRole('article')
    expect(followUp).not.toHaveBeenCalled()
  })

  it('shows a proposed change that is no longer kept as done, with no card', async () => {
    const calls = mockApi({
      'GET /api/me': { body: me },
      'GET /api/plans/gone': { status: 404, body: { title: 'Not found' } },
    })
    renderIn(<ToolCall part={part('mcp__tapas__propose_plan', { toolMetadata: { tapas: { kind: 'approval', planId: 'gone' } } })} />)
    const header = await screen.findByRole('button', { name: /PowerShift: Propose plan/ })
    await waitFor(() => expect(calls.count('GET', '/api/plans/gone')).toBeGreaterThan(0))
    await waitFor(() => expect(within(header).getByText(', done')).toBeTruthy())
    expect(screen.queryByText('This change waits for your approval')).toBeNull()
    expect(screen.queryByText('Loading the change')).toBeNull()
  })

  it('shows a call held open for approval as waiting, and tells pi nothing once it is approved: pi waits for the call', async () => {
    const calls = mockApi({
      'GET /api/me': { body: me },
      'GET /api/connectors': { body: { items: [notion] } },
      'GET /api/plans/p4': { body: held() },
      'POST /api/plans/p4/approve': { body: held({ state: 'applied' }) },
    })
    const followUp = vi.fn()
    const name = 'mcp__tapas__notion__notion-create-pages'
    let finish = () => {}
    /** The call as the stream gives it: waiting, then with its own result. */
    function Call() {
      const [done, setDone] = useState(false)
      finish = () => setDone(true)
      return <ToolCall part={part(name, done ? { toolMetadata: heldOpen } : waiting)} onFollowUp={followUp} />
    }
    renderIn(<Call />)
    const header = await screen.findByRole('button', { name: /Notion: Create pages/ })
    expect(within(header).getByText(', waiting for you')).toBeTruthy()
    // Open, the step does not show the plan as if it were the call's result.
    await userEvent.click(header)
    expect(screen.queryByText(/awaiting_approval/)).toBeNull()
    const card = await screen.findByRole('article', { name: /Create pages in Notion/ })
    await userEvent.click(within(card).getByRole('button', { name: 'Create pages' }))
    await waitFor(() => expect(calls.count('POST', '/api/plans/p4/approve')).toBe(1))
    expect(await within(card).findByText('Done. Notion took the call.')).toBeTruthy()
    expect(followUp).not.toHaveBeenCalled()
    // The call's own result arrives: the step is done, and the card stays as what was decided.
    act(() => finish())
    expect(await within(screen.getByRole('button', { name: /Notion: Create pages/ })).findByText(', done')).toBeTruthy()
    expect(screen.getByRole('article', { name: /Create pages in Notion/ })).toBeTruthy()
  })

  it('shows a held call the person declined as declined', async () => {
    mockApi({
      'GET /api/me': { body: me },
      'GET /api/connectors': { body: { items: [notion] } },
      'GET /api/plans/p4': { body: held({ state: 'rejected' }) },
    })
    renderIn(<ToolCall part={part('mcp__tapas__notion__notion-create-pages', { toolMetadata: heldOpen, state: 'output-error', output: undefined, errorText: 'The person declined this change.' })} />)
    const header = await screen.findByRole('button', { name: /Notion: Create pages/ })
    expect(await within(header).findByText('Declined')).toBeTruthy()
  })

  it('shows a held call whose change is no longer kept as its own result, with no card', async () => {
    const calls = mockApi({
      'GET /api/me': { body: me },
      'GET /api/connectors': { body: { items: [notion] } },
      'GET /api/plans/p4': { status: 404, body: { title: 'Not found' } },
    })
    renderIn(<ToolCall part={part('mcp__tapas__notion__notion-create-pages', { toolMetadata: heldOpen })} />)
    const header = await screen.findByRole('button', { name: /Notion: Create pages/ })
    await waitFor(() => expect(calls.count('GET', '/api/plans/p4')).toBeGreaterThan(0))
    expect(within(header).getByText(', done')).toBeTruthy()
    expect(screen.queryByText('This change waits for your approval')).toBeNull()
    expect(screen.queryByText('Loading the change')).toBeNull()
  })

  it('shows a change decided elsewhere once it is read again', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true })
    const calls = mockApi({
      'GET /api/me': { body: me },
      'GET /api/connectors': { body: { items: [notion] } },
      'GET /api/plans/p4': [{ body: held() }, { body: held({ state: 'rejected' }) }],
    })
    renderIn(<ToolCall part={part('mcp__tapas__notion__notion-create-pages', { toolMetadata: approval })} />)
    const card = await screen.findByRole('article', { name: /Create pages in Notion/ })
    await act(() => vi.advanceTimersByTimeAsync(5_000))
    expect(await within(card).findByText('Already decided. You declined it. Nothing changed.')).toBeTruthy()
    expect(within(card).queryByRole('button', { name: 'Create pages' })).toBeNull()
    // Decided: not read again.
    const reads = calls.count('GET', '/api/plans/p4')
    await act(() => vi.advanceTimersByTimeAsync(10_000))
    expect(calls.count('GET', '/api/plans/p4')).toBe(reads)
  })

  it("says why the policy blocked a call, apart from a failure, with the policy's words", async () => {
    mockApi({ 'GET /api/connectors': { body: { items: [notion] } } })
    renderIn(
      <ToolCall
        part={part('mcp__tapas__notion__notion-duplicate-page', { state: 'output-error', output: undefined, errorText: denial.tapas.message, toolMetadata: denial })}
       
      />,
    )
    expect(within(await screen.findByRole('button', { name: /Notion: Duplicate page/ })).getByText(', blocked')).toBeTruthy()
    const notice = screen.getByRole('status', { name: "Blocked by the platform's policy" })
    expect(notice.textContent).toContain('Duplicating Notion pages is turned off.')
    expect(notice.textContent).not.toContain('Not allowed by')
    expect(screen.queryByRole('button', { name: /Try again/ })).toBeNull()
  })

  it('shows a failed call as an error, not as blocked', async () => {
    mockApi({ 'GET /api/connectors': { body: { items: [notion] } } })
    renderIn(<ToolCall part={part('mcp__tapas__notion__notion-search', { state: 'output-error', output: undefined, errorText: 'The connector could not be reached.' })} />)
    expect(within(await screen.findByRole('button', { name: /Notion: Search/ })).getByText(', failed')).toBeTruthy()
    expect(screen.queryByRole('status', { name: "Blocked by the platform's policy" })).toBeNull()
  })
})

describe('followUpOf', () => {
  const decided = (over: Partial<Plan>) => plan(over) as Plan
  it('tells pi what the person decided, and nothing while the plan is not decided', () => {
    expect(followUpOf(decided({ state: 'applied' }), 'notes-create-page in Notes')).toBe(
      'I approved notes-create-page in Notes, and it ran. Continue with what you were doing.',
    )
    expect(followUpOf(decided({ state: 'rejected' }), 'notes-create-page in Notes')).toBe(
      "I declined notes-create-page in Notes. Don't make that change.",
    )
    expect(followUpOf(decided({ state: 'failed', error: 'Notes said no' }), 'notes-create-page in Notes')).toBe(
      'I approved notes-create-page in Notes, but it failed: Notes said no.',
    )
    for (const state of ['pending', 'applying'] as const) expect(followUpOf(decided({ state }), 't in S')).toBeUndefined()
  })
})
