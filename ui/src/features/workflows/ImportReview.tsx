import { keepPreviousData, useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Import } from 'lucide-react'
import { useState } from 'react'
import { Link, useNavigate, useSearchParams } from 'react-router'
import { Banner } from '../../components/Banner'
import { Button } from '../../components/Button'
import { problemText } from '../../lib/http'
import { visibleText } from '../../lib/visibleText'
import { ConnectorGrant } from '../approvals/JobConnectorsPlan'
import { grantOf, importFrom, list, workflowsApi, type ImportFrom, type ImportPreview } from './api'
import { BundleFiles } from './BundleFiles'
import { MissingAccounts, Part, Unreadable } from './InstallWorkflow'
import { workflowKeys } from './queries'

/** Where the preview says the folder or bundle is, pinned: "https://... (folder)" and its commit or digest. */
function SourceLine({ p }: { p: ImportPreview }) {
  const s = p.source
  return (
    <p className="muted small">
      From <code>{visibleText(s.url)}</code>
      {s.path && (
        <>
          , folder <code>{visibleText(s.path)}</code>
        </>
      )}
      . Pinned to {s.kind === 'git' ? 'commit' : 'digest'} <code>{visibleText(s.revision ?? '')}</code>.
    </p>
  )
}

/** The pixi task a run starts, picked among pixi.toml's when the folder has no workflow.yaml. */
function TaskPick({ p, task, onPick }: { p: ImportPreview; task: string; onPick: (t: string) => void }) {
  const tasks = list(p.tasks)
  return (
    <Part title="What a run starts">
      <p className="tight muted">
        {p.taskNeeded
          ? 'The folder has no workflow.yaml and pixi.toml has several tasks. Pick the one a run starts.'
          : 'The folder has no workflow.yaml, so the version gets one that runs this task, on demand or on the schedule each person picks.'}
      </p>
      <div role="radiogroup" aria-label="Task" className="stack">
        {tasks.map((t) => (
          <label key={t} className="row">
            <input type="radio" name="task" checked={(task || p.workflow?.task) === t} onChange={() => onPick(t)} />
            <code>{visibleText(t)}</code>
          </label>
        ))}
      </div>
    </Part>
  )
}

/**
 * Review a workflow made outside before importing it: where it is, pinned to
 * a commit or digest, every file it brings, the task it runs and the
 * connector calls it asks for. Import takes exactly what is shown (the
 * commit and the plan of its files), then opens the install page of the
 * version it became.
 */
export function ImportReview() {
  const [params] = useSearchParams()
  const from = importFrom(params)
  const [task, setTask] = useState(params.get('task') ?? '')
  const [accepted, setAccepted] = useState(false)
  const preview = useQuery({
    queryKey: ['workflows', 'import-preview', from, task],
    enabled: !!from,
    retry: false,
    // Picking a task reads the folder again; the page keeps showing it meanwhile.
    placeholderData: keepPreviousData,
    queryFn: () => workflowsApi.importPreview({ ...(from as ImportFrom), ...(task ? { task } : {}) }),
  })
  const p = preview.data
  const qc = useQueryClient()
  const navigate = useNavigate()
  const doImport = useMutation({
    mutationFn: (p: ImportPreview) =>
      workflowsApi.import({
        // A Git source is imported at the commit reviewed, not where its branch is by now.
        ...(p.source.kind === 'git' && from?.git ? { git: { ...from.git, ref: p.source.revision } } : { oci: from?.oci }),
        ...(p.specWritten && p.workflow ? { task: p.workflow.task } : {}),
        plan: p.plan,
      }),
    onSuccess: (r) => {
      void qc.invalidateQueries({ queryKey: workflowKeys.all })
      navigate(`/workflows/shared/${encodeURIComponent(r.workflow.id)}?version=${r.version.version}`)
    },
  })
  const unreadable = list(p?.files).filter((f) => f.text === undefined)
  const grant = grantOf(p?.workflow?.access ?? { calls: [], rules: [] })
  const blocked = p?.taskNeeded ? 'Pick the task a run starts' : unreadable.length > 0 && !accepted ? 'Tick that you import files you could not read' : undefined
  const back = (
    <Link className="btn ghost" to="/workflows/shared">
      Back to Shared workflows
    </Link>
  )
  return (
    <>
      <nav className="crumbs" aria-label="Breadcrumbs">
        <Link to="/jobs">Workflows</Link> / <Link to="/workflows/shared">Shared</Link> / Import
      </nav>
      {!from && (
        <>
          <Banner tone="err" title="This page needs a repository or a registry reference to import from. Use Import on Shared workflows." />
          {back}
        </>
      )}
      {preview.isPending && from && <p className="muted">Reading {visibleText(from.git?.url ?? from.oci?.ref ?? '')}…</p>}
      {preview.isError && (
        <div className="stack">
          <Banner tone="err" title={problemText(preview.error)} />
          <div className="row">{back}</div>
        </div>
      )}
      {p && (
        <>
          <div className="page-top">
            <div>
              <h1>Import {visibleText(p.name)}</h1>
              {p.description && <p>{visibleText(p.description)}</p>}
              <SourceLine p={p} />
              {p.latest > 0 && (
                <p className="muted small">
                  You have {visibleText(p.name)} already: this adds version {p.latest + 1}, and copies installed from it show that a newer version is out.
                </p>
              )}
            </div>
          </div>
          <div className="stack section">
            <Banner tone="info" title="Nothing runs when you import">
              It is added to Shared workflows, so you and your colleagues can install a copy. Each person reads its files again before installing, and their copy runs as them.
            </Banner>
            {(p.taskNeeded || p.specWritten) && <TaskPick p={p} task={task} onPick={setTask} />}
            <Part title="Files">
              <BundleFiles files={list(p.files)} label="Files it brings" />
              <Unreadable files={unreadable} accepted={accepted} onAccept={setAccepted} author="its authors" consent="I import it with files I could not read here" />
            </Part>
            {p.workflow && (
              <Part title="Connector calls it needs">
                {grant.calls.length === 0 ? (
                  <p className="tight muted">It makes no connector calls.</p>
                ) : (
                  <>
                    <div className="jc">
                      <ConnectorGrant calls={grant.calls} rules={grant.rules} examples={grant.examples} />
                    </div>
                    <p className="tight muted">A copy makes none of these calls until its owner approves them.</p>
                    <MissingAccounts access={p.workflow.access} />
                  </>
                )}
              </Part>
            )}
            <div className="row wrap">
              <Button variant="primary" icon={Import} disabled={!!blocked || doImport.isPending || preview.isFetching} onClick={() => doImport.mutate(p)}>
                Import
              </Button>
              <Link className="btn ghost" to="/workflows/shared">
                Cancel
              </Link>
              {blocked && <span className="muted small">{blocked}</span>}
              {doImport.isError && <span className="errmsg">{problemText(doImport.error)}</span>}
            </div>
          </div>
        </>
      )}
    </>
  )
}
