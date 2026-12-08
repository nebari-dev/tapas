import { ArrowLeft, Ban, CircleCheck, Hand, Plug } from 'lucide-react'
import { useId, useState, type FormEvent } from 'react'
import { Link, useParams } from 'react-router'
import type { PolicyDecision, PolicyRule, PolicySet } from '../../../api'
import { Banner } from '../../../components/Banner'
import { Button } from '../../../components/Button'
import { Card } from '../../../components/Card'
import { EmptyState } from '../../../components/EmptyState'
import { ConnectorLogo } from '../../../components/KindLogo'
import { PartTitle } from '../../../components/Section'
import { Segmented } from '../../../components/Segmented'
import { Switch } from '../../../components/Switch'
import { problemText } from '../../../lib/http'
import { PolicyFlow, RegoSource } from './PolicyFlow'
import { useConnectorPolicies, useConnectors, useIsAdmin, useTryConnectorPolicy } from './queries'

type Effect = PolicyDecision['effect']

/** What a rule or a decision does to the call, in words. */
export const EFFECT_LABELS: Record<Effect, string> = {
  deny: 'Blocked',
  require_approval: 'Needs approval',
  allow: 'Allowed',
}

const policyPath = (id: string) => `/settings/policies/${encodeURIComponent(id)}`

function EffectTag({ effect }: { effect: Effect }) {
  return <span className={`policy-effect ${effect}`}>{EFFECT_LABELS[effect]}</span>
}

/** Says when no rules have loaded, or when a newer version of them did not. */
function LoadState({ set }: { set: PolicySet }) {
  if (!set.revision) {
    return (
      <div className="section-sm">
        <Banner tone="err" title="No rules have loaded, so every connector call is blocked.">
          {set.failed ? <pre className="policy-error">{set.failed.error}</pre> : 'The gateway found no rule files to load.'}
        </Banner>
      </div>
    )
  }
  if (!set.failed) return null
  return (
    <div className="section-sm">
      <Banner tone="warn" title="A newer version of the rules did not load. The rules below still apply.">
        <pre className="policy-error">{set.failed.error}</pre>
      </Banner>
    </div>
  )
}

/**
 * Settings, Policies (platform admins): the rules the gateway checks every
 * connector call against, read from their ConfigMap, and a way to try a
 * call against them.
 */
export function AdminPolicies() {
  const admin = useIsAdmin()
  const q = useConnectorPolicies(admin)
  if (!admin) return null
  if (q.isError) return <Banner tone="err" title={problemText(q.error)} />
  if (!q.data) return <div className="muted">Loading</div>
  const set = q.data
  const rules = set.rules ?? []
  return (
    <section className="section" aria-label="Policies">
      <div className="section-head tok-head">
        <p className="sub tok-intro">
          Every connector call an agent makes is checked against these rules first. A rule can block the call or hold it for a person to approve. They
          are Rego files in the platform's policy ConfigMap: change them there.
        </p>
      </div>
      <LoadState set={set} />
      {rules.length === 0 ? (
        set.revision && (
          <div className="section-sm">
            <EmptyState title="No rules" body="The loaded files have no deny or require_approval rule, so every call is allowed." />
          </div>
        )
      ) : (
        <div className="section-sm card atable-wrap">
          <table className="atable">
            <caption className="sr-only">Policies</caption>
            <thead>
              <tr>
                <th scope="col">Rule</th>
                <th scope="col">Connector</th>
                <th scope="col">Effect</th>
                <th scope="col">File</th>
              </tr>
            </thead>
            <tbody>
              {rules.map((r) => (
                <tr key={r.id}>
                  <td>
                    <Link to={policyPath(r.id)} className="policy-title">
                      {r.title}
                    </Link>
                    <div className="faint small">{r.description}</div>
                  </td>
                  <td>{r.connectors?.length ? <span className="mono">{r.connectors.join(', ')}</span> : <span className="faint">Any</span>}</td>
                  <td>
                    <EffectTag effect={r.effect} />
                  </td>
                  <td className="mono small">
                    {r.file}:{r.line}
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
      {set.revision && <p className="faint small">Revision {set.revision}</p>}
    </section>
  )
}

/** One rule: its checks as a flow, what it does, and its Rego. */
export function AdminPolicy() {
  const admin = useIsAdmin()
  const { id = '' } = useParams()
  const q = useConnectorPolicies(admin)
  const conns = useConnectors(admin).data ?? []
  const [tried, setTried] = useState<PolicyDecision>()
  const [runs, setRuns] = useState(0)
  // Another rule's page starts with nothing tried.
  const [seenId, setSeenId] = useState(id)
  if (seenId !== id) {
    setSeenId(id)
    setTried(undefined)
  }
  if (!admin) return null
  if (q.isError) return <Banner tone="err" title={problemText(q.error)} />
  if (!q.data) return <div className="muted">Loading</div>
  const rule = q.data.rules?.find((r) => r.id === id)
  const back = (
    <Link to="/settings/policies" className="policy-back">
      <ArrowLeft size={14} aria-hidden="true" /> All policies
    </Link>
  )
  if (!rule) {
    return (
      <section className="section" aria-label="Policy">
        {back}
        <Banner tone="warn" title="This rule is not in the loaded rules any more.">
          Its file may have changed. Find it again in the list.
        </Banner>
      </section>
    )
  }
  const connectors = rule.connectors ?? []
  const known = (slug: string) => conns.find((c) => c.slug === slug)
  const logo = connectors.length === 1 ? known(connectors[0])?.catalogId : undefined
  const file = q.data.files?.find((f) => f.name === rule.file)
  return (
    <section className="section policy" aria-labelledby="policy-title">
      {back}
      <div className="policy-head">
        <span className="policy-mark" aria-hidden="true">
          {logo ? <ConnectorLogo catalogId={logo} /> : <Plug size={20} />}
        </span>
        <div className="policy-head-text">
          <div className="policy-head-row">
            <h2 id="policy-title">{rule.title}</h2>
            <EffectTag effect={rule.effect} />
          </div>
          <p className="sub">{rule.description}</p>
          <p className="mono faint small policy-where">
            {rule.file}:{rule.line} · {rule.package}
          </p>
        </div>
      </div>
      <Card className="pad section-sm">
        <h3 className="card-h">How it decides</h3>
        <PolicyFlow rule={rule} connectorName={(slug) => known(slug)?.name ?? slug} trace={tried?.trace ?? undefined} run={runs} />
        <TryCall key={rule.id} rule={rule} rules={q.data.rules ?? []} onResult={(d) => (setTried(d), setRuns((n) => n + 1))} result={tried} />
      </Card>
      <Card className="pad section-sm">
        <h3 className="card-h">Rego</h3>
        <RegoSource source={file?.source ?? rule.source} label={`Rego of ${rule.title}`} />
      </Card>
    </section>
  )
}

const MODES = [
  { value: 'read', label: 'Read' },
  { value: 'write', label: 'Write' },
] as const

type Mode = (typeof MODES)[number]['value']

const TRIGGERS = [
  { value: 'schedule', label: 'Its schedule' },
  { value: 'manual', label: 'By hand' },
] as const

type Trigger = (typeof TRIGGERS)[number]['value']

/** The non-empty words of a list separated by commas. */
const words = (list: string) =>
  list
    .split(',')
    .map((w) => w.trim())
    .filter(Boolean)

/**
 * Try a call against the loaded rules: how each check of this rule went,
 * which the flow above traces, and what the rules decide overall. Nothing
 * reaches the connector. It starts with the rule's own connector and tool.
 */
function TryCall({ rule, rules, onResult, result }: { rule: PolicyRule; rules: PolicyRule[]; onResult: (d: PolicyDecision) => void; result?: PolicyDecision }) {
  const admin = useIsAdmin()
  const connectors = useConnectors(admin).data ?? []
  const tryIt = useTryConnectorPolicy()
  const ids = { connector: useId(), connectors: useId(), tool: useId(), tools: useId(), mode: useId(), groups: useId(), job: useId(), trigger: useId(), grant: useId() }
  const [connector, setConnector] = useState(rule.connectors?.[0] ?? '')
  const [tool, setTool] = useState(rule.tools?.[0] ?? '')
  const [mode, setMode] = useState<Mode>('write')
  const [groups, setGroups] = useState('')
  const [approved, setApproved] = useState(false)
  // A scheduled job's call: a read nobody approves, with the job's grant.
  const [asJob, setAsJob] = useState(false)
  const [job, setJob] = useState('')
  const [trigger, setTrigger] = useState<Trigger>('schedule')
  const [grant, setGrant] = useState('')
  const known = connectors.find((c) => c.slug === connector)
  // Tools the connector listed, and those the rules name for it.
  const tools = [...new Set([...(known?.tools ?? []).map((t) => t.name), ...rules.filter((r) => r.connectors?.includes(connector)).flatMap((r) => r.tools ?? [])])].sort()
  const slugs = [...new Set([...connectors.map((c) => c.slug), ...rules.flatMap((r) => r.connectors ?? [])])].sort()

  const pickTool = (t: string) => {
    setTool(t)
    const m = known?.toolModes?.[t]
    if (m === 'read' || m === 'write') setMode(m)
  }
  const submit = (e: FormEvent) => {
    e.preventDefault()
    if (!connector.trim() || !tool.trim()) return
    if (asJob && !job.trim()) return
    const call = { connector: connector.trim(), tool: tool.trim(), groups: words(groups), rule: rule.id }
    if (!asJob) {
      tryIt.mutate({ ...call, mode, approved }, { onSuccess: onResult })
      return
    }
    const tools = words(grant)
    tryIt.mutate(
      { ...call, mode: 'read', approved: false, job: { name: job.trim(), trigger, ...(tools.length > 0 && { grant: [{ connector: call.connector, tools }] }) } },
      { onSuccess: onResult },
    )
  }

  return (
    <div className="policy-try-box">
      <form onSubmit={submit} noValidate aria-describedby={`${ids.connector}-hint`}>
        <PartTitle part="review" as="h4" className="card-h">
          Try a call
        </PartTitle>
        <p className="sub small" id={`${ids.connector}-hint`}>
          Trace a call through this rule and see what the loaded rules decide. Nothing is sent to the connector.
        </p>
        <div className="policy-try">
          <div className="field">
            <label htmlFor={ids.connector}>Connector</label>
            <input
              id={ids.connector}
              className="input mono"
              list={ids.connectors}
              value={connector}
              placeholder="gmail"
              autoComplete="off"
              spellCheck={false}
              onChange={(e) => setConnector(e.target.value)}
            />
            <datalist id={ids.connectors}>
              {slugs.map((s) => (
                <option key={s} value={s} />
              ))}
            </datalist>
          </div>
          <div className="field">
            <label htmlFor={ids.tool}>Tool</label>
            <input
              id={ids.tool}
              className="input mono"
              list={ids.tools}
              value={tool}
              placeholder="send_email"
              autoComplete="off"
              spellCheck={false}
              onChange={(e) => pickTool(e.target.value)}
            />
            <datalist id={ids.tools}>
              {tools.map((t) => (
                <option key={t} value={t} />
              ))}
            </datalist>
          </div>
          {!asJob && (
            <div className="field" role="group" aria-labelledby={ids.mode}>
              <span id={ids.mode} className="field-label">
                Mode
              </span>
              <Segmented label="Tool mode" value={mode} options={[...MODES]} onChange={setMode} />
            </div>
          )}
          <div className="field">
            <label htmlFor={ids.groups}>Groups</label>
            <input
              id={ids.groups}
              className="input"
              value={groups}
              placeholder="recruiting, sales"
              autoComplete="off"
              spellCheck={false}
              aria-describedby={`${ids.groups}-hint`}
              onChange={(e) => setGroups(e.target.value)}
            />
            <span className="hint" id={`${ids.groups}-hint`}>
              The groups of the person the call is for, separated by commas.
            </span>
          </div>
        </div>
        <div className="field">
          <Switch label="As a scheduled job: a read that nobody can approve while the job runs" checked={asJob} onChange={setAsJob} />
        </div>
        {asJob ? (
          <div className="policy-try">
            <div className="field">
              <label htmlFor={ids.job}>Job</label>
              <input id={ids.job} className="input mono" value={job} placeholder="nightly-sync" autoComplete="off" spellCheck={false} onChange={(e) => setJob(e.target.value)} />
            </div>
            <div className="field" role="group" aria-labelledby={ids.trigger}>
              <span id={ids.trigger} className="field-label">
                Started by
              </span>
              <Segmented label="What started the run" value={trigger} options={[...TRIGGERS]} onChange={setTrigger} />
            </div>
            <div className="field">
              <label htmlFor={ids.grant}>Granted tools</label>
              <input
                id={ids.grant}
                className="input mono"
                value={grant}
                placeholder={tool || 'search_issues'}
                autoComplete="off"
                spellCheck={false}
                aria-describedby={`${ids.grant}-hint`}
                onChange={(e) => setGrant(e.target.value)}
              />
              <span className="hint" id={`${ids.grant}-hint`}>
                The tools of this connector the job's owner granted it, separated by commas. Empty: the tool above alone.
              </span>
            </div>
          </div>
        ) : (
          <div className="field">
            <Switch label="Already approved: check it as a plan a person approved, about to run" checked={approved} onChange={setApproved} />
          </div>
        )}
        <div className="row tok-form-act">
          <Button type="submit" variant="primary" disabled={!connector.trim() || !tool.trim() || (asJob && !job.trim()) || tryIt.isPending}>
            Trace the call
          </Button>
        </div>
      </form>
      {tryIt.isError && <Banner tone="err" title={problemText(tryIt.error)} />}
      {result && <TryResult d={result} />}
    </div>
  )
}

function TryResult({ d }: { d: PolicyDecision }) {
  const rules = d.rules ?? []
  const thisRule = d.trace ? (d.trace.held ? 'This rule applies to the call.' : 'This rule does not apply to the call.') : ''
  const Icon = d.effect === 'allow' ? CircleCheck : d.effect === 'deny' ? Ban : Hand
  return (
    <div className={`policy-result ${d.effect}`} role="status" aria-label="What the rules decide">
      <Icon size={18} aria-hidden="true" className="policy-step-ico" />
      <div>
        {thisRule && <div className="policy-step-t">{thisRule}</div>}
        <div className={thisRule ? 'small' : 'policy-step-t'}>
          {thisRule ? 'Overall, with every loaded rule: ' : ''}
          <b>{EFFECT_LABELS[d.effect]}</b>
        </div>
        {d.effect === 'allow' && <div className="small">No rule applies, so the call goes ahead.</div>}
        {d.reason && d.effect !== 'allow' && <div className="small">{d.reason}</div>}
        {rules.length > 0 && (
          <ul className="policy-result-rules small">
            {rules.map((r, i) => (
              <li key={`${r.id}-${i}`}>{r.id ? <Link to={policyPath(r.id)}>{r.title}</Link> : r.title}</li>
            ))}
          </ul>
        )}
      </div>
    </div>
  )
}
