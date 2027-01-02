import { Ban, CircleCheck, TriangleAlert } from 'lucide-react'
import type { AppPlan, JobPlan } from '../../api'
import { visibleLines, visibleText } from '../../lib/visibleText'
import { cronText, dateUtc } from '../jobs/format'

/** One call a job may make: the full tool name, its mode, the connector's name when the server gave it, and the shared account it is made with, when it is not the person's own. */
export interface GrantCall {
  tool: string
  mode: string
  connectorName?: string
  account?: string
}

/** One of the job's rules, in Tapas's words, with its template and the call it guards. */
export interface GrantRule {
  title: string
  description: string
  template?: string
  /** The full call name, as on the call list; missing on a plan stored before rules named their tool. */
  tool?: string
}

/** A call Tapas made up to show what the rules decide. */
export interface GrantExample {
  title: string
  tool: string
  arguments: unknown
  expect: string
}

// The one rule template that caps how often a tool is called and checks nothing of what the call sends.
const CAP = 'max-calls-per-run'

const MODES: Record<string, string> = { read: 'Reads', write: 'Writes' }

/** A call's mode as Tapas treats it: anything but "read" may write. */
const modeOf = (c: GrantCall): 'read' | 'write' => (c.mode === 'read' ? 'read' : 'write')

/** "fake__post" as its parts; a name without the separator is all tool. */
function split(full: string): { connector: string; tool: string } {
  const i = full.indexOf('__')
  return i < 0 ? { connector: '', tool: full } : { connector: full.slice(0, i), tool: full.slice(i + 2) }
}

/** A call's connector by name, with its short name, which no other has, beside it when the two differ. */
export function connectorLabel(c: GrantCall): string {
  const slug = split(c.tool).connector
  const name = c.connectorName || slug
  return !slug || name.toLowerCase() === slug.toLowerCase() ? name : `${name} (${slug})`
}

/**
 * The write calls no rule checks the arguments of: only a call cap covers
 * them, so the job may send anything to the tool. Known only where the rules
 * carry their template and tool.
 */
export function uncheckedWrites(calls: GrantCall[], rules: GrantRule[]): Set<string> {
  if (rules.some((r) => !r.template || !r.tool)) return new Set()
  const checking = rules.filter((r) => r.template !== CAP)
  return new Set(calls.filter((c) => modeOf(c) === 'write' && !checking.some((r) => r.tool === c.tool)).map((c) => c.tool))
}

/** "0 6 * * * UTC" in words; the server's own text when it is not five cron fields and a time zone. */
function scheduleText(schedule: string): string {
  const parts = schedule.trim().split(/\s+/)
  if (parts.length !== 6) return schedule
  return `${cronText(parts.slice(0, 5).join(' '))} (${parts[5]})`
}

/** Arguments worth showing: an example with none sends nothing to read. */
function argumentsText(a: unknown): string {
  if (a === null || a === undefined || (typeof a === 'object' && Object.keys(a).length === 0)) return ''
  return visibleText(JSON.stringify(a, null, 1).replace(/\n\s*/g, ' '))
}

function Examples({ title, tone, items }: { title: string; tone: 'ok' | 'err'; items: GrantExample[] }) {
  if (items.length === 0) return null
  const Icon = tone === 'ok' ? CircleCheck : Ban
  return (
    <div className={`jc-cases ${tone}`}>
      <h4>
        <Icon size={14} aria-hidden="true" />
        {title}
      </h4>
      <ul aria-label={`${title} examples`}>
        {items.map((e, i) => {
          const args = argumentsText(e.arguments)
          return (
            <li key={`${e.title}-${i}`}>
              {visibleText(e.title)}
              {args && <code>{args}</code>}
            </li>
          )
        })}
      </ul>
    </div>
  )
}

/**
 * What a job may do with connectors, read-only: each call, each rule in
 * Tapas's words, and the examples Tapas derived from the rules as allowed
 * and denied cases. The approval card and the job page both show it.
 */
export function ConnectorGrant({ calls, rules, examples, forApp = false }: { calls: GrantCall[]; rules: GrantRule[]; examples: GrantExample[]; forApp?: boolean }) {
  const unchecked = uncheckedWrites(calls, rules)
  const allowed = examples.filter((e) => e.expect === 'allowed')
  const denied = examples.filter((e) => e.expect !== 'allowed')
  return (
    <>
      <section className="jc-part">
        <h3>Calls it may make</h3>
        <ul className="jc-calls" aria-label="Calls it may make">
          {calls.map((c) => {
            const t = split(c.tool)
            return (
              <li key={c.tool}>
                <span className="jc-call">
                  <code>{visibleText(t.tool)}</code>
                  <span className="muted">in {visibleText(connectorLabel(c))}</span>
                  {c.account && <span className="muted">with the shared account {visibleText(c.account)}</span>}
                  <span className={`jc-mode ${modeOf(c)}`}>{MODES[c.mode] ?? visibleText(c.mode)}</span>
                </span>
                {unchecked.has(c.tool) && forApp && (
                  <span className="jc-warn">
                    <TriangleAlert size={14} aria-hidden="true" />
                    No rule checks its arguments, so the person using the app approves each call.
                  </span>
                )}
                {unchecked.has(c.tool) && !forApp && (
                  <span className="jc-warn">
                    <TriangleAlert size={14} aria-hidden="true" />
                    Its arguments are not checked. The job may send anything to this tool, up to the call limit.
                  </span>
                )}
              </li>
            )
          })}
        </ul>
      </section>
      <section className="jc-part">
        <h3>Rules enforced on these calls</h3>
        {rules.length === 0 ? (
          <p className="muted">{forApp ? 'No rules. Each write is approved by the person using the app.' : 'No rules. The job only reads.'}</p>
        ) : (
          <ul className="jc-rules" aria-label="Rules enforced on these calls">
            {rules.map((r) => (
              <li key={r.title}>
                <b>{visibleText(r.title)}</b>
                <span>{visibleText(r.description)}</span>
              </li>
            ))}
          </ul>
        )}
      </section>
      {examples.length > 0 && (
        <section className="jc-part">
          <h3>Examples</h3>
          <p className="muted">Example calls, made up to show what the rules decide.</p>
          <div className="jc-examples">
            <Examples title="Allowed" tone="ok" items={allowed} />
            <Examples title="Denied" tone="err" items={denied} />
          </div>
        </section>
      )}
    </>
  )
}

/** A setting's value; what the job runs is code. */
function Value({ field, children }: { field: string; children: string }) {
  return field === 'Command' ? <code>{visibleLines(children)}</code> : <span>{visibleLines(children)}</span>
}

/**
 * A job-connectors plan on its approval card: the schedule, the command, the
 * secrets, when the approval ends, each call and rule with examples, and
 * that the script file's contents are not part of the approval. All words
 * are Tapas's own but `words`, its agent's.
 */
export function JobConnectorsPlan({ job, words }: { job: JobPlan; words?: string }) {
  // All the job is set to, as the server words it; missing on a plan stored before it did.
  const settings = job.settings?.length
    ? job.settings
    : [
        { field: 'Schedule', from: '', to: job.schedule ? scheduleText(job.schedule) : 'Run on demand' },
        { field: 'Command', from: '', to: job.command },
        { field: 'Secrets', from: '', to: job.secrets?.join(', ') || 'None' },
      ]
  const ends = {
    field: 'Approval ends',
    from: job.had && job.had.until !== job.until ? (job.had.until ? dateUtc(job.had.until) : 'Never') : '',
    to: job.until ? dateUtc(job.until) : 'Never. You can remove access at any time.',
  }
  // A schedule with no words is there as it is stored.
  const unshown = (job.unshown ?? []).filter((u) => u !== 'its schedule')
  return (
    <div className="jc">
      {words && <p className="jc-note">{visibleText(words)}</p>}
      <dl className="values" role="group" aria-label="The job">
        {[...settings, ends].map((s) => (
          <div key={s.field}>
            <dt>{visibleText(s.field)}</dt>
            <dd>
              {s.from ? (
                <>
                  <div>
                    <span className="jc-when">Before</span>
                    <Value field={s.field}>{s.from}</Value>
                  </div>
                  <div>
                    <span className="jc-when">After</span>
                    <Value field={s.field}>{s.to}</Value>
                  </div>
                </>
              ) : (
                <Value field={s.field}>{s.to}</Value>
              )}
            </dd>
          </div>
        ))}
      </dl>
      {!job.settings?.length && (
        <p className="jc-note">This page does not show everything the job is set to: the plan was made before that was kept. Ask the agent to propose it again to see it all.</p>
      )}
      {unshown.length > 0 && <p className="jc-note">This page does not show {unshown.join(' and ')}. Ask the agent about it before you approve.</p>}
      <ConnectorGrant calls={job.calls ?? []} rules={job.rules ?? []} examples={job.examples ?? []} />
      <p className="jc-note">
        This approval covers the command, not the contents of the files it runs. If a script changes later, the job keeps these calls.
      </p>
    </div>
  )
}

/**
 * An app-connectors plan on its approval card: when the approval ends, and
 * each call and rule. The calls run as each person using the app, who agrees
 * first; a write no rule checks asks that person every time.
 */
export function AppConnectorsPlan({ app }: { app: AppPlan }) {
  return (
    <div className="jc">
      <dl className="values" role="group" aria-label="The app">
        <div>
          <dt>Approval ends</dt>
          <dd>{app.until ? dateUtc(app.until) : 'When the app, its owner or a listed tool changes.'}</dd>
        </div>
      </dl>
      <ConnectorGrant calls={app.calls ?? []} rules={app.rules ?? []} examples={[]} forApp />
    </div>
  )
}
