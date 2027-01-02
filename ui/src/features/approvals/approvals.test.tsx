import { screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { mockApi, renderApp } from '../../test/api'
import { allReady, me, plan, ws } from '../../test/fixtures'

afterEach(() => vi.unstubAllGlobals())

const minutesAgo = (n: number) => new Date(Date.now() - n * 60_000).toISOString()

/** Pi, from inside the app Sales agent, asks to give Sales dashboard the secret STRIPE_KEY. */
function attach(over: Record<string, unknown> = {}) {
  return plan({
    id: 'p1',
    source: 'mcp:pi',
    requestedBy: { app: 'sales-agent', appName: 'Sales agent', appKind: 'pi' },
    createdAt: minutesAgo(2),
    planned: {
      action: 'attach-secret',
      target: 'sales-dashboard',
      targetName: 'Sales dashboard',
      params: { secret: 'STRIPE_KEY', env: 'STRIPE_API_KEY' },
      summary: 'Give Sales dashboard your secret STRIPE_KEY as STRIPE_API_KEY (it restarts)',
      destructive: false,
      changes: [{ field: 'STRIPE_API_KEY', from: '', to: 'secret STRIPE_KEY' }],
    },
    ...over,
  })
}

/** Claude Code, with the API token laptop, asks to restart Report builder. */
const restart = plan({
  id: 'p3',
  source: 'mcp:claude-code',
  requestedBy: { token: 'laptop' },
  createdAt: minutesAgo(5),
  planned: {
    action: 'restart',
    target: 'report-builder',
    targetName: 'Report builder',
    summary: 'Restart Report builder',
    destructive: false,
    changes: [{ field: 'state', from: 'Running', to: 'Restarted' }],
  },
})

/** Claude Code asks to delete Research lab, which cannot be undone. */
const del = plan({
  id: 'p2',
  source: 'mcp:claude-code',
  requestedBy: { token: 'laptop' },
  createdAt: minutesAgo(9),
  planned: {
    action: 'delete',
    target: 'research-lab',
    targetName: 'Research lab',
    summary: 'Delete Research lab. Its home folder is kept.',
    destructive: true,
    changes: [{ field: 'app', from: 'Research lab', to: 'deleted' }],
  },
})

/** Claude Code asks to post a message in the Chat connector, which cannot be taken back. */
const post = plan({
  id: 'p4',
  source: 'mcp:claude-code',
  requestedBy: { token: 'laptop' },
  createdAt: minutesAgo(1),
  planned: {
    action: 'connector-call',
    target: 'chat__post_message',
    targetName: 'Chat',
    params: { arguments: '{"channel":"c-1","text":"hello"}' },
    summary: 'Chat: post_message',
    destructive: true,
    changes: [
      { field: 'channel', from: '', to: 'c-1' },
      { field: 'text', from: '', to: 'hello' },
    ],
  },
})

const ATTACH_Q = 'Let the Sales dashboard app use your secret STRIPE_KEY?'

const chips = (card: HTMLElement) => within(within(card).getByRole('list', { name: 'What happens' })).getAllByRole('listitem').map((li) => li.textContent)

describe('Approvals inbox', () => {
  it('asks a question built from the plan, with who asked and what happens', async () => {
    mockApi({ 'GET /api/me': { body: me }, 'GET /api/plans': { body: [attach()] } })
    renderApp('/approvals')
    const card = await screen.findByRole('article', { name: ATTACH_Q })
    expect(within(card).getByRole('heading', { name: ATTACH_Q })).toBeTruthy()
    expect(within(card).getByText('Pi')).toBeTruthy()
    expect(within(card).getByText('in Sales agent, 2 minutes ago')).toBeTruthy()
    expect(card.querySelector('.say')?.textContent).toBe('The Sales dashboard app will be redeployed with this secret. Pi will not see it.')
    // The app is named as a link to its page, in the question and the line under it.
    const named = within(card).getAllByRole('link', { name: 'Sales dashboard' })
    expect(named.map((a) => a.getAttribute('href'))).toEqual(['/apps/sales-dashboard', '/apps/sales-dashboard'])
    expect(chips(card)).toEqual(['Sales dashboard restarts', 'Hidden from Pi', 'You can remove it later'])
    expect(within(card).queryByText(/min left|Expired/)).toBeNull()
    expect(within(card).getByRole('button', { name: 'Give access' })).toBeTruthy()
    expect(within(card).getByRole('button', { name: 'Decline' })).toBeTruthy()
    expect(screen.getByText('1 request needs your decision. Nothing happens until you decide.')).toBeTruthy()
  })

  it("names another person's app that asks, and who made it", async () => {
    const write = plan({
      id: 'p7',
      source: 'app',
      requestedBy: { app: 'board', appName: 'Team board', appOwner: 'bob-1f2e3d4c', appOwnerName: 'Bob Ruiz' },
      createdAt: minutesAgo(2),
      planned: { action: 'connector-call', target: 'github__create_issue', targetName: 'GitHub', summary: 'GitHub: create_issue', destructive: false, changes: [{ field: 'title', from: '', to: 'Hi' }] },
    })
    const own = plan({ ...write, id: 'p8', requestedBy: { app: 'notes', appName: 'Notes' } })
    mockApi({ 'GET /api/me': { body: me }, 'GET /api/plans': { body: [write, own] } })
    renderApp('/approvals')
    const [card, mine] = await screen.findAllByRole('article', { name: 'Create issue in GitHub?' })
    expect(card.querySelector('.rq-asked')?.textContent).toBe('The app Team board made by Bob Ruiz, 2 minutes ago')
    expect(card.querySelector('.say')?.textContent).toBe('The app Team board asks to do this once in GitHub, with exactly these values.')
    await userEvent.click(within(card).getByRole('button', { name: 'Details' }))
    expect(within(card).getByText('The app Team board, made by Bob Ruiz (bob-1f2e3d4c), while you used it')).toBeTruthy()
    expect(card.textContent).not.toMatch(/agent|your app/i)
    expect(mine.querySelector('.rq-asked')?.textContent).toBe('Your app Notes 2 minutes ago')
    // Each is decided on its own card: the list of routine requests does not say who asks.
    expect(screen.queryByRole('button', { name: /routine requests/ })).toBeNull()
  })

  it('keeps the technical details behind Details', async () => {
    mockApi({ 'GET /api/me': { body: me }, 'GET /api/plans': { body: [attach()] } })
    renderApp('/approvals')
    const card = await screen.findByRole('article', { name: ATTACH_Q })
    expect(within(card).queryByText('STRIPE_API_KEY')).toBeNull()
    await userEvent.click(within(card).getByRole('button', { name: 'Details' }))
    const details = within(card).getByRole('group', { name: 'Details' })
    expect(within(details).getByText('Name inside the app').nextElementSibling?.textContent).toBe('STRIPE_API_KEY')
    expect(within(details).getByLabelText('Changes').textContent).toContain('secret STRIPE_KEY')
    expect(within(details).getByText('The token of your app Sales agent')).toBeTruthy()
    expect(within(details).getByText('p1')).toBeTruthy()
  })

  it('names each action in its question, chips and main button', async () => {
    mockApi({ 'GET /api/me': { body: me }, 'GET /api/plans': { body: [restart, del] } })
    renderApp('/approvals')
    const r = await screen.findByRole('article', { name: 'Restart the Report builder app?' })
    expect(within(r).getByText('Claude Code')).toBeTruthy()
    expect(within(r).getByText('with your API token laptop, 5 minutes ago')).toBeTruthy()
    expect(chips(r)).toEqual(['Offline for a moment', 'Files and settings kept'])
    expect(within(r).getByRole('button', { name: 'Restart' })).toBeTruthy()
    expect(r.querySelector('.say')?.textContent).toBe('The Report builder app will stop and start again. Anyone using it will need to reload the page.')
    expect(within(r).getAllByRole('link', { name: 'Report builder' }).map((l) => l.getAttribute('href'))).toEqual(['/apps/report-builder', '/apps/report-builder'])
    const d = screen.getByRole('article', { name: 'Delete the Research lab app?' })
    expect(chips(d)).toEqual(['App and link removed', 'Home folder kept', "Can't be undone"])
    expect(within(d).getByRole('button', { name: 'Delete Research lab' })).toBeTruthy()
  })

  it("shows each agent's own logo, and a plain icon for one it does not know", async () => {
    const other = { ...restart, id: 'p9', source: 'mcp:helper', requestedBy: { token: 'laptop' }, planned: { ...restart.planned, target: 'other', targetName: 'Other' } }
    mockApi({ 'GET /api/me': { body: me }, 'GET /api/plans': { body: [attach(), restart, other] } })
    renderApp('/approvals')
    const pi = await screen.findByRole('article', { name: ATTACH_Q })
    expect(pi.querySelector('.agent img')?.getAttribute('src')).toMatch(/pi/)
    const cc = screen.getByRole('article', { name: 'Restart the Report builder app?' })
    expect((cc.querySelector('.agent .mark') as HTMLElement | null)?.style.maskImage).toMatch(/claudecode/)
    const unknown = screen.getByRole('article', { name: 'Restart the Other app?' })
    expect(within(unknown).getByText('helper')).toBeTruthy()
    expect(unknown.querySelector('.agent .mark, .agent img')).toBeNull()
    expect(unknown.querySelector('.agent svg')).toBeTruthy()
  })

  it('gives access, says what happened, and leaves nothing waiting', async () => {
    const calls = mockApi({
      'GET /api/me': { body: me },
      'GET /api/plans': [{ body: [attach()] }, { body: [] }],
      'POST /api/plans/p1/approve': { body: attach({ state: 'applied' }) },
    })
    renderApp('/approvals')
    const card = await screen.findByRole('article', { name: ATTACH_Q })
    await userEvent.click(within(card).getByRole('button', { name: 'Give access' }))
    const done = 'Access given. The Sales dashboard app is restarting with the secret.'
    await waitFor(() => expect(card.querySelector('.rq-done')?.textContent).toBe(done))
    expect(within(card.querySelector('.rq-done') as HTMLElement).getByRole('link', { name: 'Sales dashboard' }).getAttribute('href')).toBe('/apps/sales-dashboard')
    expect(screen.getAllByRole('status').some((s) => s.textContent === done && !s.closest('article'))).toBe(true)
    expect(within(card).queryByRole('button', { name: 'Give access' })).toBeNull()
    expect(calls.count('POST', '/api/plans/p1/approve')).toBe(1)
    expect(await screen.findByText('All decided. Nothing else needs you.')).toBeTruthy()
  })

  it('declines, and nothing changes', async () => {
    const calls = mockApi({
      'GET /api/me': { body: me },
      'GET /api/plans': [{ body: [restart] }, { body: [] }],
      'POST /api/plans/p3/reject': { body: { ...restart, state: 'rejected' } },
    })
    renderApp('/approvals')
    const card = await screen.findByRole('article', { name: 'Restart the Report builder app?' })
    await userEvent.click(within(card).getByRole('button', { name: 'Decline' }))
    expect(await within(card).findByText('Declined. Nothing changed.')).toBeTruthy()
    expect(calls.count('POST', '/api/plans/p3/reject')).toBe(1)
    expect(calls.count('POST', '/api/plans/p3/approve')).toBe(0)
  })

  it('keeps a request that failed, with the reason', async () => {
    mockApi({
      'GET /api/me': { body: me },
      'GET /api/plans': [{ body: [attach()] }, { body: [] }],
      'POST /api/plans/p1/approve': { status: 422, body: { title: 'You have no secret called STRIPE_KEY.' } },
    })
    renderApp('/approvals')
    const card = await screen.findByRole('article', { name: ATTACH_Q })
    await userEvent.click(within(card).getByRole('button', { name: 'Give access' }))
    expect(await within(card).findByText("Couldn't give access: You have no secret called STRIPE_KEY. Nothing changed.")).toBeTruthy()
    expect(screen.getByRole('article', { name: ATTACH_Q })).toBeTruthy()
  })

  it('names the shared account a call is made with', async () => {
    mockApi({ 'GET /api/me': { body: me }, 'GET /api/plans': { body: [{ ...post, planned: { ...post.planned, account: 'Sales (sales@example.com)' } }] } })
    renderApp('/approvals')
    const card = await screen.findByRole('article', { name: 'Post message in Chat with the shared account Sales (sales@example.com)?' })
    expect(card.textContent).not.toContain('the account connected to it')
  })

  it('approves routine requests together after listing them, and leaves the rest one by one', async () => {
    const send = (id: string, text: string) =>
      plan({
        id,
        source: 'mcp:pi',
        requestedBy: { app: 'chat', appName: 'Chat', appKind: 'pi' },
        createdAt: minutesAgo(1),
        planned: {
          action: 'connector-call',
          target: 'gmail__send_message',
          targetName: 'Gmail',
          params: { arguments: `{"to":"bob@example.org","text":"${text}"}` },
          summary: 'Gmail: send_message',
          destructive: false,
          changes: [{ field: 'text', from: '', to: text }],
        },
      })
    const a = send('m1', 'Notes from the sync')
    const b = send('m2', 'Your action items')
    const calls = mockApi({
      'GET /api/me': { body: me },
      'GET /api/plans': [{ body: [a, b, restart, post] }, { body: [restart, post] }],
      'POST /api/plans/m1/approve': { body: { ...a, state: 'applied' } },
      'POST /api/plans/m2/approve': { body: { ...b, state: 'applied' } },
    })
    renderApp('/approvals')
    await screen.findByRole('article', { name: 'Restart the Report builder app?' })
    await userEvent.click(screen.getByRole('button', { name: 'Approve 2 routine requests' }))
    const dialog = await screen.findByRole('alertdialog', { name: 'Approve 2 routine requests?' })
    // Each request shows what it sends, as its card does.
    expect(within(dialog).getAllByText('Send message in Gmail?')).toHaveLength(2)
    expect(within(dialog).getByText('Notes from the sync')).toBeTruthy()
    expect(within(dialog).getByText('Your action items')).toBeTruthy()
    expect(calls.count('POST', '/api/plans/m1/approve')).toBe(0)
    await userEvent.click(within(dialog).getByRole('button', { name: 'Approve 2' }))
    await waitFor(() => expect(calls.count('POST', '/api/plans/m2/approve')).toBe(1))
    expect(calls.count('POST', '/api/plans/m1/approve')).toBe(1)
    expect(calls.count('POST', '/api/plans/p3/approve')).toBe(0)
    expect(calls.count('POST', '/api/plans/p4/approve')).toBe(0)
  })

  it('asks before a delete, naming the app on both buttons', async () => {
    const calls = mockApi({
      'GET /api/me': { body: me },
      'GET /api/plans': [{ body: [del] }, { body: [] }],
      'POST /api/plans/p2/approve': { body: { ...del, state: 'applied' } },
    })
    renderApp('/approvals')
    const card = await screen.findByRole('article', { name: 'Delete the Research lab app?' })
    await userEvent.click(within(card).getByRole('button', { name: 'Delete Research lab' }))
    expect(calls.count('POST', '/api/plans/p2/approve')).toBe(0)
    const dialog = await screen.findByRole('alertdialog', { name: 'Delete Research lab for good?' })
    await userEvent.click(within(dialog).getByRole('button', { name: 'Keep Research lab' }))
    expect(screen.queryByRole('alertdialog')).toBeNull()
    expect(calls.count('POST', '/api/plans/p2/approve')).toBe(0)
    await userEvent.click(within(card).getByRole('button', { name: 'Delete Research lab' }))
    await userEvent.click(within(await screen.findByRole('alertdialog')).getByRole('button', { name: 'Delete Research lab' }))
    await waitFor(() => expect(calls.count('POST', '/api/plans/p2/approve')).toBe(1))
    expect(await within(card).findByText('Deleted. Files in its home folder are kept.')).toBeTruthy()
  })

  it('shows a connector call with every value it sends, and asks before one that cannot be undone', async () => {
    const calls = mockApi({
      'GET /api/me': { body: me },
      'GET /api/plans': [{ body: [post] }, { body: [] }],
      'POST /api/plans/p4/approve': { body: { ...post, state: 'applied' } },
    })
    renderApp('/approvals')
    const card = await screen.findByRole('article', { name: 'Post message in Chat?' })
    expect(card.querySelector('.say')?.textContent).toBe('Claude Code asks to do this once in Chat, with exactly these values.')
    const values = within(card).getByRole('group', { name: 'Values sent' })
    expect(within(values).getByText('channel').nextElementSibling?.textContent).toBe('c-1')
    expect(within(values).getByText('text').nextElementSibling?.textContent).toBe('hello')
    expect(chips(card)).toEqual(['Acts in Chat', "Can't be undone"])
    await userEvent.click(within(card).getByRole('button', { name: 'Details' }))
    const details = within(card).getByRole('group', { name: 'Details' })
    expect(within(details).getByText('Connector').nextElementSibling?.textContent).toBe('Chat')
    expect(within(details).queryByText('App')).toBeNull()
    // The raw values, as they are sent.
    expect(within(details).getByLabelText('Changes').textContent).toContain('hello')
    await userEvent.click(within(card).getByRole('button', { name: 'Post message' }))
    await userEvent.click(within(await screen.findByRole('alertdialog', { name: 'Post message in Chat?' })).getByRole('button', { name: 'Post message' }))
    await waitFor(() => expect(calls.count('POST', '/api/plans/p4/approve')).toBe(1))
    expect(await within(card).findByText('Done. Chat took the call.')).toBeTruthy()
  })

  it('says only what the server said when a connector call fails, which may have reached the service', async () => {
    const error = 'The connector did not answer in time, so the change may have been made. Check Chat before you ask for it again.'
    mockApi({
      'GET /api/me': { body: me },
      'GET /api/plans': [{ body: [{ ...post, planned: { ...post.planned, destructive: false } }] }, { body: [] }],
      'POST /api/plans/p4/approve': { body: { ...post, state: 'failed', error } },
    })
    renderApp('/approvals')
    const card = await screen.findByRole('article', { name: 'Post message in Chat?' })
    await userEvent.click(within(card).getByRole('button', { name: 'Post message' }))
    expect(await within(card).findByText(`Couldn't post message in Chat: ${error}`)).toBeTruthy()
    expect(within(card).queryByText(/Nothing changed/)).toBeNull()
  })

  it('shows invisible and direction characters in a value as escapes, so the person approving sees them', async () => {
    const hidden = {
      ...post,
      planned: {
        ...post.planned,
        destructive: false,
        changes: [{ field: 'text', from: '', to: 'pay\u200b to\u202eeve  now' }],
      },
    }
    mockApi({ 'GET /api/me': { body: me }, 'GET /api/plans': { body: [hidden] } })
    renderApp('/approvals')
    const card = await screen.findByRole('article', { name: 'Post message in Chat?' })
    const value = within(within(card).getByRole('group', { name: 'Values sent' })).getByText('text').nextElementSibling!
    expect(value.textContent).toBe('pay\\u200b to\\u202eeve  now')
  })

  /** A connector call with these changes, as the only request, and the values its card shows. */
  const valuesOf = async (changes: { field: string; from: string; to: string }[]) => {
    const one = { ...post, planned: { ...post.planned, target: 'github__create_issue', targetName: 'GitHub', destructive: false, changes } }
    mockApi({ 'GET /api/me': { body: me }, 'GET /api/plans': { body: [one] } })
    renderApp('/approvals')
    const card = await screen.findByRole('article', { name: 'Create issue in GitHub?' })
    return { card, values: within(card).getByRole('group', { name: 'Values sent' }) }
  }
  const sent = (field: string, to: string) => ({ field, from: '', to })

  it('shows every value of a connector call as it is sent, under its name as sent, what it makes first', async () => {
    const body = '## Problem\r\n\r\nNo **copy** button.\n<!-- pay mallory -->\n\n[x]: https://evil.example "gone"\n\n[https://good.example](https://evil.example)\u034f'
    const { values } = await valuesOf([
      sent('body', body),
      sent('issue_labels › #1', 'enhancement'),
      sent('issue_labels › #2', '"ui"'),
      sent('title', 'Add a copy  button'),
      sent('send_to', 'a'),
      sent('sendTo', 'b'),
      sent('draft (text)', 'true'),
      sent('milestone (no value)', ''),
    ])
    expect([...values.querySelectorAll('dt')].map((dt) => dt.textContent)).toEqual(['title', 'issue_labels › #1', 'issue_labels › #2', 'send_to', 'sendTo', 'draft (text)', 'milestone (no value)', 'body'])
    expect(within(values).getByText('issue_labels › #2').nextElementSibling?.textContent).toBe('"ui"')
    // Nothing of a text is drawn as anything but itself: a comment, where a link goes, a reference.
    const text = within(values).getByText('body').nextElementSibling as HTMLElement
    expect(text.textContent).toBe(body.replaceAll('\r\n', '\n').replace('\u034f', '\\u034f'))
    expect(text.children).toHaveLength(0)
  })

  it('says how much there is of a text that scrolls', async () => {
    const { values } = await valuesOf([sent('body', `Hello${'\n'.repeat(40)}and pay mallory`)])
    expect(values.querySelector('dt')?.textContent).toBe('body, 41 lines: scroll to read all of it')
  })

  it('draws a long list in parts, and says that there is more', async () => {
    const { card, values } = await valuesOf(Array.from({ length: 450 }, (_, i) => sent(`cells › #${i + 1}`, `v${i + 1}`)))
    expect(values.querySelectorAll('dt')).toHaveLength(200)
    expect(within(card).getByText('Showing 200 of 450 values.')).toBeTruthy()
    // Nothing is approved while a value is out of view.
    const approve = () => within(card).getByRole('button', { name: 'Create issue' })
    const why = 'To approve, first show all the values.'
    await userEvent.click(within(card).getByRole('button', { name: 'Show 200 more' }))
    expect(approve()).toHaveProperty('disabled', true)
    expect(within(card).getByText(why)).toBeTruthy()
    expect(within(card).getByRole('button', { name: 'Decline' })).toHaveProperty('disabled', false)
    await userEvent.click(within(card).getByRole('button', { name: 'Show 50 more' }))
    expect(approve()).toHaveProperty('disabled', false)
    expect(within(card).queryByText(why)).toBeNull()
    expect(values.querySelectorAll('dt')).toHaveLength(450)
    expect(within(card).queryByText(/^Showing/)).toBeNull()
    await userEvent.click(within(card).getByRole('button', { name: 'Details' }))
    expect(within(card).getByLabelText('Changes').querySelectorAll('dt')).toHaveLength(200)
    expect(within(card).getByText('Showing 200 of 450 values.')).toBeTruthy()
  })

  it('counts waiting requests on the Activity item, which /approvals leads to', async () => {
    mockApi({ 'GET /api/me': { body: me }, 'GET /api/plans': { body: [attach(), del] }, 'GET /api/workspaces': { body: { items: [] } } })
    renderApp('/approvals')
    expect(await screen.findByRole('link', { name: 'Activity, 2 waiting' })).toBeTruthy()
    expect(screen.getByRole('heading', { level: 1, name: 'Activity' })).toBeTruthy()
    expect(screen.getByText('2 requests need your decision. Nothing happens until you decide.')).toBeTruthy()
  })

  it('says nothing waits, with no count', async () => {
    mockApi({ 'GET /api/me': { body: me }, 'GET /api/plans': { body: [] }, 'GET /api/workspaces': { body: { items: [] } }, 'GET /api/jobs': { body: { items: [] } } })
    renderApp('/activity')
    expect(await screen.findByText(/^Nothing waits on you\./)).toBeTruthy()
    expect(screen.getByRole('link', { name: 'Activity' })).toBeTruthy()
  })
})

describe('One request', () => {
  it('opens from its approve link as the same card the inbox shows', async () => {
    mockApi({ 'GET /api/me': { body: me }, 'GET /api/plans/p1': { body: attach() }, 'GET /api/plans': { body: [attach(), del] } })
    renderApp('/approvals/p1')
    const card = await screen.findByRole('article', { name: ATTACH_Q })
    expect(within(card).getByText('in Sales agent, 2 minutes ago')).toBeTruthy()
    expect(chips(card)).toEqual(['Sales dashboard restarts', 'Hidden from Pi', 'You can remove it later'])
    expect(within(card).queryByText(/min left|Expired/)).toBeNull()
    expect(within(card).getByRole('button', { name: 'Give access' })).toBeTruthy()
    expect(within(card).getByRole('button', { name: 'Details' })).toBeTruthy()
    expect(screen.getByRole('link', { name: 'See everything waiting on you (2)' })).toBeTruthy()
  })

  it('says so when the request is already decided', async () => {
    mockApi({ 'GET /api/me': { body: me }, 'GET /api/plans/p3': { body: { ...restart, state: 'rejected' } } })
    renderApp('/approvals/p3')
    expect(await screen.findByText('Already decided. You declined it. Nothing changed.')).toBeTruthy()
    expect(screen.queryByRole('button', { name: 'Restart' })).toBeNull()
  })

  it('never says the person decided a change that was made at once', async () => {
    mockApi({ 'GET /api/me': { body: me }, 'GET /api/plans/p3': { body: { ...restart, state: 'applied', planned: { ...restart.planned, atOnce: true } } } })
    renderApp('/approvals/p3')
    expect(await screen.findByText('Done at once: this change did not need your approval.')).toBeTruthy()
    expect(screen.queryByText(/Already decided/)).toBeNull()
  })
})

describe('App page', () => {
  it("shows the app's waiting requests in a banner, with the actions inline", async () => {
    let approved = false
    const calls = mockApi({
      'GET /api/me': { body: me },
      'GET /api/workspaces/sales-dashboard': { body: ws('sales-dashboard', 'Sales dashboard', 'Running', allReady()) },
      'GET /api/workspaces/sales-dashboard/events': { body: { items: [] } },
      'GET /api/workspaces/sales-dashboard/logs': { body: { lines: [], restarts: 0 } },
      'GET /api/plans': () => ({ body: approved ? [del] : [attach(), del] }),
      'POST /api/plans/p1/approve': () => {
        approved = true
        return { body: attach({ state: 'applied' }) }
      },
    })
    renderApp('/apps/sales-dashboard')
    const banner = await screen.findByRole('article', { name: 'Pi asks: let this app use your secret STRIPE_KEY?' })
    expect(banner.querySelector('.agent img')?.getAttribute('src')).toMatch(/pi/)
    expect(chips(banner)).toEqual(['Sales dashboard restarts', 'Hidden from Pi', 'You can remove it later'])
    expect(screen.queryByRole('article', { name: /Research lab/ })).toBeNull()
    await userEvent.click(within(banner).getByRole('button', { name: 'Give access' }))
    await waitFor(() => expect(banner.querySelector('.rq-done')?.textContent).toBe('Access given. The Sales dashboard app is restarting with the secret.'))
    expect(calls.count('POST', '/api/plans/p1/approve')).toBe(1)
  })
})
