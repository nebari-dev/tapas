import { screen, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { openFileUrl } from '../../lib/files'
import { mockApi, renderApp } from '../../test/api'
import { engines, me, sizes, weeklyDetail, weeklyView } from '../../test/fixtures'

afterEach(() => {
  vi.unstubAllGlobals()
})

const agent = { prompt: 'Read the open tickets.\nWrite a short summary.', folder: 'reports', skills: ['skills/triage.md', 'skills/tone.md'], maxTokens: 50000 }

const run = (over: object = {}) => ({
  id: 'run-7',
  trigger: 'schedule',
  outcome: 'Succeeded',
  startTime: '2026-10-26T05:00:00Z',
  finishTime: '2026-10-26T05:04:00Z',
  outputPath: 'jobs/weekly-report/run-7',
  outputs: ['jobs/weekly-report/run-7/transcript.jsonl', 'jobs/weekly-report/run-7/summary.md'],
  modelUsage: { requests: 12, tokensIn: 40000, tokensOut: 8210, maxTokens: 200000 },
  ...over,
})

function base(detail: object, extra: Record<string, unknown> = {}) {
  return mockApi({
    'GET /api/me': { body: me },
    'GET /api/engines': { body: { items: engines } },
    'GET /api/sizes': { body: { items: sizes } },
    'GET /api/jobs': { body: { items: [weeklyView] } },
    'GET /api/jobs/weekly-report': { body: { ...weeklyDetail, engine: 'agent', source: '', kernel: undefined, runs: [], ...detail } },
    ...extra,
  })
}

const section = async () => (await screen.findByRole('region', { name: 'Agent' })) as HTMLElement

describe('Job page agent block', () => {
  it('shows the prompt with its line breaks, the folder, the skills and the token cap', async () => {
    base({ agent })
    renderApp('/jobs/weekly-report')
    const s = await section()
    const prompt = within(s).getByLabelText('Prompt')
    expect(prompt.textContent).toBe('Read the open tickets.\nWrite a short summary.')
    expect(prompt.className).toContain('agent-prompt')
    expect(within(s).getByText('reports')).toBeTruthy()
    expect(within(within(s).getByRole('list', { name: 'Skills' })).getAllByRole('listitem').map((i) => i.textContent)).toEqual([
      'skills/triage.md',
      'skills/tone.md',
    ])
    expect(within(s).getByText('50,000 tokens per run')).toBeTruthy()
  })

  it('names the home folder and the default cap when they are not set', async () => {
    base({ agent: { prompt: 'Say hello.' } })
    renderApp('/jobs/weekly-report')
    const s = await section()
    expect(within(s).getByText('Home folder')).toBeTruthy()
    expect(within(s).getByText('200,000 tokens per run (the default)')).toBeTruthy()
    expect(within(s).getByText('None')).toBeTruthy()
  })

  it('folds a long prompt until asked', async () => {
    const long = Array.from({ length: 30 }, (_, i) => `Step ${i + 1}: check the queue.`).join('\n')
    base({ agent: { prompt: long } })
    renderApp('/jobs/weekly-report')
    const s = await section()
    expect(within(s).getByLabelText('Prompt').textContent).not.toContain('Step 30')
    await userEvent.click(within(s).getByRole('button', { name: 'Show the whole prompt' }))
    expect(within(s).getByLabelText('Prompt').textContent).toBe(long)
  })

  it('shows no agent block and keeps the source for a job without one', async () => {
    base({ engine: 'papermill', source: 'reports/weekly.ipynb' })
    renderApp('/jobs/weekly-report')
    await screen.findByText('Details')
    expect(screen.queryByRole('region', { name: 'Agent' })).toBeNull()
    expect(screen.getByText('Source')).toBeTruthy()
  })

  it('shows no empty source for an agent job', async () => {
    base({ agent })
    renderApp('/jobs/weekly-report')
    await section()
    expect(screen.queryByText('Source')).toBeNull()
  })
})

describe('Job page agent runs', () => {
  it('shows each run the model requests and tokens against its cap, with a meter', async () => {
    base({ agent, runs: [run()] })
    renderApp('/jobs/weekly-report')
    const usage = await screen.findByText('12 requests, 48,210 of 200,000 tokens')
    const row = usage.closest('tr') as HTMLElement
    const meter = within(row).getByRole('meter', { name: 'Tokens used' })
    expect(meter.getAttribute('value')).toBe('48210')
    expect(meter.getAttribute('max')).toBe('200000')
  })

  it('says one request in the singular', async () => {
    base({ agent, runs: [run({ modelUsage: { requests: 1, tokensIn: 900, tokensOut: 100, maxTokens: 200000 } })] })
    renderApp('/jobs/weekly-report')
    expect(await screen.findByText('1 request, 1,000 of 200,000 tokens')).toBeTruthy()
  })

  it('marks a run that used up its tokens', async () => {
    const capped = run({
      outcome: 'Failed',
      reason: 'AgentTokenCapReached',
      title: 'The agent used up its tokens',
      outputs: ['jobs/weekly-report/run-7/transcript.jsonl'],
      modelUsage: { requests: 30, tokensIn: 190000, tokensOut: 10000, maxTokens: 200000 },
    })
    base({ agent, runs: [capped] })
    renderApp('/jobs/weekly-report')
    const row = (await screen.findByText('The agent used up its tokens')).closest('tr') as HTMLElement
    const usage = within(row).getByText('30 requests, 200,000 of 200,000 tokens')
    expect(usage.className).toContain('errmsg')
  })

  it('reads clearly when the run found no model', async () => {
    const none = run({
      outcome: 'Failed',
      reason: 'AgentModelUnavailable',
      title: 'No model for the agent',
      outputs: [],
      modelUsage: { requests: 0, tokensIn: 0, tokensOut: 0, maxTokens: 200000 },
    })
    base({ agent, runs: [none] })
    renderApp('/jobs/weekly-report')
    const row = (await screen.findByText('No model for the agent')).closest('tr') as HTMLElement
    expect(within(row).getByText('0 requests, 0 of 200,000 tokens').className).not.toContain('errmsg')
  })

  it('lists the summary first, by name', async () => {
    base({ agent, runs: [run()] })
    renderApp('/jobs/weekly-report')
    const row = (await screen.findByText('12 requests, 48,210 of 200,000 tokens')).closest('tr') as HTMLElement
    const links = within(row).getAllByRole('link')
    expect(links.map((l) => l.textContent)).toEqual(['Summary', 'transcript.jsonl'])
    expect(links[0].getAttribute('href')).toBe(openFileUrl('jobs/weekly-report/run-7/summary.md'))
  })
})

describe('Job page agent editor', () => {
  it('saves a changed prompt, folder, skills and cap', async () => {
    const saved = { prompt: 'Read the closed tickets.', folder: '', skills: ['skills/triage.md'], maxTokens: 0 }
    const api = base({ agent }, { 'PUT /api/jobs/weekly-report/agent': { body: { ...weeklyDetail, engine: 'agent', source: '', runs: [], agent: saved } } })
    renderApp('/jobs/weekly-report')
    await userEvent.click(within(await section()).getByRole('button', { name: 'Change agent' }))
    const s = await section()
    const prompt = within(s).getByRole('textbox', { name: 'Prompt' })
    await userEvent.clear(prompt)
    await userEvent.type(prompt, 'Read the closed tickets.')
    await userEvent.clear(within(s).getByRole('textbox', { name: 'Folder' }))
    const skills = within(s).getByRole('textbox', { name: 'Skills' })
    expect((skills as HTMLTextAreaElement).value).toBe('skills/triage.md\nskills/tone.md')
    await userEvent.clear(skills)
    await userEvent.type(skills, 'skills/triage.md{enter}')
    await userEvent.clear(within(s).getByRole('spinbutton', { name: 'Token cap' }))
    await userEvent.click(within(s).getByRole('button', { name: 'Save agent' }))
    expect(await within(await section()).findByText('200,000 tokens per run (the default)')).toBeTruthy()
    expect(api.calls.find((c) => c.method === 'PUT')?.body).toEqual({ agent: saved })
    expect(screen.queryByRole('button', { name: 'Save agent' })).toBeNull()
  })

  it('shows why the agent was not saved', async () => {
    base(
      { agent },
      { 'PUT /api/jobs/weekly-report/agent': { status: 403, body: { status: 403, title: 'Only the job owner can change what its agent is asked.' } } },
    )
    renderApp('/jobs/weekly-report')
    await userEvent.click(within(await section()).getByRole('button', { name: 'Change agent' }))
    await userEvent.type(within(await section()).getByRole('textbox', { name: 'Prompt' }), ' Be brief.')
    await userEvent.click(screen.getByRole('button', { name: 'Save agent' }))
    expect(await screen.findByText('Only the job owner can change what its agent is asked.')).toBeTruthy()
  })
})
