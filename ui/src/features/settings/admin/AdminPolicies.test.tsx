import { screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, describe, expect, it, vi } from 'vitest'
import type { PolicyRule, PolicySet } from '../../../api'
import { mockApi, renderApp } from '../../../test/api'
import { adminMe, me } from '../../../test/fixtures'

afterEach(() => vi.unstubAllGlobals())

const email: PolicyRule = {
  id: 'email.rego:9',
  package: 'tapas.rules.email',
  effect: 'require_approval',
  title: 'Email sends need approval',
  description: 'An email leaves the company, so a person approves each send.',
  file: 'email.rego',
  line: 9,
  connectors: ['gmail'],
  tools: ['send_draft', 'send_email'],
  conditions: [
    { kind: 'connector', values: ['gmail'], text: 'The connector is gmail', rego: 'input.where.connector == "gmail"' },
    { kind: 'tool', values: ['send_draft', 'send_email'], text: 'The tool is one of send_draft, send_email', rego: 'input.where.tool in send' },
    { rego: 'count(input.what.arguments) > 2' },
  ],
  source: '# METADATA\n# title: Email sends need approval\nrequire_approval contains rego.metadata.rule() if {\n\tinput.where.connector == "gmail"\n}',
}

const greenhouse: PolicyRule = {
  id: 'greenhouse.rego:6',
  package: 'tapas.rules.greenhouse',
  effect: 'deny',
  title: 'Only recruiting uses Greenhouse',
  description: 'Only the recruiting group may use Greenhouse.',
  file: 'greenhouse.rego',
  line: 6,
  connectors: ['greenhouse'],
  tools: [],
  conditions: [{ kind: 'group', negated: true, values: ['recruiting'], text: 'The person is not in the recruiting group', rego: 'not "recruiting" in input.who.groups' }],
  source: 'deny contains rego.metadata.rule() if {}',
}

const set = (over: Partial<PolicySet> = {}): PolicySet => ({ revision: 'c177efd6afde', files: [], rules: [email, greenhouse], ...over })

describe('Policies settings', () => {
  it('lists each loaded rule with its connector, what it does, and where it is', async () => {
    mockApi({ 'GET /api/me': { body: adminMe }, 'GET /api/admin/connector-policies': { body: set() }, 'GET /api/admin/connectors': { body: { items: [] } } })
    renderApp('/settings/policies')
    const table = await screen.findByRole('table', { name: 'Policies' })
    const rows = within(table).getAllByRole('row').slice(1)
    expect(rows).toHaveLength(2)
    expect(within(rows[0]).getByRole('link', { name: 'Email sends need approval' }).getAttribute('href')).toBe('/settings/policies/email.rego%3A9')
    expect(within(rows[0]).getByText('Needs approval')).toBeTruthy()
    expect(within(rows[0]).getByText('email.rego:9')).toBeTruthy()
    expect(within(rows[1]).getByText('Blocked')).toBeTruthy()
  })

  it('says when no rules loaded, so every call is blocked, and why', async () => {
    mockApi({
      'GET /api/me': { body: adminMe },
      'GET /api/admin/connector-policies': { body: set({ revision: '', rules: [], failed: { revision: 'abc', error: 'slack.rego:7: rego_parse_error' } }) },
    })
    renderApp('/settings/policies')
    const alert = await screen.findByRole('alert')
    expect(alert.textContent).toContain('every connector call is blocked')
    expect(alert.textContent).toContain('slack.rego:7: rego_parse_error')
    expect(screen.queryByRole('button', { name: 'Check the call' })).toBeNull()
  })

  it('warns when a newer version of the rules did not load', async () => {
    mockApi({
      'GET /api/me': { body: adminMe },
      'GET /api/admin/connector-policies': { body: set({ failed: { revision: 'abc', error: 'slack.rego:7: rego_parse_error' } }) },
      'GET /api/admin/connectors': { body: { items: [] } },
    })
    renderApp('/settings/policies')
    expect((await screen.findByRole('status', { name: /did not load. The rules below still apply/ })).textContent).toContain('rego_parse_error')
    expect(screen.getByRole('table', { name: 'Policies' })).toBeTruthy()
  })

  it('shows a rule as its checks in turn, what it does, and its Rego', async () => {
    mockApi({
      'GET /api/me': { body: adminMe },
      'GET /api/admin/connector-policies': { body: set({ files: [{ name: 'email.rego', source: 'package tapas.rules.email\n\nsend := {"send_email"}' }] }) },
      'GET /api/admin/connectors': { body: { items: [{ id: 'c1', slug: 'gmail', name: 'Gmail', catalogId: 'gmail', tools: [] }] } },
    })
    renderApp('/settings/policies/email.rego%3A9')
    expect(await screen.findByRole('heading', { name: 'Email sends need approval' })).toBeTruthy()
    expect(screen.getByText('email.rego:9 · tapas.rules.email')).toBeTruthy()
    const flow = screen.getByRole('list', { name: 'How Email sends need approval decides' })
    const steps = within(flow).getAllByRole('listitem')
    expect(steps.map((s) => s.querySelector('.pflow-head')?.textContent)).toEqual([
      'An agent calls a tool',
      'The call goes to Gmail',
      'The tool is one ofsend_draftsend_email',
      'count(input.what.arguments) > 2',
      'Waits for approval',
    ])
    expect(within(steps[1]).getByText('Connector')).toBeTruthy()
    expect(within(steps[3]).getByText('Rego')).toBeTruthy()
    expect(within(steps[1]).getByText('Not this rule')).toBeTruthy()
    expect(screen.getByText('Every check must hold for this rule to act.')).toBeTruthy()
    // The whole file, not only the rule.
    expect(screen.getByLabelText('Rego of Email sends need approval').textContent).toContain('send := {"send_email"}')
  })

  it('says when a rule is gone from the loaded rules', async () => {
    mockApi({ 'GET /api/me': { body: adminMe }, 'GET /api/admin/connector-policies': { body: set() } })
    renderApp('/settings/policies/gone.rego%3A1')
    expect(await screen.findByText('This rule is not in the loaded rules any more.')).toBeTruthy()
    expect(screen.getByRole('link', { name: 'All policies' })).toBeTruthy()
  })

  it('traces a tried call through the rule, then says what every rule decides', async () => {
    vi.stubGlobal('matchMedia', (q: string) => ({ matches: q.includes('reduce'), media: q, addEventListener() {}, removeEventListener() {} }))
    const api = mockApi({
      'GET /api/me': { body: adminMe },
      'GET /api/admin/connector-policies': { body: set() },
      'GET /api/admin/connectors': {
        body: { items: [{ id: 'c1', slug: 'greenhouse', name: 'Greenhouse', tools: [{ name: 'list_candidates' }], toolModes: { list_candidates: 'read' } }] },
      },
      'POST /api/admin/connector-policies/evaluate': {
        body: {
          effect: 'allow',
          rules: [],
          trace: { rule: 'greenhouse.rego:6', held: false, checks: ['failed'] },
        },
      },
    })
    renderApp('/settings/policies/greenhouse.rego%3A6')
    const flow = await screen.findByRole('list', { name: 'How Only recruiting uses Greenhouse decides' })
    const steps = within(flow).getAllByRole('listitem')
    expect(steps.some((s) => s.dataset.state)).toBe(false)
    // It starts with the rule's own connector.
    expect((screen.getByLabelText('Connector') as HTMLInputElement).value).toBe('greenhouse')
    await userEvent.type(screen.getByLabelText('Tool'), 'list_candidates')
    await userEvent.type(screen.getByLabelText('Groups'), 'recruiting')
    await userEvent.click(screen.getByRole('button', { name: 'Trace the call' }))
    await waitFor(() =>
      expect(api.calls.find((c) => c.method === 'POST')?.body).toEqual({
        connector: 'greenhouse',
        tool: 'list_candidates',
        mode: 'read',
        groups: ['recruiting'],
        approved: false,
        rule: 'greenhouse.rego:6',
      }),
    )
    // With reduced motion the whole trace shows at once.
    await waitFor(() => expect(steps.map((s) => s.dataset.state)).toEqual(['held', 'failed', 'skipped']))
    expect(within(steps[1]).getByText(', does not hold')).toBeTruthy()
    expect(screen.getByText('The call took a "no" branch, so this rule does not act on it.')).toBeTruthy()
    const result = screen.getByRole('status', { name: 'What the rules decide' })
    expect(result.textContent).toContain('This rule does not apply to the call.')
    expect(result.textContent).toContain('Allowed')
  })

  it('shows when the call passes every check', async () => {
    vi.stubGlobal('matchMedia', (q: string) => ({ matches: q.includes('reduce'), media: q, addEventListener() {}, removeEventListener() {} }))
    mockApi({
      'GET /api/me': { body: adminMe },
      'GET /api/admin/connector-policies': { body: set() },
      'GET /api/admin/connectors': { body: { items: [] } },
      'POST /api/admin/connector-policies/evaluate': {
        body: {
          effect: 'deny',
          reason: 'Only the recruiting group may use Greenhouse.',
          rules: [{ id: 'greenhouse.rego:6', title: 'Only recruiting uses Greenhouse' }],
          trace: { rule: 'greenhouse.rego:6', held: true, checks: ['held'] },
        },
      },
    })
    renderApp('/settings/policies/greenhouse.rego%3A6')
    await userEvent.type(await screen.findByLabelText('Tool'), 'list_candidates')
    await userEvent.click(screen.getByRole('button', { name: 'Trace the call' }))
    const flow = screen.getByRole('list', { name: 'How Only recruiting uses Greenhouse decides' })
    await waitFor(() => expect(within(flow).getAllByRole('listitem').map((s) => s.dataset.state)).toEqual(['held', 'held', 'held']))
    expect(screen.getByText('The call passed every check, so this rule acts: blocked.')).toBeTruthy()
    expect(screen.getByRole('status', { name: 'What the rules decide' }).textContent).toContain('This rule applies to the call.')
  })

  it('tries the call as a scheduled job would make it', async () => {
    vi.stubGlobal('matchMedia', (q: string) => ({ matches: q.includes('reduce'), media: q, addEventListener() {}, removeEventListener() {} }))
    const api = mockApi({
      'GET /api/me': { body: adminMe },
      'GET /api/admin/connector-policies': { body: set() },
      'GET /api/admin/connectors': { body: { items: [] } },
      'POST /api/admin/connector-policies/evaluate': { body: { effect: 'allow', rules: [], trace: { rule: 'greenhouse.rego:6', held: false, checks: ['failed'] } } },
    })
    renderApp('/settings/policies/greenhouse.rego%3A6')
    await userEvent.type(await screen.findByLabelText('Tool'), 'list_candidates')
    await userEvent.click(screen.getByRole('switch', { name: /As a scheduled job/ }))
    // A job's call is a read nobody approves.
    expect(screen.queryByRole('switch', { name: /Already approved/ })).toBeNull()
    await userEvent.type(screen.getByLabelText('Job'), 'nightly-sync')
    await userEvent.click(screen.getByRole('radio', { name: 'By hand' }))
    await userEvent.type(screen.getByLabelText('Granted tools'), 'list_candidates, get_candidate')
    await userEvent.click(screen.getByRole('button', { name: 'Trace the call' }))
    await waitFor(() =>
      expect(api.calls.find((c) => c.method === 'POST')?.body).toEqual({
        connector: 'greenhouse',
        tool: 'list_candidates',
        mode: 'read',
        groups: [],
        approved: false,
        rule: 'greenhouse.rego:6',
        job: { name: 'nightly-sync', trigger: 'manual', grant: [{ connector: 'greenhouse', tools: ['list_candidates', 'get_candidate'] }] },
      }),
    )
  })

  it('leaves trying a call to the rule pages', async () => {
    mockApi({ 'GET /api/me': { body: adminMe }, 'GET /api/admin/connector-policies': { body: set() }, 'GET /api/admin/connectors': { body: { items: [] } } })
    renderApp('/settings/policies')
    await screen.findByRole('table', { name: 'Policies' })
    expect(screen.queryByRole('button', { name: /the call/ })).toBeNull()
  })

  it('is for platform admins only', async () => {
    mockApi({ 'GET /api/me': { body: me } })
    renderApp('/settings')
    await screen.findByRole('navigation', { name: 'Settings sections' })
    expect(screen.queryByRole('link', { name: 'Policies' })).toBeNull()
  })
})
