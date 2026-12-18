import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { RefreshCw } from 'lucide-react'
import { useId, useState, type ReactNode } from 'react'
import { useNavigate } from 'react-router'
import type { JobDetail } from '../../api'
import { Button } from '../../components/Button'
import { Card } from '../../components/Card'
import { Select } from '../../components/Select'
import { ApiError, problemText } from '../../lib/http'
import { visibleText } from '../../lib/visibleText'
import { ConnectorGrant } from '../approvals/JobConnectorsPlan'
import { workflowsApi, type InstalledFrom as From, type WorkflowDetail } from './api'
import { BundleFiles } from './BundleFiles'
import { useWorkflow, useWorkflowVersion } from './queries'

/** A part of the card with a heading that names it as a region. */
function Part({ title, children }: { title: string; children: ReactNode }) {
  const id = useId()
  return (
    <section className="stack" role="region" aria-labelledby={id}>
      <h3 className="label" id={id}>
        {title}
      </h3>
      {children}
    </section>
  )
}

/**
 * What moving the copy from its version to another changes: the files
 * (those added or changed readable as they are in the target version), the
 * connector calls the installer has not approved yet, and inputs it adds.
 */
function WhatChanges({ id, from, to }: { id: string; from: number; to: number }) {
  const changes = useQuery({ queryKey: ['workflows', id, 'versions', to, 'changes', from], queryFn: () => workflowsApi.changes(id, to, from) })
  const target = useWorkflowVersion(id, to)
  const c = changes.data
  if (changes.isError) return <span className="errmsg">{problemText(changes.error)}</span>
  if (!c) return <span className="muted">Reading what changed</span>
  const readable = new Set(c.files.filter((f) => f.change !== 'removed').map((f) => f.path))
  const calls = c.accessAdded.calls
  return (
    <div className="stack">
      {c.files.length === 0 ? (
        <p className="tight muted">No file changes.</p>
      ) : (
        <ul className="plain small" aria-label="Files that change">
          {c.files.map((f) => (
            <li key={f.path}>
              <span className={`muted change-${f.change}`}>{f.change}</span> <code>{visibleText(f.path)}</code>
            </li>
          ))}
        </ul>
      )}
      {target.data && readable.size > 0 && <BundleFiles files={target.data.files.filter((f) => readable.has(f.path))} label={`Version ${to}'s new and changed files`} />}
      <Part title="New connector calls">
        {calls.length === 0 ? (
          <p className="tight muted">No new connector calls.</p>
        ) : (
          <>
            <div className="jc">
              <ConnectorGrant calls={calls} rules={c.accessAdded.rules} examples={[]} />
            </div>
            <p className="tight muted">After the move you approve them again, in a new plan. Until then its connector calls fail.</p>
          </>
        )}
      </Part>
      {c.inputsAdded.length > 0 && (
        <ul className="plain small" aria-label="New inputs">
          {c.inputsAdded.map((i) => (
            <li key={i.name}>
              New input <b>{i.label || i.name}</b>
              {i.description && <span className="muted">: {i.description}</span>}
            </li>
          ))}
        </ul>
      )}
    </div>
  )
}

function Picker({ job, from, workflow }: { job: JobDetail; from: From; workflow: WorkflowDetail }) {
  const [picked, setPicked] = useState<number | null>(null)
  const selectId = useId()
  const qc = useQueryClient()
  const navigate = useNavigate()
  const move = useMutation({
    mutationFn: (version: number) => workflowsApi.move(job.name, version),
    onSuccess: ({ job: saved, plan }) => {
      qc.setQueryData(['jobs', job.name], saved)
      setPicked(null)
      if (plan) navigate(`/plans/${encodeURIComponent(plan.id)}`)
    },
  })
  const choice = picked ?? from.version
  return (
    <>
      <div className="row wrap">
        <label htmlFor={selectId}>Version</label>
        <Select id={selectId} value={String(choice)} onValueChange={(v) => setPicked(Number(v))}>
          {workflow.versions.map((v) => (
            <option key={v.version} value={String(v.version)}>
              {v.notes ? `Version ${v.version}: ${v.notes}` : `Version ${v.version}`}
            </option>
          ))}
        </Select>
      </div>
      {choice !== from.version && (
        <>
          <WhatChanges id={workflow.id} from={from.version} to={choice} />
          <p className="tight muted small">
            Your schedule and inputs stay. The next run uses the new version; the files of version {from.version} stay in your home folder.
          </p>
          <div className="row wrap">
            <Button icon={RefreshCw} disabled={move.isPending} onClick={() => move.mutate(choice)}>
              {`Move to version ${choice}`}
            </Button>
          </div>
        </>
      )}
      {move.isError && <span className="errmsg block">{problemText(move.error)}</span>}
    </>
  )
}

/** On an installed copy's page: where it came from, and a move to another version, newer or older. */
export function InstalledFrom({ job }: { job: JobDetail }) {
  const from = (job as JobDetail & { installed?: From }).installed
  const workflow = useWorkflow(from?.workflow ?? '')
  const titleId = useId()
  if (!from) return null
  const w = workflow.data
  return (
    <Card className="pad stack" role="region" aria-labelledby={titleId}>
      <h2 className="label" id={titleId}>
        Installed workflow
      </h2>
      {workflow.isError &&
        (workflow.error instanceof ApiError && workflow.error.status === 404 ? (
          <p className="tight">Its publisher withdrew this workflow. Your copy keeps running version {from.version}.</p>
        ) : (
          <span className="errmsg">{problemText(workflow.error)}</span>
        ))}
      {w && (
        <>
          <p className="tight">
            {w.displayName}, version {from.version}, published by {w.publisher}. It runs as you, and changes only when you move it to another version.
          </p>
          {w.latest > from.version && <p className="tight">Version {w.latest} is out.</p>}
          <Picker key={`${job.name}-${from.version}`} job={job} from={from} workflow={w} />
        </>
      )}
    </Card>
  )
}
