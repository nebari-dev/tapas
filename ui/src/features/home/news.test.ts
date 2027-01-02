import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import type { JobRuns, JobView, Plan, RunMessage, SharedApp } from '../../api'
import { plan, stepsAt, ws } from '../../test/fixtures'
import { agentSaid, appUpdates, approvalUpdates, decidedUpdates, historyRunUpdates, newest, plainText, runUpdates, sharedUpdates } from './news'

const NOW = Date.parse('2026-12-19T12:00:00Z')
const daysAgo = (d: number) => new Date(NOW - d * 86400_000).toISOString()

// The fixtures are dated from NOW, so the code under test reads the same clock.
beforeEach(() => {
  vi.useFakeTimers({ toFake: ['Date'] })
  vi.setSystemTime(NOW)
})
afterEach(() => vi.useRealTimers())

function job(name: string, finished: string | undefined, over: Partial<JobView> = {}): JobView {
  return {
    name,
    displayName: `${name} job`,
    engine: 'workflow',
    source: '',
    template: 'workflow',
    phase: 'Ready',
    nextRuns: [],
    recent: [],
    lastRun: finished ? { id: 'r1', trigger: 'schedule', outcome: 'Succeeded', finishTime: finished, outputs: [] } : undefined,
    ...over,
  }
}

function shared(name: string, via: string, createdAt: string, over: Partial<SharedApp> = {}): SharedApp {
  return { name, displayName: name, kind: 'streamlit', template: 'streamlit', phase: 'Running', url: `/u/ana/${name}/`, owner: { id: 'ana', displayName: 'Ana Lima' }, via, createdAt, ...over }
}

describe('runUpdates', () => {
  it('lists runs that ended this week, with their files, and leaves out older and running ones', () => {
    const got = runUpdates(
      [
        job('brief', daysAgo(1), { lastRun: { id: 'r9', trigger: 'schedule', outcome: 'Succeeded', finishTime: daysAgo(1), outputs: ['a.html', 'b.csv'] } }),
        job('old', daysAgo(9)),
        job('going', undefined, { lastRun: { id: 'r2', trigger: 'manual', outcome: 'Running', outputs: [] } }),
      ],
      NOW,
    )
    expect(got.map((u) => [u.title, u.body, u.to])).toEqual([['brief job', 'Finished with 2 files.', '/jobs/brief/runs/r9']])
  })

  it('says why a run failed', () => {
    const [u] = runUpdates([job('mailer', daysAgo(0.5), { problem: { title: 'The script exited with an error' } as JobView['problem'] })], NOW)
    expect(u).toMatchObject({ body: 'The script exited with an error', failed: true })
  })
})

describe('runUpdates outcomes', () => {
  it('counts a run that timed out, was lost or missed as failed, and says skipped or canceled plainly', () => {
    const ended = (name: string, outcome: string) => job(name, daysAgo(1), { lastRun: { id: 'r1', trigger: 'schedule', outcome, finishTime: daysAgo(1), outputs: [] } })
    const got = runUpdates([ended('t', 'TimedOut'), ended('l', 'Lost'), ended('m', 'Missed'), ended('s', 'Skipped'), ended('c', 'Cancelled'), ended('ok', 'Succeeded')], NOW)
    expect(got.map((u) => [u.job, u.failed, u.succeeded, u.body])).toEqual([
      ['t', true, false, 'The run took too long and was stopped.'],
      ['l', true, false, 'The run was lost before it finished.'],
      ['m', true, false, 'The run did not start in time.'],
      ['s', false, false, 'Skipped.'],
      ['c', false, false, 'Canceled.'],
      ['ok', false, true, 'Finished.'],
    ])
  })
})

describe('sharedUpdates', () => {
  it('lists apps shared with the person this week, with the owner, and leaves out apps open to everyone', () => {
    const got = sharedUpdates(
      [
        shared('deals', 'user', daysAgo(2), { agentPrompt: 'Track open deals by stage' }),
        shared('wiki', 'signed-in', daysAgo(1)),
        shared('old', 'user', daysAgo(20)),
      ],
      NOW,
    )
    expect(got).toHaveLength(1)
    expect(got[0]).toMatchObject({ title: 'deals', body: 'Track open deals by stage', person: 'Ana Lima', to: '/u/ana/deals/', external: true })
  })

  it('sends a stopped app an editor may change to its drafts', () => {
    const [u] = sharedUpdates([shared('deals', 'editor', daysAgo(1), { phase: 'Stopped' })], NOW)
    expect(u).toMatchObject({ to: '/editing/ana/deals', external: false, body: 'Ana Lima shared this app with you.' })
  })
})

describe('approvalUpdates', () => {
  it('shows one waiting approval as its question, with who asked', () => {
    const got = approvalUpdates([plan({ createdAt: daysAgo(0.1), requestedBy: { person: 'bo', personName: 'Bo Diaz' } }), plan({ id: 'p2', state: 'applied' })] as Plan[])
    expect(got).toHaveLength(1)
    expect(got[0]).toMatchObject({ key: 'plan:p1', person: 'Bo Diaz', to: '/approvals/p1' })
    expect(got[0].body).toMatch(/^Asked by Bo Diaz, \d+ hours? ago\.$/)
  })

  it("names another person's app that asks", () => {
    const app = { source: 'app', requestedBy: { app: 'board', appName: 'Team board', appOwner: 'bo-1', appOwnerName: 'Bo Diaz' }, createdAt: daysAgo(0.1) }
    expect(approvalUpdates([plan(app)] as Plan[])[0].body).toMatch(/^Asked by the app Team board, made by Bo Diaz, \d+ hours? ago\.$/)
    expect(decidedUpdates([plan({ ...app, state: 'applied' })] as Plan[])[0].body).toBe('Asked by the app Team board, made by Bo Diaz.')
  })

  it('folds several waiting approvals into one, led by the newest', () => {
    const got = approvalUpdates([plan({ createdAt: daysAgo(2) }), plan({ id: 'p2', createdAt: daysAgo(1), planned: { action: 'restart', target: 'deals', targetName: 'Deals', summary: '', destructive: false, changes: [] } })] as Plan[])
    expect(got).toHaveLength(1)
    expect(got[0]).toMatchObject({ key: 'plans', title: '2 approvals wait for you', to: '/activity', plan: 'p2' })
    expect(got[0].body).toMatch(/^The newest: .*Deals/)
  })
})

describe('appUpdates', () => {
  it('lists apps that failed with what is wrong', () => {
    const got = appUpdates([ws('broken', 'Broken app', 'Failed', stepsAt(2, 'ImagePullFailed')), ws('fine', 'Fine', 'Running', [])])
    expect(got.map((u) => u.title)).toEqual(['Broken app'])
    expect(got[0].failed).toBe(true)
  })
})

describe('newest', () => {
  it('puts the newest first and those with no time last', () => {
    const a = { key: 'a', at: 1 } as never
    const b = { key: 'b', at: 3 } as never
    const c = { key: 'c', at: 0 } as never
    expect(newest([a, c], [b]).map((u: { key: string }) => u.key)).toEqual(['b', 'a', 'c'])
  })
})

describe('agentSaid', () => {
  it("takes the agent's last reply as plain words", () => {
    const messages = [
      { id: '1', role: 'user', parts: [{ type: 'text', text: 'Write the brief' }] },
      { id: '2', role: 'assistant', parts: [{ type: 'text', text: 'Looking.' }] },
      {
        id: '3',
        role: 'assistant',
        parts: [
          { type: 'dynamic-tool', toolName: 'gmail' },
          { type: 'text', text: '## Brief\n\n**Northwind** moved to [proposal](https://x.test).\n- Sam owes pricing' },
        ],
      },
    ] as RunMessage[]
    expect(agentSaid(messages)).toBe('Brief Northwind moved to proposal. Sam owes pricing')
  })

  it('says nothing for a run without an agent', () => {
    expect(agentSaid([])).toBe('')
  })
})

describe('plainText', () => {
  it('drops code blocks and images', () => {
    expect(plainText('Done.\n```sh\nls\n```\n![chart](c.png)')).toBe('Done.')
  })
})

describe('historyRunUpdates', () => {
  it('lists each finished run once, named as the job list names it', () => {
    const run = (id: string, finishTime?: string, outcome = 'Succeeded') => ({ id, trigger: 'schedule' as const, outcome, finishTime, outputs: [] })
    const week1: JobRuns = { job: 'brief', moreScheduled: false, scheduled: [], runs: [run('r1', daysAgo(1)), run('r0', daysAgo(2), 'Failed')] }
    const week2: JobRuns = { job: 'brief', moreScheduled: false, scheduled: [], runs: [run('r0', daysAgo(2), 'Failed'), run('r9')] }
    const got = historyRunUpdates([week1, week2], [job('brief', daysAgo(1))])
    expect(got.map((u) => [u.key, u.title, u.failed])).toEqual([
      ['run:brief:r1', 'brief job', false],
      ['run:brief:r0', 'brief job', true],
    ])
  })
})

describe('a run that set its result', () => {
  it('reads as that line, never as its agent\'s last words', () => {
    const run = { id: 'r1', trigger: 'answer' as const, outcome: 'Succeeded', finishTime: daysAgo(1), outputs: [], result: 'Both accepted the next steps.' }
    const [u] = historyRunUpdates([{ job: 'talk', moreScheduled: false, scheduled: [], runs: [run] }], [job('talk', daysAgo(1))])
    expect(u).toMatchObject({ body: 'Both accepted the next steps.', hasResult: true, succeeded: true })
    const [plain] = historyRunUpdates([{ job: 'talk', moreScheduled: false, scheduled: [], runs: [{ ...run, result: undefined }] }], [job('talk', daysAgo(1))])
    expect(plain).toMatchObject({ body: 'Finished.', hasResult: false })
  })
})

describe('decidedUpdates', () => {
  it('leads each with what became of it, dated when it was decided', () => {
    const got = decidedUpdates([
      plan({ id: 'a', state: 'applied', decidedAt: daysAgo(1), requestedBy: { app: 'pi-agent', appName: 'Sales agent', appKind: 'pi' }, source: 'mcp:pi' }),
      plan({ id: 'r', state: 'rejected', decidedAt: daysAgo(2), requestedBy: { person: 'bo', personName: 'Bo Diaz' } }),
      plan({ id: 'f', state: 'failed', error: 'the app is gone', decidedAt: daysAgo(3) }),
    ] as Plan[])
    expect(got.map((u) => [u.title.split(':')[0], u.body])).toEqual([
      ['Approved', 'Asked in Sales agent.'],
      ['Declined', 'Asked by Bo Diaz.'],
      ['Failed', expect.stringContaining('the app is gone')],
    ])
    expect(got[0]).toMatchObject({ at: Date.parse(daysAgo(1)), agentKind: 'pi', to: '/approvals/a' })
    expect(got[1].person).toBe('Bo Diaz')
  })

  it('says a change made at once was done, not that the person approved it', () => {
    const p = plan({ id: 'o', state: 'applied', decidedAt: daysAgo(1) }) as Plan
    p.planned.atOnce = true
    expect(decidedUpdates([p])[0].title).toMatch(/^Done: /)
  })
})
