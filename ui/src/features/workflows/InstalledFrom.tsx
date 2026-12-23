import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { RefreshCw } from 'lucide-react'
import { useId, useState, type ReactNode } from 'react'
import type { InstalledView, JobDetail } from '../../api'
import { Button } from '../../components/Button'
import { Card } from '../../components/Card'
import { Select } from '../../components/Select'
import { ApiError, problemText } from '../../lib/http'
import { visibleText } from '../../lib/visibleText'
import { ConnectorGrant } from '../approvals/JobConnectorsPlan'
import { grantOf, list, workflowsApi, type WorkflowDetail, type WorkflowInput } from './api'
import { BundleFiles } from './BundleFiles'
import { labelOf } from './InputFields'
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
 * calls it adds, the value each input it adds starts with, and the move
 * itself, offered only once all of that has loaded.
 */
function MoveTo({ job, workflow, from, to }: { job: JobDetail; workflow: WorkflowDetail; from: number; to: number }) {
  const id = workflow.id
  const changes = useQuery({ queryKey: ['workflows', id, 'versions', to, 'changes', from], queryFn: () => workflowsApi.changes(id, to, from) })
  const target = useWorkflowVersion(id, to)
  const qc = useQueryClient()
  const move = useMutation({
    mutationFn: () => workflowsApi.move(job.name, to),
    onSuccess: (saved) => qc.setQueryData(['jobs', job.name], saved),
  })
  const c = changes.data
  const err = changes.error ?? target.error
  if (err) return <span className="errmsg">{problemText(err)}</span>
  if (!c || !target.data) return <span className="muted">Reading what changed</span>
  const added = list(c.inputsAdded)
  const files = list(c.files)
  const readable = new Set(files.filter((f) => f.change !== 'removed').map((f) => f.path))
  const grant = grantOf(c.accessAdded)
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
              <ConnectorGrant calls={grant.calls} rules={grant.rules} examples={grant.examples} />
            </div>
            <p className="tight muted">Your copy makes none of these calls until a plan for them is approved.</p>
          </>
        )}
      </Part>
      {c.accessAdded.askPeople && (
        <Part title="New: it asks other people">
          <p className="tight">Version {to} asks people on this platform questions in your name. Moving to it agrees to that.</p>
        </Part>
      )}
      {c.modelAdded && (
        <Part title="New: it uses your model">
          <p className="tight">Version {to}'s runs use your AI model, and what they use counts towards your AI spending. Moving to it agrees to that.</p>
        </Part>
      )}
      {added.length > 0 && (
        <Part title="New inputs">
          <ul className="plain small">
            {added.map((i, n) => (
              <li key={`${n}-${i.name}`}>{startsAs(i)}</li>
            ))}
          </ul>
        </Part>
      )}
      <p className="tight muted small">
        Your schedule and inputs stay. The next run uses version {to}; the files of version {from} stay in your home folder.
      </p>
      <p className="tight">Moving removes your copy's secrets and the connector calls approved for it: give the new code its credentials again.</p>
      <div className="row wrap">
        <Button icon={RefreshCw} disabled={move.isPending} onClick={() => move.mutate()}>
          {`Move to version ${to}`}
        </Button>
      </div>
      {move.isError && <span className="errmsg block">{problemText(move.error)}</span>}
    </div>
  )
}

/** An input a version adds, with the value the copy starts with: the publisher's default, as the move keeps no value for it. */
function startsAs(i: WorkflowInput): string {
  const name = visibleText(labelOf(i))
  return i.default ? `${name} starts as ${visibleText(i.default)}` : `${name} starts empty`
}

function Picker({ job, from, workflow }: { job: JobDetail; from: InstalledView; workflow: WorkflowDetail }) {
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
  const from = job.installed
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
