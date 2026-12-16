import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Download, RefreshCw, Share2, Trash2 } from 'lucide-react'
import { useId, useState } from 'react'
import { Link, useNavigate } from 'react-router'
import {
  deleteWorkflow,
  getWorkflow,
  getWorkflowVersion,
  installWorkflow,
  listWorkflows,
  publishJob,
  setJobWorkflowVersion,
  type JobDetail,
  type Workflow,
} from '../../api'
import { Banner } from '../../components/Banner'
import { Button } from '../../components/Button'
import { Card } from '../../components/Card'
import { Confirm } from '../../components/Confirm'
import { EmptyState } from '../../components/EmptyState'
import { Select } from '../../components/Select'
import { ApiError, problemText } from '../../lib/http'
import { useMe } from '../../lib/queries'
import { whenUtc } from './format'

const keys = {
  all: ['workflows'] as const,
  one: (id: string) => ['workflows', id] as const,
  version: (id: string, v: number) => ['workflows', id, 'versions', v] as const,
}

/** Published workflows; null while sharing is off on this install (the API answers 404). */
export function useWorkflows() {
  return useQuery({
    queryKey: keys.all,
    queryFn: async (): Promise<Workflow[] | null> => {
      try {
        return (await listWorkflows({ throwOnError: true })).data.items ?? []
      } catch (err) {
        if (err instanceof ApiError && err.status === 404) return null
        throw err
      }
    },
  })
}

function useWorkflow(id: string) {
  return useQuery({
    queryKey: keys.one(id),
    enabled: id !== '',
    queryFn: async () => (await getWorkflow({ path: { id }, throwOnError: true })).data,
  })
}

function useWorkflowVersion(id: string, version: number) {
  return useQuery({
    queryKey: keys.version(id, version),
    queryFn: async () => (await getWorkflowVersion({ path: { id, version }, throwOnError: true })).data,
  })
}

/** The page of workflows colleagues published, each with Install. */
export function SharedWorkflows() {
  const list = useWorkflows()
  const me = useMe().data
  const admin = me?.roles?.includes('platform-admin') ?? false
  const [installing, setInstalling] = useState<Workflow | null>(null)
  const [withdrawing, setWithdrawing] = useState<Workflow | null>(null)
  return (
    <>
      <nav className="crumbs" aria-label="Breadcrumbs">
        <Link to="/jobs">Workflows</Link> / Shared
      </nav>
      <div className="page-top">
        <div>
          <h1>Shared workflows</h1>
          <p>Jobs your colleagues published. Your copy runs as you, and changes only when you move it to another version.</p>
        </div>
      </div>
      {list.isError && <Banner tone="err" title={problemText(list.error)} />}
      {list.data === null && <Banner tone="info" title="Sharing workflows is not turned on on this install." />}
      {list.data && (
        <section className="section quiet">
          {list.data.length === 0 ? (
            <Card className="pad">
              <EmptyState title="Nothing shared yet" body="Publish one of your jobs from its page to share it." />
            </Card>
          ) : (
            <ul className="stack plain">
              {list.data.map((w) => (
                <li key={w.id} className="card pad row">
                  <div className="grow">
                    <b>{w.displayName}</b>
                    {w.description && <p className="tight">{w.description}</p>}
                    <span className="muted small">
                      Version {w.latest}, published by {w.publisher} on {whenUtc(w.updatedAt)}
                    </span>
                  </div>
                  <Button icon={Download} onClick={() => setInstalling(w)}>
                    Install
                  </Button>
                  {(w.publisher === me?.id || admin) && (
                    <Button variant="ghost" icon={Trash2} onClick={() => setWithdrawing(w)}>
                      Withdraw
                    </Button>
                  )}
                </li>
              ))}
            </ul>
          )}
        </section>
      )}
      {installing && <ConfirmInstall workflow={installing} onCancel={() => setInstalling(null)} />}
      {withdrawing && <ConfirmWithdraw workflow={withdrawing} onDone={() => setWithdrawing(null)} />}
    </>
  )
}

/** The question before a workflow is withdrawn, with every version. */
function ConfirmWithdraw({ workflow, onDone }: { workflow: Workflow; onDone: () => void }) {
  const qc = useQueryClient()
  const withdraw = useMutation({
    mutationFn: async () => {
      await deleteWorkflow({ path: { id: workflow.id }, throwOnError: true })
    },
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: keys.all })
      onDone()
    },
  })
  return (
    <Confirm
      title={`Withdraw ${workflow.displayName}?`}
      body="Nobody can read or install it any more, and every version goes. Copies already installed stay their owners' jobs and keep running the version they have."
      confirm="Withdraw"
      icon={Trash2}
      danger
      busy={withdraw.isPending}
      error={withdraw.error}
      onConfirm={() => withdraw.mutate()}
      onCancel={onDone}
    />
  )
}

/** Shows the newest version's file and what installing means, then makes the copy and opens it. */
function ConfirmInstall({ workflow, onCancel }: { workflow: Workflow; onCancel: () => void }) {
  const version = useWorkflowVersion(workflow.id, workflow.latest)
  const qc = useQueryClient()
  const navigate = useNavigate()
  const install = useMutation({
    mutationFn: async () => (await installWorkflow({ path: { id: workflow.id }, body: { version: workflow.latest }, throwOnError: true })).data,
    onSuccess: (job) => {
      qc.setQueryData(['jobs', job.name], job)
      void qc.invalidateQueries({ queryKey: ['jobs'], exact: true })
      navigate(`/jobs/${encodeURIComponent(job.name)}`)
    },
  })
  const v = version.data
  return (
    <Confirm
      title={`Install ${workflow.displayName}?`}
      body="Your copy runs as you: with your account, your secrets, your connected accounts and your model allowance. Like any job of yours, its code can read and change your home folder and reach the network, so read it below first. It gets no variables and no connector calls, and its schedule starts paused."
      details={
        <>
          {version.isError && <span className="errmsg">{problemText(version.error)}</span>}
          {v?.command && <pre className="evidence">{v.command.join(' ')}</pre>}
          {v?.source !== undefined && (
            <>
              <span className="muted small">{v.sourceName}, written to your home folder under Workflows</span>
              <pre className="evidence">{v.source}</pre>
            </>
          )}
        </>
      }
      confirm={`Install version ${workflow.latest}`}
      icon={Download}
      busy={install.isPending || !v}
      error={install.error}
      onConfirm={() => install.mutate()}
      onCancel={onCancel}
    />
  )
}

/** Publish on a job's page: the owner shares the job as the next version of its workflow. */
export function PublishJob({ job }: { job: JobDetail }) {
  const sharing = useWorkflows().data
  const qc = useQueryClient()
  const [open, setOpen] = useState(false)
  const [description, setDescription] = useState('')
  const [notes, setNotes] = useState('')
  const ids = { description: useId(), notes: useId() }
  const publish = useMutation({
    mutationFn: async () => (await publishJob({ path: { name: job.name }, body: { description, notes }, throwOnError: true })).data,
    onSuccess: () => {
      setOpen(false)
      void qc.invalidateQueries({ queryKey: keys.all })
    },
  })
  if (!sharing) return null
  return (
    <>
      <Button icon={Share2} onClick={() => setOpen(true)}>
        Publish
      </Button>
      {publish.data && <span className="muted small">Published as version {publish.data.latest}.</span>}
      {open && (
        <Confirm
          title={`Publish ${job.displayName}?`}
          body="Everyone who can make jobs can see the job's file as it is now (a notebook without its outputs) and install their own copy, which runs as them. The version holds what the job runs, never its variables or secrets, and it never changes."
          details={
            <>
              <div className="field">
                <label htmlFor={ids.description}>What it does</label>
                <textarea id={ids.description} value={description} maxLength={2000} onChange={(e) => setDescription(e.target.value)} />
              </div>
              <div className="field">
                <label htmlFor={ids.notes}>What changed</label>
                <input id={ids.notes} value={notes} maxLength={2000} onChange={(e) => setNotes(e.target.value)} />
              </div>
            </>
          }
          confirm="Publish"
          icon={Share2}
          busy={publish.isPending}
          error={publish.error}
          onConfirm={() => publish.mutate()}
          onCancel={() => {
            publish.reset()
            setOpen(false)
          }}
        />
      )}
    </>
  )
}

/** On an installed copy's page: where it came from, and a move to another version, newer or older. */
export function InstalledFrom({ job }: { job: JobDetail }) {
  const from = job.installed
  const workflow = useWorkflow(from?.workflow ?? '')
  const qc = useQueryClient()
  const [picked, setPicked] = useState<number | null>(null)
  const titleId = useId()
  const selectId = useId()
  const move = useMutation({
    mutationFn: async (version: number) =>
      (await setJobWorkflowVersion({ path: { name: job.name }, body: { version }, throwOnError: true })).data,
    onSuccess: (saved) => {
      qc.setQueryData(['jobs', job.name], saved)
      setPicked(null)
    },
  })
  if (!from) return null
  const w = workflow.data
  const choice = picked ?? from.version
  return (
    <Card className="pad" role="region" aria-labelledby={titleId}>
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
            {w.displayName}, version {from.version}, published by {w.publisher}. It runs as you, and changes only when you pick another version.
          </p>
          {w.latest > from.version && <p className="tight">Version {w.latest} is out.</p>}
          <div className="row wrap">
            <label htmlFor={selectId}>Version</label>
            <Select id={selectId} value={String(choice)} onValueChange={(v) => setPicked(Number(v))}>
              {(w.versions ?? []).map((v) => (
                <option key={v.version} value={String(v.version)}>
                  {v.notes ? `Version ${v.version}: ${v.notes}` : `Version ${v.version}`}
                </option>
              ))}
            </Select>
            <Button icon={RefreshCw} disabled={choice === from.version || move.isPending} onClick={() => move.mutate(choice)}>
              Run this version
            </Button>
          </div>
          <span className="muted small">
            From the next run on. Its secrets and approved connector calls are removed and its schedule pauses, so you give the new code its credentials again.
          </span>
          {move.isError && <span className="errmsg block">{problemText(move.error)}</span>}
        </>
      )}
    </Card>
  )
}
