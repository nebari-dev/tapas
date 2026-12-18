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
import { grantOf, list, workflowsApi, type InstalledFrom as From, type MoveBody, type WorkflowDetail } from './api'
import { BundleFiles } from './BundleFiles'
import { InputFields, missingAny, startingInputs } from './InputFields'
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
 * A move from the copy's version to another: what changes (each file, those
 * added or changed readable as they are in the target version), the connector
 * calls the installer has not approved yet, fields for the inputs it adds, and
 * the move itself, offered only once all of that has loaded. The move names
 * the target by the digest the catalogue listed for it.
 */
function MoveTo({ job, workflow, from, to }: { job: JobDetail; workflow: WorkflowDetail; from: number; to: number }) {
  const id = workflow.id
  const changes = useQuery({ queryKey: ['workflows', id, 'versions', to, 'changes', from], queryFn: () => workflowsApi.changes(id, to, from) })
  const target = useWorkflowVersion(id, to)
  const [values, setValues] = useState<Record<string, string> | null>(null)
  const [checked, setChecked] = useState(false)
  const qc = useQueryClient()
  const navigate = useNavigate()
  const move = useMutation({
    mutationFn: (body: MoveBody) => workflowsApi.move(job.name, body),
    onSuccess: ({ job: saved, plan }) => {
      qc.setQueryData(['jobs', job.name], saved)
      if (plan) navigate(`/plans/${encodeURIComponent(plan.id)}`)
    },
  })
  const c = changes.data
  const err = changes.error ?? target.error
  if (err) return <span className="errmsg">{problemText(err)}</span>
  if (!c || !target.data) return <span className="muted">Reading what changed</span>
  const digest = target.data.digest
  const added = list(c.inputsAdded)
  const files = list(c.files)
  const inputs = values ?? startingInputs(added)
  const readable = new Set(files.filter((f) => f.change !== 'removed').map((f) => f.path))
  const grant = grantOf(c.accessAdded)
  const submit = () => {
    setChecked(true)
    if (missingAny(added, inputs)) return
    move.mutate({ version: to, digest, ...(added.length > 0 ? { inputs } : {}) })
  }
  return (
    <div className="stack">
      {files.length === 0 ? (
        <p className="tight muted">No file changes.</p>
      ) : (
        <ul className="plain small" aria-label="Files that change">
          {files.map((f, n) => (
            <li key={`${n}-${f.path}`}>
              <span className={`muted change-${f.change === 'added' || f.change === 'removed' ? f.change : 'changed'}`}>{visibleText(f.change)}</span> <code>{visibleText(f.path)}</code>
            </li>
          ))}
        </ul>
      )}
      {readable.size > 0 && <BundleFiles files={list(target.data.files).filter((f) => readable.has(f.path))} label={`Version ${to}'s new and changed files`} />}
      <Part title="New connector calls">
        {grant.calls.length === 0 && grant.rules.length === 0 ? (
          <p className="tight muted">No new connector calls.</p>
        ) : (
          <>
            <div className="jc">
              <ConnectorGrant calls={grant.calls} rules={grant.rules} examples={[]} />
            </div>
            <p className="tight muted">After the move you approve them again, in a new plan. Until then its connector calls fail.</p>
          </>
        )}
      </Part>
      {added.length > 0 && (
        <Part title="New inputs">
          <InputFields inputs={added} values={inputs} onChange={setValues} checked={checked} />
        </Part>
      )}
      <p className="tight muted small">
        Your schedule and inputs stay. The next run uses version {to}; the files of version {from} stay in your home folder.
      </p>
      <div className="row wrap">
        <Button icon={RefreshCw} disabled={move.isPending} onClick={submit}>
          {`Move to version ${to}`}
        </Button>
      </div>
      {move.isError && <span className="errmsg block">{problemText(move.error)}</span>}
    </div>
  )
}

function Picker({ job, from, workflow }: { job: JobDetail; from: From; workflow: WorkflowDetail }) {
  const [picked, setPicked] = useState<number | null>(null)
  const selectId = useId()
  const choice = picked ?? from.version
  return (
    <>
      <div className="row wrap">
        <label htmlFor={selectId}>Version</label>
        <Select id={selectId} value={String(choice)} onValueChange={(v) => setPicked(Number(v))}>
          {list(workflow.versions).map((v) => (
            <option key={v.version} value={String(v.version)}>
              {visibleText(v.changes ? `Version ${v.version}: ${v.changes}` : `Version ${v.version}`)}
            </option>
          ))}
        </Select>
      </div>
      {choice !== from.version && <MoveTo key={choice} job={job} workflow={workflow} from={from.version} to={choice} />}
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
            {visibleText(w.name)}, version {from.version}, published by {visibleText(w.publisher)}. It runs as you, and changes only when you move it to another version.
          </p>
          {w.latest > from.version && <p className="tight">Version {w.latest} is out.</p>}
          <Picker key={`${job.name}-${from.version}`} job={job} from={from} workflow={w} />
        </>
      )}
    </Card>
  )
}
