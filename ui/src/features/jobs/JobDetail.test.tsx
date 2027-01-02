import { screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { location, mockApi, renderApp, type Reply } from '../../test/api'
import { engines, failureProblem, grantJobDetail, me, printTimeDetail, RUN_VALUES_OWNER_ONLY, voidGrantJobDetail } from '../../test/fixtures'

afterEach(() => vi.unstubAllGlobals())

const PATH = '/api/jobs/nightly'

function open(detail: unknown, routes: Record<string, Reply | Reply[]> = {}, user: unknown = me) {
  const api = mockApi({ 'GET /api/me': { body: user }, 'GET /api/engines': { body: { items: engines } }, 'GET /api/jobs': { body: { items: [] } }, [`GET ${PATH}`]: { body: detail }, ...routes })
  renderApp('/jobs/nightly')
  return api
}

const items = (el: HTMLElement, name: string) => within(within(el).getByRole('list', { name })).getAllByRole('listitem')

describe('Job page: connector calls', () => {
  it('shows the calls, the rules, the examples and who approved, read-only', async () => {
    open(grantJobDetail)
    const card = await screen.findByRole('region', { name: 'Connector calls' })
    const calls = items(card, 'Calls it may make')
    expect(calls).toHaveLength(1)
    expect(calls[0].textContent).toContain('send_message')
    expect(calls[0].textContent).toContain('in gmail')
    expect(calls[0].textContent).toContain('Writes')
    expect(items(card, 'Rules enforced on these calls')[0].textContent).toBe("Mail only to the ownergmail__send_message sends only to the job's owner")
    expect(items(card, 'Allowed examples')).toHaveLength(1)
    const denied = items(card, 'Denied examples')
    expect(denied).toHaveLength(3)
    expect(denied[1].textContent).toContain('Mail with someone else in cc')
    expect(denied[1].textContent).toContain('"cc": [ "someone.else@example.com" ]')
    expect(within(card).getByText(/Approved by alice-6ec77f7d on .*1 Dec.*12:00/)).toBeTruthy()
    // Nothing in the grant can be edited.
    expect(within(card).queryAllByRole('textbox')).toHaveLength(0)
    expect(within(card).getAllByRole('button').map((b) => b.textContent)).toEqual(['Remove connector access'])
    // A grant that holds has no warning.
    expect(screen.queryByText("This job's connector calls are refused")).toBeNull()
  })

  it('warns on the job page that a write call covered only by a call limit has unchecked arguments', async () => {
    const rule = { template: 'max-calls-per-run', tool: 'gmail__send_message', title: 'At most 3 calls a run', description: 'gmail__send_message is called at most 3 times in one run' }
    open({ ...grantJobDetail, connectors: { ...grantJobDetail.connectors, rules: [rule] } })
    const card = await screen.findByRole('region', { name: 'Connector calls' })
    expect(items(card, 'Calls it may make')[0].textContent).toContain('Its arguments are not checked.')
  })

  it('does not warn where a rule checks the write call\'s arguments', async () => {
    open(grantJobDetail)
    const card = await screen.findByRole('region', { name: 'Connector calls' })
    expect(items(card, 'Calls it may make')[0].textContent).not.toContain('not checked')
  })

  it('says "you" when the reader approved the calls', async () => {
    open(grantJobDetail, {}, { ...me, id: 'alice-6ec77f7d' })
    const card = await screen.findByRole('region', { name: 'Connector calls' })
    expect(await within(card).findByText(/Approved by you on/)).toBeTruthy()
  })

  it('has no connector section for a job that makes no calls', async () => {
    open({ ...printTimeDetail, name: 'nightly' })
    expect(await screen.findByRole('heading', { name: 'Print the time' })).toBeTruthy()
    expect(screen.queryByRole('region', { name: 'Connector calls' })).toBeNull()
  })

  it('warns that a void grant refuses every call, with the reason, and still shows the grant', async () => {
    open(voidGrantJobDetail)
    const banner = await screen.findByRole('status', { name: "This job's connector calls are refused" })
    expect(banner.textContent).toContain('The job was changed after its connector calls were approved.')
    expect(banner.textContent).toContain('until a new plan for the job is approved')
    const card = screen.getByRole('region', { name: 'Connector calls' })
    expect(items(card, 'Calls it may make')[0].textContent).toContain('search_issues')
    expect(within(card).getByRole('button', { name: 'Remove connector access' })).toBeTruthy()
  })

  it.each([
    ['tool-mode-changed', 'An admin changed a tool or connector this job calls after the approval.'],
    ['owner-email-changed', "The owner's email address changed after the approval."],
  ])('words the void reason %s', async (voidReason, words) => {
    open({ ...voidGrantJobDetail, connectors: { ...voidGrantJobDetail.connectors, voidReason } })
    expect((await screen.findByRole('status', { name: "This job's connector calls are refused" })).textContent).toContain(words)
  })

  it('says when an ended approval ended, and what to do', async () => {
    open({ ...voidGrantJobDetail, connectors: { ...voidGrantJobDetail.connectors, voidReason: 'approval-ended', until: '2027-01-31T18:00:00Z' } })
    const banner = await screen.findByRole('status', { name: "This job's connector calls are refused" })
    expect(banner.textContent).toContain('The approval of its connector calls ended on Sun, 31 Jan 2027, 18:00 UTC.')
    expect(banner.textContent).toContain('ask your coding agent to propose it again')
    expect(within(screen.getByRole('region', { name: 'Connector calls' })).getByText(/Ended on Sun, 31 Jan 2027, 18:00 UTC\./)).toBeTruthy()
  })

  it('says when an approval that holds ends', async () => {
    open({ ...grantJobDetail, connectors: { ...grantJobDetail.connectors, until: '2027-01-31T18:00:00Z' } })
    const card = await screen.findByRole('region', { name: 'Connector calls' })
    expect(within(card).getByText(/Ends on Sun, 31 Jan 2027, 18:00 UTC\./)).toBeTruthy()
  })

  it('removes the access with a DELETE, only after a confirm', async () => {
    const api = open(grantJobDetail, {
      [`GET ${PATH}`]: [{ body: grantJobDetail }, { body: { ...grantJobDetail, connectors: undefined } }],
      [`DELETE ${PATH}/connectors`]: { status: 204 },
    })
    await userEvent.click(await screen.findByRole('button', { name: 'Remove connector access' }))
    const dialog = screen.getByRole('alertdialog', { name: 'Remove connector access from nightly?' })
    expect(api.count('DELETE', `${PATH}/connectors`)).toBe(0)
    // Backing out sends nothing.
    await userEvent.click(within(dialog).getByRole('button', { name: 'Keep access' }))
    expect(screen.queryByRole('alertdialog')).toBeNull()
    expect(api.count('DELETE', `${PATH}/connectors`)).toBe(0)

    await userEvent.click(screen.getByRole('button', { name: 'Remove connector access' }))
    await userEvent.click(within(screen.getByRole('alertdialog')).getByRole('button', { name: 'Remove access' }))
    await waitFor(() => expect(screen.queryByRole('region', { name: 'Connector calls' })).toBeNull())
    expect(api.count('DELETE', `${PATH}/connectors`)).toBe(1)
    expect(screen.queryByRole('alertdialog')).toBeNull()
  })

  it("shows the server's words when the access cannot be removed, and keeps the grant", async () => {
    const refusal = "Only the job's owner, signed in in the browser, can remove its connector calls. No API token can, not even an agent's own."
    open(grantJobDetail, { [`DELETE ${PATH}/connectors`]: { status: 403, body: { title: 'Forbidden', status: 403, detail: refusal } } })
    await userEvent.click(await screen.findByRole('button', { name: 'Remove connector access' }))
    const dialog = screen.getByRole('alertdialog')
    await userEvent.click(within(dialog).getByRole('button', { name: 'Remove access' }))
    expect(await within(dialog).findByText(refusal)).toBeTruthy()
    expect(screen.getByRole('region', { name: 'Connector calls' })).toBeTruthy()
  })

  it("shows the server's words when a run with other values is for the owner only", async () => {
    const run = { id: 'run-1', trigger: 'manual', outcome: 'Failed', reason: failureProblem.reason, parameters: { day: '2026-12-01' } }
    const detail = { ...grantJobDetail, parameters: [{ name: 'day', type: 'string', default: '' }], lastRun: run, runs: [run], problem: failureProblem }
    const api = open(detail, {
      [`POST ${PATH}/run`]: { status: 403, body: { title: 'Forbidden', status: 403, detail: RUN_VALUES_OWNER_ONLY } },
      [`GET ${PATH}/runs/run-1/log`]: { body: '' },
    })
    await userEvent.click(await screen.findByRole('button', { name: 'Re-run with same inputs' }))
    expect(await screen.findByText(RUN_VALUES_OWNER_ONLY)).toBeTruthy()
    expect(api.calls.find((c) => c.method === 'POST')?.body).toEqual({ parameters: { day: '2026-12-01' } })
  })
})

describe('Job page: runs', () => {
  it('labels each run by what started it: an answer, a person or the schedule', async () => {
    const runs = [
      { id: 'run-3', trigger: 'answer', outcome: 'Succeeded' },
      { id: 'run-2', trigger: 'manual', outcome: 'Succeeded' },
      { id: 'run-1', trigger: 'schedule', outcome: 'Succeeded' },
    ]
    open({ ...grantJobDetail, lastRun: runs[0], runs })
    const rows = within(await screen.findByRole('table')).getAllByRole('rowheader')
    expect(rows.map((r) => r.querySelector('.muted')?.textContent)).toEqual(['After an answer', 'Started by hand', 'On schedule'])
  })
})

describe('Job page: delete', () => {
  const detail = { ...printTimeDetail, name: 'nightly' }

  it('deletes the job with a DELETE, only after a confirm, and goes back to Workflows', async () => {
    const api = open(detail, { [`DELETE ${PATH}`]: { status: 204 } })
    await userEvent.click(await screen.findByRole('button', { name: 'Delete' }))
    const dialog = screen.getByRole('alertdialog', { name: 'Delete Print the time?' })
    expect(dialog.textContent).toContain('Its run folders in your home folder are kept.')
    // Backing out sends nothing and puts focus back on Delete.
    await userEvent.click(within(dialog).getByRole('button', { name: 'Cancel' }))
    expect(screen.queryByRole('alertdialog')).toBeNull()
    expect(document.activeElement).toBe(screen.getByRole('button', { name: 'Delete' }))
    expect(api.count('DELETE', PATH)).toBe(0)

    await userEvent.click(screen.getByRole('button', { name: 'Delete' }))
    await userEvent.click(within(screen.getByRole('alertdialog')).getByRole('button', { name: 'Delete' }))
    await waitFor(() => expect(location()).toBe('/jobs'))
    expect(api.count('DELETE', PATH)).toBe(1)
  })

  it("shows the server's words when the job cannot be deleted, and stays on the page", async () => {
    const refusal = 'The job changed while you looked at it. Reload and try again.'
    open(detail, { [`DELETE ${PATH}`]: { status: 409, body: { title: 'Conflict', status: 409, detail: refusal } } })
    await userEvent.click(await screen.findByRole('button', { name: 'Delete' }))
    const dialog = screen.getByRole('alertdialog')
    await userEvent.click(within(dialog).getByRole('button', { name: 'Delete' }))
    expect(await within(dialog).findByText(refusal)).toBeTruthy()
    expect(location()).toBe('/jobs/nightly')
  })
})
