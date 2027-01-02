// Home's "New updates": what changed for the person lately, newest first.
// Each update comes from data the gateway already serves: a workflow run that
// finished, an app someone shared with them, an approval that waits on them,
// or an app that stopped working. The words are the platform's or the
// agent's own; nothing here writes a summary.
import type { ApprovalRequest, JobRuns, JobView, Plan, RunMessage, RunView, SharedApp, Workspace } from '../../api'
import { problemStep } from '../apps/status'
import { visibleText } from '../../lib/visibleText'
import { isFailedOutcome } from '../jobs/format'
import { agentOf, askedLine, askerName, describe, failed as failedText } from '../approvals/copy'

/** How far back a finished run or a newly shared app still counts as new on Home. */
export const NEW_FOR_MS = 7 * 24 * 3600 * 1000

/** How far back the Activity page reaches: as long as decided approvals are kept. */
export const ACTIVITY_MS = 30 * 24 * 3600 * 1000

export type UpdateKind = 'run' | 'shared' | 'approval' | 'app' | 'notice'

export interface Update {
  key: string
  kind: UpdateKind
  /** When it happened, in ms; 0 when unknown, which sorts it last. */
  at: number
  title: string
  /** The words under the title; a workflow run's agent text replaces it once read. */
  body: string
  /** Where the title goes: a route in Tapas, or an address of its own when external. */
  to: string
  external?: boolean
  /** The person it is about, by display name. */
  person?: string
  /** The agent that asked, by template kind, for an approval an agent asked for. */
  agentKind?: string
  /** For a workflow run: the job and run, to read its agent's words and its connectors. */
  job?: string
  run?: string
  /** For approvals: the plan. */
  plan?: string
  /** The short names of the connectors it uses, for an approval of a job's calls. */
  slugs?: string[]
  failed?: boolean
  /** A workflow run that succeeded: only its agent's words replace its line. */
  succeeded?: boolean
  /** The run set its own line (set_result): it is the body, and its agent's words never replace it. */
  hasResult?: boolean
}

const time = (iso: string | undefined): number => {
  const t = iso ? Date.parse(iso) : NaN
  return Number.isNaN(t) ? 0 : t
}

const plural = (n: number, one: string) => `${n} ${one}${n === 1 ? '' : 's'}`

/** What a run that did not succeed says, by its outcome, when the platform gave no reason. */
const OUTCOME_WORDS: Record<string, string> = {
  Failed: 'The run failed.',
  TimedOut: 'The run took too long and was stopped.',
  Lost: 'The run was lost before it finished.',
  Missed: 'The run did not start in time.',
  Skipped: 'Skipped.',
  Cancelled: 'Canceled.',
}

/** One ended run of a job as an update; none for a run still going. Only a run that succeeded shows its agent's words. */
function runUpdate(job: Pick<JobView, 'name' | 'displayName'>, run: RunView, problem?: string): Update[] {
  const at = time(run.finishTime)
  if (!at) return []
  const failed = !!problem || isFailedOutcome(run.outcome)
  const succeeded = !failed && run.outcome === 'Succeeded'
  const files = run.outputs?.length ?? 0
  const body = succeeded
    ? files > 0
      ? `Finished with ${plural(files, 'file')}.`
      : 'Finished.'
    : (problem ?? run.title ?? OUTCOME_WORDS[run.outcome] ?? 'The run ended.')
  // A line the run set for people (set_result) says what it did, ended well or not.
  const result = run.result?.trim() ? visibleText(run.result) : ''
  return [
    {
      key: `run:${job.name}:${run.id}`,
      kind: 'run',
      at,
      title: job.displayName || job.name,
      body: result || body,
      to: `/jobs/${encodeURIComponent(job.name)}/runs/${encodeURIComponent(run.id)}`,
      job: job.name,
      run: run.id,
      failed,
      succeeded,
      hasResult: result !== '',
    },
  ]
}

/** Each job's last run once it ended in the window, failed or not. */
export function runUpdates(jobs: JobView[], now: number): Update[] {
  return jobs.flatMap((j) => (j.lastRun && now - time(j.lastRun.finishTime) <= NEW_FOR_MS ? runUpdate(j, j.lastRun, j.problem?.title) : []))
}

/** Every finished run the range lists, each once, named as the job list names its job. */
export function historyRunUpdates(ranges: JobRuns[], jobs: JobView[]): Update[] {
  const seen = new Set<string>()
  return ranges.flatMap((r) => {
    const job = jobs.find((j) => j.name === r.job) ?? { name: r.job, displayName: r.job }
    return (r.runs ?? []).flatMap((run) => {
      if (seen.has(`${r.job}:${run.id}`)) return []
      seen.add(`${r.job}:${run.id}`)
      return runUpdate(job, run)
    })
  })
}

/** Apps shared with the person by name, by an editor's grant or with a group, made in the window. Apps open to everyone are Discover's. */
export function sharedUpdates(apps: SharedApp[], now: number, within = NEW_FOR_MS): Update[] {
  return apps
    .filter((a) => a.via !== 'public' && a.via !== 'signed-in')
    .flatMap((a): Update[] => {
      const at = time(a.createdAt)
      if (!at || now - at > within) return []
      const open = a.phase === 'Running' && (a.url.startsWith('/u/') || /^https?:\/\//.test(a.url))
      return [
        {
          key: `shared:${a.owner.id}:${a.name}`,
          kind: 'shared',
          at,
          title: a.displayName || a.name,
          body: a.agentPrompt?.trim() || `${a.owner.displayName} shared this app with you.`,
          to: open ? a.url : a.via === 'editor' ? `/editing/${encodeURIComponent(a.owner.id)}/${encodeURIComponent(a.name)}` : '/apps?show=shared',
          external: open,
          person: a.owner.displayName,
        },
      ]
    })
}

/**
 * Approvals that wait on the person, as one update so they leave room for
 * news: the question itself when there is one, else how many wait, with the
 * newest question under it. The Activity page lists them all.
 */
export function approvalUpdates(plans: Plan[]): Update[] {
  const waiting = plans.filter((p) => p.state === 'pending').sort((a, b) => time(b.createdAt) - time(a.createdAt))
  const p = waiting[0]
  if (!p) return []
  const by = p.requestedBy ?? {}
  const agent = agentOf(p)
  const question = describe(p).questionText
  const asked = askedLine(p)
  const one = waiting.length === 1
  return [
    {
      key: one ? `plan:${p.id}` : 'plans',
      kind: 'approval',
      at: time(p.createdAt),
      title: one ? question : `${waiting.length} approvals wait for you`,
      body: one ? (asked ? `${asked.startsWith('asked ') ? 'A' + asked.slice(1) : `Asked ${asked}`}.` : p.planned.summary) : `The newest: ${question}`,
      to: one ? `/approvals/${encodeURIComponent(p.id)}` : '/activity',
      person: by.person ? askerName(by) : undefined,
      agentKind: by.person ? undefined : agent.kind || undefined,
      plan: p.id,
      slugs: (p.planned.job?.calls ?? []).map((c) => c.connector),
    },
  ]
}

/**
 * Requests from apps that wait on the person, as one update as approvals are:
 * the request itself when there is one, else how many wait, with the newest
 * under it. The Activity page lists them all.
 */
export function requestUpdates(requests: ApprovalRequest[]): Update[] {
  const waiting = requests.filter((r) => r.state === 'pending').sort((a, b) => time(b.createdAt) - time(a.createdAt))
  const r = waiting[0]
  if (!r) return []
  const one = waiting.length === 1
  const app = r.app.displayName || r.app.name
  return [
    {
      key: one ? `request:${r.id}` : 'requests',
      kind: 'approval',
      at: time(r.createdAt),
      title: one ? r.title : `${waiting.length} requests from apps wait for you`,
      body: one ? `Asked through ${app}, ${r.app.ownerName || r.app.owner}'s app.` : `The newest: ${r.title}`,
      to: one ? `/approvals/requests/${encodeURIComponent(r.id)}` : '/activity',
      person: r.requestedBy?.displayName || undefined,
    },
  ]
}

const DECIDED_WORD: Record<string, string> = { applied: 'Approved', rejected: 'Declined', failed: 'Failed' }

/** Who asked, in words: "Asked by Bob Ruiz." or "Asked in Sales agent." */
function askedBy(p: Plan): string {
  const where = agentOf(p).where
  if (!where) return 'You asked for it.'
  return where.startsWith('asked ') ? `A${where.slice(1)}.` : `Asked ${where}.`
}

/** Approvals the person decided, and changes made at once, each when it was decided or made. */
export function decidedUpdates(plans: Plan[]): Update[] {
  return plans
    .filter((p) => p.state !== 'pending' && p.state !== 'applying')
    .map((p) => {
      const by = p.requestedBy ?? {}
      const agent = agentOf(p)
      return {
        key: `decided:${p.id}`,
        kind: 'approval',
        at: time(p.decidedAt ?? p.createdAt),
        title: `${p.planned.atOnce && p.state === 'applied' ? 'Done' : (DECIDED_WORD[p.state] ?? 'Decided')}: ${describe(p).questionText.replace(/\?$/, '')}`,
        body: p.state === 'failed' ? failedText(describe(p), p.error || 'it did not work') : askedBy(p),
        to: `/approvals/${encodeURIComponent(p.id)}`,
        person: by.person ? askerName(by) : undefined,
        agentKind: by.person ? undefined : agent.kind || undefined,
        plan: p.id,
        slugs: (p.planned.job?.calls ?? []).map((c) => c.connector),
        failed: p.state === 'failed',
      }
    })
}

/** The person's apps that failed or are stuck, with what is wrong. */
export function appUpdates(apps: Workspace[]): Update[] {
  return apps.flatMap((w): Update[] => {
    const step = problemStep(w)
    if (!step) return []
    return [
      {
        key: `app:${w.name}`,
        kind: 'app',
        at: time(step.since),
        title: w.displayName || w.name,
        body: [step.title, step.todo].filter(Boolean).join('. '),
        to: `/apps/${encodeURIComponent(w.name)}`,
        failed: w.phase === 'Failed',
      },
    ]
  })
}

/** Every update, newest first. */
export function newest(...lists: Update[][]): Update[] {
  return lists.flat().sort((a, b) => b.at - a.at)
}

/** Markdown as one plain line of text: no marks, links as their words. */
export function plainText(md: string): string {
  return md
    .replace(/```[\s\S]*?```/g, ' ')
    .replace(/!\[[^\]]*\]\([^)]*\)/g, ' ')
    .replace(/\[([^\]]+)\]\([^)]*\)/g, '$1')
    .replace(/^\s{0,3}(#{1,6}\s+|>\s?|[-*+]\s+|\d+[.)]\s+)/gm, '')
    .replace(/(\*\*|__|\*|_|`|~~)/g, '')
    .replace(/\s+/g, ' ')
    .trim()
}

/** What an agent run said last: its final reply's text, as plain words; empty when it said nothing. */
export function agentSaid(messages: RunMessage[]): string {
  for (const m of [...messages].reverse()) {
    if (m.role !== 'assistant') continue
    const text = (m.parts ?? [])
      .filter((p) => p.type === 'text' && typeof p.text === 'string')
      .map((p) => p.text as string)
      .join('\n\n')
    const plain = plainText(text)
    if (plain) return plain
  }
  return ''
}
