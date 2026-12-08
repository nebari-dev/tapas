import { useId, useState } from 'react'
import { Link } from 'react-router'
import type { ConnectorGrant, GrantedConnector, JobDetail, MyConnector, RunView } from '../../api'
import { Banner } from '../../components/Banner'
import { Button } from '../../components/Button'
import { Card } from '../../components/Card'
import { Pill, type Status } from '../../components/Pill'
import { problemText } from '../../lib/http'
import { useMyConnectors } from '../../lib/queries'
import { useSetJobConnectors } from './queries'

/** Where a person connects their accounts again. */
export const CONNECTIONS_PATH = '/settings/connections'

const STATUS: Record<GrantedConnector['status'], { pill: Status; label: string }> = {
  active: { pill: 'running', label: 'Connected' },
  needs_reauth: { pill: 'failed', label: 'Needs reconnecting' },
  not_connected: { pill: 'failed', label: 'Not connected' },
}

export function ReconnectLink({ className }: { className?: string }) {
  return (
    <Link className={className} to={CONNECTIONS_PATH}>
      Reconnect
    </Link>
  )
}

/** A warning for each granted connector whose runs would fail: its owner is not connected to it. */
export function ConnectorWarnings({ job }: { job: JobDetail }) {
  return (job.connectors ?? [])
    .filter((c) => c.status !== 'active')
    .map((c) => (
      <Banner
        key={c.connector}
        tone="warn"
        title={c.status === 'not_connected' ? `${c.name} is not connected` : `${c.name} needs reconnecting`}
        actions={<ReconnectLink className="btn sm" />}
      >
        Runs that call it fail until you connect your account again.
      </Banner>
    ))
}

/** The connector tools a run called, with how often and how the calls ended. */
export function RunConnectorCalls({ job, run }: { job: JobDetail; run: RunView }) {
  const calls = run.connectorCalls ?? []
  if (calls.length === 0) return null
  const nameOf = (slug: string) => job.connectors?.find((c) => c.connector === slug)?.name ?? slug
  return (
    <ul className="run-calls" aria-label="Connector calls">
      {calls.map((c) => (
        <li key={`${c.connector}/${c.tool}/${c.outcome}`} className={c.outcome === 'not_connected' ? 'small errmsg' : 'small muted'}>
          {nameOf(c.connector)} <span className="mono">{c.tool}</span>: {c.calls} {c.calls === 1 ? 'call' : 'calls'}
          {c.outcome !== 'ok' && `, ${c.outcome.replace(/_/g, ' ')}`}
        </li>
      ))}
    </ul>
  )
}

/** The tools of a connector the grant may hold: those the admin set to read, without the connector's prefix. */
const readTools = (c: MyConnector) => (c.tools ?? []).filter((t) => t.mode === 'read').map((t) => t.name.replace(`${c.slug}__`, ''))

/** Picked tools by connector, from a grant. */
type Picks = Record<string, string[]>

const picksOf = (granted: GrantedConnector[]): Picks => Object.fromEntries(granted.map((g) => [g.connector, g.tools ?? []]))

function GrantEditor({ granted, picks, onChange }: { granted: GrantedConnector[]; picks: Picks; onChange: (p: Picks) => void }) {
  const mine = useMyConnectors()
  if (mine.isError) return <span className="errmsg">{problemText(mine.error)}</span>
  if (!mine.data) return <span className="muted">Loading</span>
  // Only a connected connector can be picked; one granted already stays, so it can be taken away.
  const offered = mine.data.filter((c) => (c.connected || granted.some((g) => g.connector === c.slug)) && readTools(c).length > 0)
  if (offered.length === 0) return <p className="tight muted small">Connect an account at Settings, Connections to let the job's runs use it.</p>
  const toggle = (slug: string, tool: string) => {
    const now = picks[slug] ?? []
    onChange({ ...picks, [slug]: now.includes(tool) ? now.filter((t) => t !== tool) : [...now, tool] })
  }
  return (
    <>
      {offered.map((c) => (
        <fieldset key={c.slug} className="grant-tools">
          <legend>{c.name}</legend>
          {readTools(c).map((t) => (
            <label key={t} className="small">
              <input type="checkbox" checked={(picks[c.slug] ?? []).includes(t)} onChange={() => toggle(c.slug, t)} />
              <span className="mono">{t}</span>
            </label>
          ))}
        </fieldset>
      ))}
      <p className="tight muted small">Only tools your admin set to read are offered. The next run gets the change.</p>
    </>
  )
}

/** The grant as the API takes it: each connector with a tool picked, its tools sorted. */
const grantBody = (picks: Picks): ConnectorGrant[] =>
  Object.entries(picks)
    .filter(([, tools]) => tools.length > 0)
    .sort(([a], [b]) => a.localeCompare(b))
    .map(([connector, tools]) => ({ connector, tools: [...tools].sort() }))

/** The connectors a job's runs may call as its owner, with each one's connection, and behind Change the grant editor. */
export function JobConnectors({ job }: { job: JobDetail }) {
  const save = useSetJobConnectors(job.name)
  const [picks, setPicks] = useState<Picks | null>(null)
  const titleId = useId()
  const granted = job.connectors ?? []
  const changed = picks !== null && JSON.stringify(grantBody(picks)) !== JSON.stringify(grantBody(picksOf(granted)))
  return (
    <Card className="pad">
      <section aria-labelledby={titleId}>
        <div className="label" id={titleId}>
          Connectors
        </div>
        {granted.length === 0 ? (
          <p className="tight muted">None</p>
        ) : (
          <ul className="env-rows">
            {granted.map((c) => (
              <li key={c.connector} aria-label={c.name}>
                <span>
                  <span className="block">{c.name}</span>
                  <span className="block mono small muted">{(c.tools ?? []).join(', ')}</span>
                </span>
                <Pill status={STATUS[c.status].pill} label={STATUS[c.status].label} />
              </li>
            ))}
          </ul>
        )}
        <div className="grant-change">
          {picks === null ? (
            <Button size="sm" onClick={() => setPicks(picksOf(granted))}>
              Change connectors
            </Button>
          ) : (
            <div className="stack">
              <GrantEditor granted={granted} picks={picks} onChange={setPicks} />
              {save.isError && <span className="errmsg">{problemText(save.error)}</span>}
              <div className="row">
                <Button size="sm" variant="primary" disabled={save.isPending || !changed} onClick={() => save.mutate(grantBody(picks), { onSuccess: () => setPicks(null) })}>
                  Save connectors
                </Button>
                <Button
                  size="sm"
                  onClick={() => {
                    save.reset()
                    setPicks(null)
                  }}
                >
                  Cancel
                </Button>
              </div>
            </div>
          )}
        </div>
      </section>
    </Card>
  )
}
