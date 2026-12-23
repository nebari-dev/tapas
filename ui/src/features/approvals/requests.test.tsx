import { act, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { mockApi, renderApp } from '../../test/api'
import { approvalRequest, me, plan } from '../../test/fixtures'

afterEach(() => {
  vi.useRealTimers()
  vi.unstubAllGlobals()
})

const LAPTOP = 'Laptop for Carol, £1,200'

describe('Requests from apps', () => {
  it('shows a waiting request on Activity under Waiting on you: the app, the title, who asked, the details as written, the steps and the expiry', async () => {
    const details = 'Carol needs a new laptop.\nThe old one is <b>five</b> years old.'
    mockApi({ 'GET /api/me': { body: me }, 'GET /api/approval-requests': { body: [approvalRequest({ details })] } })
    renderApp('/activity')
    const section = await screen.findByRole('region', { name: 'Waiting on you' })
    const card = await within(section).findByRole('article', { name: LAPTOP })
    expect(within(card).getByRole('heading', { name: LAPTOP })).toBeTruthy()
    expect(within(card).getByText('Purchases')).toBeTruthy()
    // Whose app asks, so an app cannot pass for another's by its name alone.
    expect(within(card).getByText("Dave's app")).toBeTruthy()
    expect(within(card).getByText('Asked by Carol, as the app says')).toBeTruthy()
    // The app's text is shown as it is: no HTML, no markdown, its line breaks kept.
    const body = card.querySelector('.rq-details') as HTMLElement
    expect(body.textContent).toBe(details)
    expect(body.querySelector('b')).toBeNull()
    const steps = within(within(card).getByRole('list', { name: 'Steps' })).getAllByRole('listitem')
    expect(steps.map((s) => s.textContent)).toEqual(['BobApproved by Bob: Fine by me', 'anyone in financeWaiting', 'Alice'])
    expect(within(card).getByText('Expires in 6 days')).toBeTruthy()
    expect(within(card).getByRole('textbox', { name: 'Comment (optional)' }).getAttribute('maxLength')).toBe('2000')
    expect(within(card).getByRole('button', { name: 'Approve' })).toBeTruthy()
    expect(within(card).getByRole('button', { name: 'Turn down' })).toBeTruthy()
  })

  it('approves with a comment, says the app is told, and keeps the card once the request leaves the list', async () => {
    const approved = approvalRequest({
      step: 2,
      steps: [
        approvalRequest().steps[0],
        { approvers: [{ group: 'finance' }], decision: { decision: 'approve', by: 'u-1', byName: 'Alice', comment: 'Within budget', at: '2026-11-01T13:00:00Z' } },
        approvalRequest().steps[2],
      ],
    })
    const calls = mockApi({
      'GET /api/me': { body: me },
      'GET /api/approval-requests': [{ body: [approvalRequest()] }, { body: [] }],
      'POST /api/approval-requests/r1/decide': { body: approved },
    })
    renderApp('/activity')
    const card = await screen.findByRole('article', { name: LAPTOP })
    await userEvent.type(within(card).getByRole('textbox', { name: 'Comment (optional)' }), 'Within budget')
    await userEvent.click(within(card).getByRole('button', { name: 'Approve' }))
    expect(await within(card).findByText('You approved this. Purchases is told.')).toBeTruthy()
    expect(calls.calls.find((c) => c.method === 'POST')?.body).toEqual({ decision: 'approve', comment: 'Within budget' })
    expect(within(card).queryByRole('button', { name: 'Approve' })).toBeNull()
    expect(within(card).queryByRole('textbox')).toBeNull()
    expect(within(card).getByText('Approved by Alice: Within budget')).toBeTruthy()
    // The list is read again, and no longer has it; the card stays with its result.
    await waitFor(() => expect(calls.count('GET', '/api/approval-requests')).toBe(2))
    expect(screen.getByRole('article', { name: LAPTOP })).toBeTruthy()
    expect(screen.getByText('All decided. Nothing else needs you.')).toBeTruthy()
  })

  it('turns a request down without a comment', async () => {
    const calls = mockApi({
      'GET /api/me': { body: me },
      'GET /api/approval-requests': [{ body: [approvalRequest()] }, { body: [] }],
      'POST /api/approval-requests/r1/decide': { body: approvalRequest({ state: 'declined' }) },
    })
    renderApp('/activity')
    const card = await screen.findByRole('article', { name: LAPTOP })
    await userEvent.click(within(card).getByRole('button', { name: 'Turn down' }))
    expect(await within(card).findByText('You turned this down. Purchases is told.')).toBeTruthy()
    expect(calls.calls.find((c) => c.method === 'POST')?.body).toEqual({ decision: 'decline', comment: '' })
  })

  it('holds both buttons while the decision is sent', async () => {
    let release = () => {}
    const hold = new Promise<void>((r) => (release = r))
    mockApi({
      'GET /api/me': { body: me },
      'GET /api/approval-requests': { body: [approvalRequest()] },
      'POST /api/approval-requests/r1/decide': { body: approvalRequest({ state: 'approved' }), hold },
    })
    renderApp('/activity')
    const card = await screen.findByRole('article', { name: LAPTOP })
    await userEvent.click(within(card).getByRole('button', { name: 'Approve' }))
    await waitFor(() => expect(within(card).getByRole('button', { name: 'Approve' }).hasAttribute('disabled')).toBe(true))
    expect(within(card).getByRole('button', { name: 'Turn down' }).hasAttribute('disabled')).toBe(true)
    release()
    expect(await within(card).findByText('You approved this. Purchases is told.')).toBeTruthy()
  })

  it('says why when the decision is refused, as an alert', async () => {
    mockApi({
      'GET /api/me': { body: me },
      'GET /api/approval-requests': { body: [approvalRequest()] },
      'POST /api/approval-requests/r1/decide': { status: 409, body: { title: 'Someone else decided this step first.' } },
    })
    renderApp('/activity')
    const card = await screen.findByRole('article', { name: LAPTOP })
    await userEvent.click(within(card).getByRole('button', { name: 'Approve' }))
    expect((await within(card).findByRole('alert')).textContent).toBe('Someone else decided this step first.')
    expect(within(card).queryByRole('button', { name: 'Approve' })).toBeNull()
  })

  it('counts waiting requests from apps with the plans on the sidebar item', async () => {
    mockApi({
      'GET /api/me': { body: me },
      'GET /api/plans': { body: [plan()] },
      'GET /api/approval-requests': { body: [approvalRequest(), approvalRequest({ id: 'r2', title: 'Desk for Bob' })] },
      'GET /api/workspaces': { body: { items: [] } },
    })
    renderApp('/activity')
    expect(await screen.findByRole('link', { name: 'Activity, 3 waiting' })).toBeTruthy()
    expect(screen.getByText('3 requests need your decision. Nothing happens until you decide.')).toBeTruthy()
  })

  it('looks as before when the switch is off: nothing waiting, no error, and the list not asked again', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true })
    const calls = mockApi({
      'GET /api/me': { body: me },
      'GET /api/approval-requests': { status: 404, body: { title: 'Not Found' } },
      'GET /api/workspaces': { body: { items: [] } },
    })
    renderApp('/activity')
    const section = await screen.findByRole('region', { name: 'Waiting on you' })
    expect(await within(section).findByText(/^Nothing waits on you\./)).toBeTruthy()
    expect(within(section).queryByRole('article')).toBeNull()
    expect(screen.getByRole('link', { name: 'Activity' })).toBeTruthy()
    await act(() => vi.advanceTimersByTimeAsync(65_000))
    expect(calls.count('GET', '/api/approval-requests')).toBe(1)
  })
})

describe('One request from an app', () => {
  it('opens on its own page as the same card, with the buttons while it waits', async () => {
    mockApi({
      'GET /api/me': { body: me },
      'GET /api/approval-requests/r1': { body: approvalRequest() },
      'GET /api/approval-requests': { body: [approvalRequest()] },
    })
    renderApp('/approvals/requests/r1')
    const card = await screen.findByRole('article', { name: LAPTOP })
    expect(within(card).getByText('Asked by Carol, as the app says')).toBeTruthy()
    expect(within(card).getByRole('button', { name: 'Approve' })).toBeTruthy()
    expect(within(card).getByRole('button', { name: 'Turn down' })).toBeTruthy()
    expect(screen.getByRole('link', { name: 'See everything waiting on you (1)' }).getAttribute('href')).toBe('/activity')
  })

  it.each([
    ['approved', 'This request was approved.'],
    ['declined', 'This request was turned down.'],
    ['expired', 'This request expired before anyone decided.'],
    ['cancelled', 'Purchases withdrew this request.'],
  ])('says so when it is %s, with no buttons', async (state, line) => {
    mockApi({ 'GET /api/me': { body: me }, 'GET /api/approval-requests/r1': { body: approvalRequest({ state }) } })
    renderApp('/approvals/requests/r1')
    const card = await screen.findByRole('article', { name: LAPTOP })
    expect(within(card).getByText(line)).toBeTruthy()
    expect(within(card).queryByRole('button')).toBeNull()
    expect(within(card).queryByRole('textbox')).toBeNull()
    expect(within(card).queryByText('Waiting')).toBeNull()
    expect(screen.getByRole('link', { name: 'See your activity' })).toBeTruthy()
  })

  it('says why when it cannot be read', async () => {
    mockApi({ 'GET /api/me': { body: me }, 'GET /api/approval-requests/r9': { status: 404, body: { title: 'No such request.' } } })
    renderApp('/approvals/requests/r9')
    expect(await screen.findByText('No such request.')).toBeTruthy()
    expect(screen.getByRole('link', { name: 'See your activity' }).getAttribute('href')).toBe('/activity')
  })
})

