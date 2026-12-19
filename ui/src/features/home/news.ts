// Home's "New updates": what changed for the person lately, newest first.
// Each update comes from data the gateway already serves: a workflow run that
// finished, an app someone shared with them, an approval that waits on them,
// or an app that stopped working. The words are the platform's or the
// agent's own; nothing here writes a summary.
import type { JobView, Plan, RunMessage, SharedApp, Workspace } from '../../api'
import { problemStep } from '../apps/status'
import { agentOf, askedLine, askerName, describe } from '../approvals/copy'

/** How far back a finished run or a newly shared app still counts as new. */
export const NEW_FOR_MS = 7 * 24 * 3600 * 1000

export type UpdateKind = 'run' | 'shared' | 'approval' | 'app'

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
  /** For approvals: the newest plan, whose connectors show. */
  plan?: string
  failed?: boolean
}

const time = (iso: string | undefined): number => {
  const t = iso ? Date.parse(iso) : NaN
  return Number.isNaN(t) ? 0 : t
}

const plural = (n: number, one: string) => `${n} ${one}${n === 1 ? '' : 's'}`

/** Each job's last run once it ended in the window, failed or not. */
export function runUpdates(jobs: JobView[], now: number): Update[] {
  return jobs.flatMap((j): Update[] => {
    const run = j.lastRun
    const at = time(run?.finishTime)
    if (!run || !at || now - at > NEW_FOR_MS) return []
    const failed = !!j.problem
    const files = run.outputs?.length ?? 0
    return [
      {
        key: `run:${j.name}:${run.id}`,
        kind: 'run',
        at,
        title: j.displayName || j.name,
        body: failed ? (j.problem?.title ?? 'The last run failed.') : files > 0 ? `Finished with ${plural(files, 'file')}.` : 'Finished.',
        to: `/jobs/${encodeURIComponent(j.name)}/runs/${encodeURIComponent(run.id)}`,
        job: j.name,
        run: run.id,
        failed,
      },
    ]
  })
}

/** Apps shared with the person by name, by an editor's grant or with a group, made in the window. Apps open to everyone are Discover's. */
export function sharedUpdates(apps: SharedApp[], now: number): Update[] {
  return apps
    .filter((a) => a.via !== 'public' && a.via !== 'signed-in')
    .flatMap((a): Update[] => {
      const at = time(a.createdAt)
      if (!at || now - at > NEW_FOR_MS) return []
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
 * newest question under it. The Approvals page lists them all.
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
      to: one ? `/approvals/${encodeURIComponent(p.id)}` : '/approvals',
      person: by.person ? askerName(by) : undefined,
      agentKind: by.person ? undefined : agent.kind || undefined,
      plan: p.id,
    },
  ]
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
