// The Morning PR summary run, with placeholder data: a script with
// approved connector calls (two GitHub searches, a mail send) that took
// 2m 43s from Run now to its end and printed one line. The run page's
// tests, and pnpm mock, show it.
import type { RunActivity, RunStep, RunView } from '../../api'

const PRESSED = Date.parse('2026-12-14T07:00:00Z')
const at = (s: number) => new Date(PRESSED + s * 1000).toISOString()

export const MORNING_JOB = 'morning-pr-summary'
export const MORNING_RUN = 'r-7'
export const MORNING_COMMAND = 'python samples/chat/pr-summary/run.py'
export const MORNING_LOG = 'review requests: 39, own PRs: 84, sent: True\n'

const stage = (id: string, stage: RunStep['stage'], from: number, text: string, until?: number, extra: Partial<RunStep> = {}): RunStep => ({
  id,
  kind: 'stage',
  stage,
  at: at(from),
  ...(until === undefined ? {} : { until: at(until) }),
  text,
  ...extra,
})

const call = (id: string, s: number, tool: string, asked: Record<string, string>, rule: string, allowed = true): RunStep => ({
  id,
  kind: 'call',
  stage: 'running',
  at: at(s),
  text: (allowed ? 'Called ' : 'Tapas refused ') + tool,
  ...(allowed ? {} : { problem: true }),
  call: { tool, connector: tool.split('__')[0], allowed, outcome: allowed ? 'ok' : 'denied_job_policy', rule, asked: Object.entries(asked).map(([name, value]) => ({ name, value })) },
})

/** Every step of the finished run, as GET .../activity answers them. */
export const morningSteps: RunStep[] = [
  stage('asked', 'queued', 0, 'You asked for this run', 2),
  stage('started', 'starting', 2, 'Tapas started the run'),
  stage('k/1/room', 'waiting', 3, 'Waiting for a machine with enough memory', 21, { detail: '0/3 nodes are available: 3 Insufficient memory.' }),
  stage('k/1/placed', 'starting', 21, 'Placed on a machine'),
  stage('k/1/pull:spec.containers{app}', 'pulling', 22, 'Downloaded the image ghcr.io/example/jobs-python:1.4 in 12.3s', 34),
  stage('k/1/step:runner-install', 'starting', 35, 'Prepared the run', 37),
  stage('k/1/step:env-install', 'installing', 38, 'Installed the packages', 115),
  stage('k/1/command', 'running', 117, 'Ran the command, which exited with code 0', 163),
  call('call/0', 120, 'github__search_pull_requests', { query: 'is:open review-requested:@me' }, 'On the list of calls you approved'),
  call('call/1', 128, 'github__search_pull_requests', { query: 'is:open author:@me' }, 'On the list of calls you approved'),
  call('call/2', 160, 'google-gmail__send_message', { to: 'alice@example.com', subject: 'Morning PR summary' }, 'Mail goes only to you'),
  stage('ended', 'finished', 163, 'Finished in 2m 43s'),
]

export const morningRunView: RunView = {
  id: MORNING_RUN,
  trigger: 'manual',
  startTime: at(2),
  finishTime: at(163),
  outcome: 'Succeeded',
  outputs: [],
}

export const morningActivity: RunActivity = { run: morningRunView, steps: morningSteps, reset: true, cursor: '12.done', done: true }

/** The same run 2m in: installed, the command running, one call made. */
export const morningGoing: RunActivity = {
  run: { ...morningRunView, finishTime: undefined, outcome: 'Running' },
  steps: [...morningSteps.slice(0, 7), stage('k/1/command', 'running', 117, 'Running the command'), morningSteps[8]],
  reset: true,
  cursor: '9.going',
  done: false,
  waitingOn: 'Waiting for the command to finish.',
}

/** The job, as GET /api/jobs/morning-pr-summary answers it. */
export const morningJob = {
  name: MORNING_JOB,
  displayName: 'Morning PR summary',
  engine: 'command',
  source: '',
  command: MORNING_COMMAND,
  template: 'jobs-python',
  nextRuns: [],
  phase: 'Ready',
  recent: ['Succeeded'],
  lastRun: morningRunView,
  notify: { onFailure: true, onSuccess: false },
  parameters: [],
  run: { retries: 0 },
  runs: [morningRunView],
  env: [],
  size: '',
}
