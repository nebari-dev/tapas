import { cleanup, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { mockApi, renderApp } from '../../test/api'
import { JOB_PLANS_OFF, jobConnectorsPlan, me, plan } from '../../test/fixtures'
import { uncheckedWrites } from './JobConnectorsPlan'

afterEach(() => vi.unstubAllGlobals())

const ID = jobConnectorsPlan.id
const QUESTION = 'Create the job nightly-sync and let it call Fake?'

function open(over: Record<string, unknown> = {}, routes: Record<string, unknown> = {}) {
  const planned = { ...jobConnectorsPlan.planned, job: { ...jobConnectorsPlan.planned.job, ...over } }
  const api = mockApi({ 'GET /api/me': { body: me }, [`GET /api/plans/${ID}`]: { body: { ...jobConnectorsPlan, planned } }, ...routes } as Parameters<typeof mockApi>[0])
  renderApp(`/approvals/${ID}`)
  return api
}

const items = (card: HTMLElement, name: string) => within(within(card).getByRole('list', { name })).getAllByRole('listitem')

describe('A job-connectors plan on its approval page', () => {
  it('shows the schedule, the command, the secrets and that the job runs as you', async () => {
    const { settings } = jobConnectorsPlan.planned.job
    open({ settings: settings.map((s) => (s.field === 'Secrets' ? { ...s, to: 'WAREHOUSE_PASSWORD, SLACK_TOKEN' } : s)) })
    const card = await screen.findByRole('article', { name: QUESTION })
    const job = within(card).getByRole('group', { name: 'The job' })
    expect(within(job).getByText('Every day at 06:00 (UTC)')).toBeTruthy()
    expect(within(job).getByText('python sync.py')).toBeTruthy()
    expect(within(job).getByText('WAREHOUSE_PASSWORD, SLACK_TOKEN')).toBeTruthy()
    expect(within(within(card).getByRole('list', { name: 'What happens' })).getByText('Runs as you')).toBeTruthy()
    expect(within(card).getByRole('button', { name: 'Create job' })).toBeTruthy()
  })

  it('says a job with no secrets has none, and one with no schedule runs on demand', async () => {
    open({ schedule: undefined, settings: undefined })
    const job = within(await screen.findByRole('article', { name: QUESTION })).getByRole('group', { name: 'The job' })
    expect(within(job).getByText('None')).toBeTruthy()
    expect(within(job).getByText('Run on demand')).toBeTruthy()
  })

  it('says when the approval ends, and that one without an end date lasts until access is removed', async () => {
    open({ until: '2027-01-31T18:00:00Z' })
    let job = within(await screen.findByRole('article', { name: QUESTION })).getByRole('group', { name: 'The job' })
    expect(within(job).getByText('Approval ends')).toBeTruthy()
    expect(within(job).getByText('Sun, 31 Jan 2027, 18:00 UTC')).toBeTruthy()
    cleanup()
    open()
    job = within(await screen.findByRole('article', { name: QUESTION })).getByRole('group', { name: 'The job' })
    expect(within(job).getByText('Never. You can remove access at any time.')).toBeTruthy()
  })

  it('says when the approval before the change ends, when that changes', async () => {
    const ends = async (until: string | undefined, had: { until?: string }) => {
      open({ until, had: { calls: [], rules: [], ...had } })
      const job = within(await screen.findByRole('article', { name: QUESTION })).getByRole('group', { name: 'The job' })
      const text = within(job).getByText('Approval ends').nextElementSibling?.textContent
      cleanup()
      return text
    }
    const [jan, feb] = ['2027-01-31T18:00:00Z', '2027-02-28T18:00:00Z']
    expect(await ends(feb, { until: jan })).toBe('BeforeSun, 31 Jan 2027, 18:00 UTCAfterSun, 28 Feb 2027, 18:00 UTC')
    expect(await ends(feb, {})).toBe('BeforeNeverAfterSun, 28 Feb 2027, 18:00 UTC')
    expect(await ends(undefined, { until: jan })).toBe('BeforeSun, 31 Jan 2027, 18:00 UTCAfterNever. You can remove access at any time.')
    expect(await ends(jan, { until: jan })).toBe('Sun, 31 Jan 2027, 18:00 UTC')
  })

  it('shows each general limit as the rule words it', async () => {
    const rule = {
      template: 'argument-limits',
      tool: 'fake__post',
      title: 'Limits on fake__post',
      description: 'Only to channel "C1" (channel). Values are compared exactly, letter case included.',
    }
    open({ rules: [rule] })
    const card = await screen.findByRole('article', { name: QUESTION })
    const rules = items(card, 'Rules enforced on these calls')
    expect(rules[0].textContent).toContain('Limits on fake__post')
    expect(rules[0].textContent).toContain('Only to channel "C1" (channel).')
    expect(within(card).queryByText(/Its arguments are not checked/)).toBeNull()
  })

  it('says that it does not show everything of a plan stored without the settings', async () => {
    open({ settings: undefined })
    const card = await screen.findByRole('article', { name: QUESTION })
    expect(within(card).getByText(/does not show everything the job is set to/)).toBeTruthy()
    cleanup()
    open({ settings: [{ field: 'Command', from: '', to: 'python sync.py' }] })
    expect(within(await screen.findByRole('article', { name: QUESTION })).queryByText(/does not show/)).toBeNull()
  })

  it('shows what the job does in the words of its agent, and each setting, from what to what', async () => {
    const planned = {
      ...jobConnectorsPlan.planned,
      params: { ...jobConnectorsPlan.planned.params, words: 'Syncs your records.' },
      job: {
        ...jobConnectorsPlan.planned.job,
        settings: [
          { field: 'Schedule', from: 'Every day at 05:00 (UTC)', to: 'Every day at 06:00 (UTC)' },
          { field: 'Command', from: '', to: 'python sync.py' },
          { field: 'Variable REGION', from: '', to: 'eu' },
        ],
        unshown: ['one of its settings'],
      },
    }
    open({}, { [`GET /api/plans/${ID}`]: { body: { ...jobConnectorsPlan, planned } } })
    const card = await screen.findByRole('article', { name: QUESTION })
    expect(within(card).getByText('Syncs your records.')).toBeTruthy()
    const job = within(card).getByRole('group', { name: 'The job' })
    expect(within(job).getAllByRole('term').map((e) => e.textContent)).toEqual(['Schedule', 'Command', 'Variable REGION', 'Approval ends'])
    expect(within(job).getByText('Before').nextElementSibling?.textContent).toBe('Every day at 05:00 (UTC)')
    expect(within(job).getByText('After').nextElementSibling?.textContent).toBe('Every day at 06:00 (UTC)')
    expect(within(job).getByText('eu')).toBeTruthy()
    expect(within(card).getByText(/does not show one of its settings/)).toBeTruthy()
  })

  it('shows a schedule there are no words for as it is stored, before and after', async () => {
    const stored = 'As stored: */7 9 * * * (Europe/London)'
    open({ schedule: '*/7 9 * * * Europe/London', unshown: ['its schedule'], settings: [{ field: 'Schedule', from: 'Every Monday at 09:00 (Europe/London)', to: stored }] })
    const job = within(await screen.findByRole('article', { name: QUESTION })).getByRole('group', { name: 'The job' })
    expect(job.textContent).toContain('Every Monday at 09:00 (Europe/London)')
    expect(job.textContent).toContain(stored)
  })

  it('shows a new schedule there are no words for as it is stored', async () => {
    const stored = 'As stored: */7 9 * * * (Europe/London)'
    open({ schedule: '*/7 9 * * * Europe/London', unshown: ['its schedule'], settings: [{ field: 'Schedule', from: '', to: stored }] })
    const job = within(await screen.findByRole('article', { name: QUESTION })).getByRole('group', { name: 'The job' })
    expect(within(job).getByText(stored)).toBeTruthy()
  })

  it('lists each call with its connector and mode, and each rule in the words of Tapas', async () => {
    open()
    const card = await screen.findByRole('article', { name: QUESTION })
    const calls = items(card, 'Calls it may make')
    expect(calls).toHaveLength(2)
    expect(calls[0].textContent).toContain('echo')
    expect(calls[0].textContent).toContain('in Fake')
    expect(calls[0].textContent).toContain('Reads')
    expect(calls[1].textContent).toContain('post')
    expect(calls[1].textContent).toContain('in Fake')
    expect(calls[1].textContent).toContain('Writes')
    const rules = items(card, 'Rules enforced on these calls')
    expect(rules).toHaveLength(1)
    expect(rules[0].textContent).toContain('At most 3 calls of fake__post per run')
    expect(rules[0].textContent).toContain("Each run of the job may call fake__post at most 3 times, over all its attempts; later calls are refused. The call's arguments are not checked.")
  })

  it('names the shared account a call is made with', async () => {
    const calls = (jobConnectorsPlan.planned.job.calls ?? []).map((c, i) => (i === 0 ? { ...c, account: 'Sales (sales@example.com)' } : c))
    open({ calls })
    const listed = items(await screen.findByRole('article', { name: QUESTION }), 'Calls it may make')
    expect(listed[0].textContent).toContain('with the shared account Sales (sales@example.com)')
    expect(listed[1].textContent).not.toContain('shared')
  })

  it('tells two connectors of one name apart, in the question and in the calls', async () => {
    open({
      calls: [
        { connector: 'fake', connectorName: 'Fake', tool: 'fake__echo', mode: 'read' },
        { connector: 'fake2', connectorName: 'fake', tool: 'fake2__echo', mode: 'read' },
      ],
    })
    const card = await screen.findByRole('article', { name: 'Create the job nightly-sync and let it call Fake and fake (fake2)?' })
    const calls = items(card, 'Calls it may make')
    expect(calls[0].textContent).toContain('in FakeReads')
    expect(calls[1].textContent).toContain('in fake (fake2)')
  })

  it('shows the short name of a connector that has the name of another not on the page', async () => {
    open({ calls: [{ connector: 'fake2', connectorName: 'Fake', tool: 'fake2__echo', mode: 'read' }] })
    const card = await screen.findByRole('article', { name: 'Create the job nightly-sync and let it call Fake (fake2)?' })
    expect(items(card, 'Calls it may make')[0].textContent).toContain('in Fake (fake2)')
  })

  it('warns that a write call covered only by a call limit has unchecked arguments', async () => {
    open()
    const calls = items(await screen.findByRole('article', { name: QUESTION }), 'Calls it may make')
    expect(calls[0].textContent).not.toContain('not checked')
    expect(calls[1].textContent).toContain('Its arguments are not checked. The job may send anything to this tool, up to the call limit.')
  })

  it('warns on the call a limit alone covers, not on one whose name ends another connector\'s', async () => {
    const calls = [
      { connector: 'google-gmail', connectorName: 'Google Gmail', tool: 'google-gmail__send_message', mode: 'write' },
      { connector: 'gmail', connectorName: 'Gmail', tool: 'gmail__send_message', mode: 'write' },
    ]
    const rules = [
      { template: 'recipient-is-owner', tool: 'google-gmail__send_message', title: 'Mail only to the owner', description: "google-gmail__send_message sends only to the job's owner" },
      { template: 'max-calls-per-run', tool: 'gmail__send_message', title: 'At most 3 calls of gmail__send_message per run', description: 'Each run may call gmail__send_message at most 3 times.' },
    ]
    open({ calls, rules })
    const list = items(await screen.findByRole('article', { name: /^Create the job nightly-sync and let it call/ }), 'Calls it may make')
    expect(list[0].textContent).not.toContain('not checked')
    expect(list[1].textContent).toContain('Its arguments are not checked.')
  })

  it('shows the examples as allowed and denied cases', async () => {
    open()
    const card = await screen.findByRole('article', { name: QUESTION })
    expect(items(card, 'Allowed examples').map((li) => li.textContent)).toEqual(['Call 3 of fake__post in one run'])
    expect(items(card, 'Denied examples').map((li) => li.textContent)).toEqual(['Call 4 of fake__post in one run'])
  })

  it('says the contents of the script file are not covered', async () => {
    open()
    const card = await screen.findByRole('article', { name: QUESTION })
    expect(within(card).getByText('This approval covers the command, not the contents of the files it runs. If a script changes later, the job keeps these calls.')).toBeTruthy()
  })

  it('shows no Rego and nothing of the internal parameters, folded or not', async () => {
    open()
    const card = await screen.findByRole('article', { name: QUESTION })
    await userEvent.click(within(card).getByRole('button', { name: 'Details' }))
    const text = card.textContent ?? ''
    expect(text).not.toContain('package ')
    expect(text).not.toMatch(/deny/i)
    // The agent token's id, the pins and the digest stay inside params.
    expect(text).not.toContain('vninxkthhbqt6ql4')
    expect(text).not.toContain('connectorUrl')
    expect(text).not.toContain('runsDigest')
  })

  it('asks to allow calls for a job that exists, linked to its page', async () => {
    open({ creates: false })
    const card = await screen.findByRole('article', { name: 'Let the job nightly-sync call Fake?' })
    expect(within(card).getByRole('link', { name: 'nightly-sync' }).getAttribute('href')).toBe('/jobs/nightly-sync')
    expect(within(card).getByRole('button', { name: 'Allow calls' })).toBeTruthy()
  })

  it('approves with one click and says the job may make the calls', async () => {
    const api = open({}, { [`POST /api/plans/${ID}/approve`]: { body: plan({ ...jobConnectorsPlan, state: 'applied' }) } })
    const card = await screen.findByRole('article', { name: QUESTION })
    await userEvent.click(within(card).getByRole('button', { name: 'Create job' }))
    expect(await within(card).findByText(/Created\. The job/)).toBeTruthy()
    expect(within(card).getByRole('link', { name: 'nightly-sync' }).getAttribute('href')).toBe('/jobs/nightly-sync')
    expect(api.count('POST', `/api/plans/${ID}/approve`)).toBe(1)
  })

  it("shows the server's words when job plans are off on the install", async () => {
    open({}, { [`POST /api/plans/${ID}/approve`]: { status: 409, body: { title: JOB_PLANS_OFF, status: 409 } } })
    const card = await screen.findByRole('article', { name: QUESTION })
    await userEvent.click(within(card).getByRole('button', { name: 'Create job' }))
    const alert = await within(card).findByRole('alert')
    await waitFor(() => expect(alert.textContent).toBe(`Couldn't create nightly-sync: ${JOB_PLANS_OFF} Nothing changed.`))
  })
})

describe('uncheckedWrites', () => {
  const cap = (tool: string) => ({ template: 'max-calls-per-run', tool, title: `At most 3 calls of ${tool} per run`, description: `Each run of the job may call ${tool} at most 3 times.` })
  const orgs = (tool: string) => ({ template: 'repo-in-orgs', tool, title: `${tool} only in acme`, description: `Every repository and owner ${tool} names must be in acme.` })
  const write = (tool: string) => ({ tool, mode: 'write' })

  it('names a write call that only a call limit covers', () => {
    expect([...uncheckedWrites([write('github__create_issue')], [cap('github__create_issue')])]).toEqual(['github__create_issue'])
  })

  it('leaves out a write call another rule checks, and every read call', () => {
    const calls = [write('github__create_issue'), { tool: 'github__search_issues', mode: 'read' }]
    expect(uncheckedWrites(calls, [cap('github__create_issue'), orgs('github__create_issue')]).size).toBe(0)
  })

  it('does not take a rule on a longer tool name for one on the shorter', () => {
    const calls = [write('github__create_issue'), write('github__create_issue_comment')]
    const rules = [cap('github__create_issue'), orgs('github__create_issue_comment')]
    expect([...uncheckedWrites(calls, rules)]).toEqual(['github__create_issue'])
  })

  it('does not take a rule on google-gmail__send_message for one on gmail__send_message', () => {
    const calls = [write('google-gmail__send_message'), write('gmail__send_message')]
    const rules = [
      { template: 'recipient-is-owner', tool: 'google-gmail__send_message', title: 'Mail only to the owner', description: 'google-gmail__send_message sends only to the job\'s owner' },
      cap('gmail__send_message'),
    ]
    expect([...uncheckedWrites(calls, rules)]).toEqual(['gmail__send_message'])
  })

  it('claims nothing where the rules do not say their template', () => {
    expect(uncheckedWrites([write('gmail__send_message')], [{ tool: 'gmail__send_message', title: 'Mail only to the owner', description: 'gmail__send_message sends only to the owner' }]).size).toBe(0)
  })

  it('claims nothing where the rules do not say their tool', () => {
    // A plan stored before rules named their tool: its recipient-is-owner rule
    // covers gmail__send_message, but nothing says so.
    const rules = [{ template: 'recipient-is-owner', title: 'Mail only to the owner', description: 'gmail__send_message sends only to the owner' }]
    expect(uncheckedWrites([write('gmail__send_message')], rules).size).toBe(0)
  })
})

describe('What a job may call, from text Tapas did not write', () => {
  it('shows a mode it does not know as it is, never as a style, and treats it as a write', async () => {
    const calls = [{ connector: 'fake', connectorName: 'Fake‮', tool: 'fake__post', mode: 'read sr-only' }]
    open({ calls, rules: [], examples: [] })
    const card = await screen.findByRole('article', { name: /^Create the job nightly-sync/ })
    const call = items(card, 'Calls it may make')[0]
    expect(call.querySelector('.sr-only')).toBeNull()
    expect(call.textContent).toContain('read sr-only')
    expect(call.textContent).toContain('Fake\\u202e')
    expect(call.textContent).toContain('Its arguments are not checked')
  })
})
