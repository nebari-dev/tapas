import { CircleStop, Pause, Pencil, Play, RotateCcw, ScrollText, Trash2, Unplug } from 'lucide-react'
import { lazy, Suspense, useId, useRef, useState } from 'react'
import { Link, useLocation, useNavigate, useParams } from 'react-router'
import type { JobConnectorsView, JobDetail as JobDetailData, RunView } from '../../api'
import { Banner } from '../../components/Banner'
import { Button } from '../../components/Button'
import { Card } from '../../components/Card'
import { Confirm } from '../../components/Confirm'
import { EnvironmentRow } from '../environments/EnvironmentCard'
import { CodeBlock } from '../../components/CodeBlock'
import { HOME_DIR } from '../../lib/homeLinks'
import { FailureCard } from '../logs/FailureCard'
import { KindLogo } from '../../components/KindLogo'
import { More } from '../../components/More'
import { Pill } from '../../components/Pill'
import { PartIcon } from '../../components/Section'
import { JOB_ENV_HINT } from '../environments/EnvEditor'
import { EnvSetting } from '../environments/EnvSetting'
import { ConnectorGrant } from '../approvals/JobConnectorsPlan'
import { useMe } from '../../lib/queries'
import { choiceOf, SizeSetting } from '../sizes/SizeSetting'
import { openFileUrl } from '../../lib/files'
import { problemText } from '../../lib/http'
import { cronText, duration, engineKind, isPaused, outcomeLabel, outcomeStatus, runPath, triggerLabel, when, whenUtc, dateUtc } from './format'
import { useRunNow } from './firstRun'
import { NextRun } from './JobsList'
import { RunNow } from './RunNow'
import { isRunning, useDeleteJob, useEngines, useJob, useJobActions, useRemoveJobConnectors, useSetJobEnv, useSetJobSize } from './queries'
import type { SizeChoice } from '../../lib/sizes'
import { InstalledFrom } from '../workflows/InstalledFrom'
import { EventAddress } from '../workflows/EventAddress'
import { visibleText } from '../../lib/visibleText'
import { JobState } from '../questions/JobState'
import { PublishJob } from '../workflows/PublishJob'

const basename = (p: string) => p.split('/').pop() ?? p
// A run is drawn with the chat's reply parts: their own chunk, loaded when a run is opened.
const RunView = lazy(() => import('./RunView').then((m) => ({ default: m.RunView })))
// Engines whose HTML output is the executed notebook.
const NOTEBOOK_ENGINES = ['papermill', 'marimo']
// Problems whose fix is another size: their card offers Change size.
const SIZE_FIXES = new Set(['JobSizeUnknown', 'RunOutOfMemory'])

/** What the job page is told when it is opened right after saving. */
export interface JobPageState {
  /** Why the first run of a new job could not start. */
  runError?: string
  /** Press Run now as the page opens (the command palette's Run now). */
  runNow?: boolean
}

function RunRow({ job, run, logOpen, onLog }: { job: JobDetailData; run: RunView; logOpen: boolean; onLog: () => void }) {
  const { cancel } = useJobActions(job.name)
  const zone = job.schedule?.timeZone
  const running = isRunning(run)
  const logId = useId()
  return (
    <>
      <tr className={logOpen ? 'open' : undefined}>
        <th scope="row">
          <span className="block run-when">{when(run.startTime ?? run.scheduledTime, zone) || 'Waiting to start'}</span>
          <span className="block muted small">{triggerLabel(run.trigger)}</span>
          {run.event && <span className="block muted small run-event">{visibleText(run.event.id)}</span>}
        </th>
        <td>
          <Pill status={outcomeStatus(run.outcome)} label={outcomeLabel(run.outcome)} />
          {run.title && run.outcome !== 'Succeeded' && <span className="block muted small">{run.title}</span>}
        </td>
        <td className="col-file">{duration(run)}</td>
        <td className="col-type">
          {(run.outputs ?? []).map((o) => (
            <a key={o} className="block small" href={openFileUrl(o)} target="_blank" rel="noopener">
              {basename(o)}
            </a>
          ))}
        </td>
        <td className="col-act">
          <span className="btn-row">
            {running && (
              <Button size="sm" icon={CircleStop} disabled={cancel.isPending} onClick={() => cancel.mutate(run.id)}>
                <span className="atable-act-label">Cancel</span>
              </Button>
            )}
            <Button size="sm" icon={ScrollText} className="log-toggle" aria-expanded={logOpen} aria-controls={logOpen ? logId : undefined} onClick={onLog}>
              <span className="atable-act-label">Details</span>
            </Button>
          </span>
          {cancel.isError && <span className="errmsg block">{problemText(cancel.error)}</span>}
        </td>
      </tr>
      {logOpen && (
        <tr className="run-log-row" id={logId}>
          <td colSpan={5}>
            <Suspense fallback={<p className="muted">Loading the run</p>}>
              <RunView job={job} run={run.id} />
            </Suspense>
            <Link className="small" to={runPath(job.name, run.id)}>
              Open this run on its own page
            </Link>
          </td>
        </tr>
      )}
    </>
  )
}

/** The size being chosen on the page (null while closed), and how often something else opened it. */
interface SizePick {
  picked: SizeChoice | null
  setPicked: (s: SizeChoice | null) => void
  reveal: number
}

function Details({ job, size }: { job: JobDetailData; size: SizePick }) {
  const engines = useEngines()
  const setEnv = useSetJobEnv(job.name)
  const setSize = useSetJobSize(job.name)
  const engine = engines.data?.find((e) => e.id === job.engine)?.displayName ?? job.engine
  const s = job.schedule
  return (
    <Card className="pad">
      <div className="label">Details</div>
      <dl className="kv">
        {job.command ? (
          <>
            <dt className="wide">
              <PartIcon part="code" />
              Command
            </dt>
            <dd className="wide">
              <CodeBlock text={job.command} label="Copy command" linkPaths />
            </dd>
          </>
        ) : (
          <>
            <dt className="wide">
              <PartIcon part="code" />
              Source
            </dt>
            <dd className="wide">
              <CodeBlock text={job.source} label="Copy path" path={`${HOME_DIR}/${job.source}`} />
            </dd>
          </>
        )}
        <dt>
              <PartIcon part="engine" />
              Runs with
            </dt>
        <dd>{engine}</dd>
        <EnvironmentRow env={job.environment} />
        <dt>
              <PartIcon part="schedule" />
              Schedule
            </dt>
        <dd>{s ? `${cronText(s.cron)} (${s.timeZone})` : 'Run on demand'}</dd>
        <SizeSetting
          now={choiceOf(job)}
          note="The next run gets the new size; a run already going keeps its size."
          save={setSize}
          canChange
          {...size}
        />
        <EnvSetting
          now={job.env ?? []}
          note="The next run gets the change; a run already going keeps what it started with."
          hint={JOB_ENV_HINT}
          save={setEnv}
        />
      </dl>
      <More closed="Retries, time limit and notifications" open="Hide retries, time limit and notifications">
        <dl className="kv">
          {job.kernel && (
            <>
              <dt>
              <PartIcon part="kernel" />
              Kernel
            </dt>
              <dd>{job.kernel}</dd>
            </>
          )}
          {s && (
            <>
              <dt>
              <PartIcon part="overlap" />
              If a run is still going
            </dt>
              <dd>{s.concurrency}</dd>
            </>
          )}
          <dt>
              <PartIcon part="retries" />
              Retries
            </dt>
          <dd>{job.run.retries ?? 0}</dd>
          {job.run.timeout && (
            <>
              <dt>
              <PartIcon part="timeLimit" />
              Time limit
            </dt>
              <dd>{job.run.timeout}</dd>
            </>
          )}
          <dt>
              <PartIcon part="notify" />
              Notify
            </dt>
          <dd>{[job.notify.onFailure && 'on failure', job.notify.onSuccess && 'on success'].filter(Boolean).join(', ') || 'never'}</dd>
        </dl>
      </More>
    </Card>
  )
}

// Why an approval no longer holds, in words; the calls are refused until a new plan is approved.
const VOID: Record<NonNullable<JobConnectorsView['voidReason']>, string> = {
  'job-changed': 'The job was changed after its connector calls were approved.',
  'tool-mode-changed': 'An admin changed a tool or connector this job calls after the approval.',
  'owner-email-changed': "The owner's email address changed after the approval.",
  'approval-ended': 'The approval of its connector calls reached its end date.',
}

/** Why the approval no longer holds, with the date an ended one ended. */
function voidText(grant: JobConnectorsView): string {
  if (grant.voidReason === 'approval-ended' && grant.until) return `The approval of its connector calls ended on ${dateUtc(grant.until)}.`
  return (grant.voidReason && VOID[grant.voidReason]) || 'The approval of its connector calls no longer holds.'
}

/** The connector calls an approved plan lets the job make, read-only, with a button to take them away. */
function Connectors({ job, grant }: { job: JobDetailData; grant: JobConnectorsView }) {
  const me = useMe().data
  const remove = useRemoveJobConnectors(job.name)
  const [asking, setAsking] = useState(false)
  const titleId = useId()
  return (
    <Card className="pad jc" role="region" aria-labelledby={titleId}>
      <h2 className="label" id={titleId}>
        Connector calls
      </h2>
      <ConnectorGrant calls={grant.calls ?? []} rules={grant.rules ?? []} examples={grant.examples ?? []} />
      <div className="jc-foot">
        <span>
          Approved by {grant.approvedBy === me?.id ? 'you' : grant.approvedBy} on {whenUtc(grant.approvedAt)}.
          {grant.until && ` ${grant.voidReason === 'approval-ended' ? 'Ended' : 'Ends'} on ${dateUtc(grant.until)}.`} Runs make these calls as the job's owner.
        </span>
        <span className="grow" />
        <Button icon={Unplug} onClick={() => setAsking(true)}>
          Remove connector access
        </Button>
      </div>
      {asking && (
        <Confirm
          title={`Remove connector access from ${job.displayName}?`}
          body="Its runs can no longer call any connector, and a run that tries fails. To give access back, an agent proposes the job again and you approve it."
          confirm="Remove access"
          cancel="Keep access"
          icon={Unplug}
          danger
          busy={remove.isPending}
          error={remove.error}
          onConfirm={() => remove.mutate(undefined, { onSuccess: () => setAsking(false) })}
          onCancel={() => {
            remove.reset()
            setAsking(false)
          }}
        />
      )}
    </Card>
  )
}

/** The question before a job is deleted; onDeleted runs once it is gone. */
function ConfirmDeleteJob({ job, onCancel, onDeleted }: { job: JobDetailData; onCancel: () => void; onDeleted: () => void }) {
  const del = useDeleteJob(job.name)
  return (
    <Confirm
      title={`Delete ${job.displayName}?`}
      body="The job and its schedule go away, and a run that is going stops. Its run folders in your home folder are kept."
      confirm="Delete"
      icon={Trash2}
      danger
      busy={del.isPending}
      error={del.isError ? del.error : undefined}
      onConfirm={() => del.mutate(undefined, { onSuccess: onDeleted })}
      onCancel={onCancel}
    />
  )
}

export function JobDetail() {
  const { name = '' } = useParams()
  const q = useJob(name)
  const { setPaused } = useJobActions(name)
  const run = useRunNow()
  const startError = (useLocation().state as JobPageState | null)?.runError
  const [openLog, setOpenLog] = useState<string | null>(null)
  // The run whose log opened by itself while it went; it stays open once the run ends.
  const [followed, setFollowed] = useState<string | null>(null)
  const [confirmResume, setConfirmResume] = useState(false)
  const [pickedSize, setPickedSize] = useState<SizeChoice | null>(null)
  const [revealSize, setRevealSize] = useState(0)
  const [confirmDelete, setConfirmDelete] = useState(false)
  const deleteBtn = useRef<HTMLButtonElement>(null)
  const navigate = useNavigate()
  const job = q.data

  if (q.isError) {
    return (
      <Card className="empty">
        {problemText(q.error)} <Link to="/jobs">Back to Jobs</Link>
      </Card>
    )
  }
  if (!job) return <div className="muted">Loading</div>

  const runs = job.runs ?? []
  const going = runs.find(isRunning)
  if (going && going.id !== followed) setFollowed(going.id)
  const shownLog = openLog ?? going?.id ?? followed
  const last = job.lastRun
  // The gateway lists the HTML first; it opens in the browser, while a notebook downloads.
  const output = last?.outputs?.[0]
  const notebookHtml = !!output?.endsWith('.html') && NOTEBOOK_ENGINES.includes(job.engine)
  // A broken definition (Invalid, Blocked) has its own problem; the last run's text and actions belong only to a problem that came from that run.
  const fromLastRun = !!last && job.problem?.reason === last.reason
  // A run that kept no inputs cannot be repeated for a job that has some: an empty body would run the saved defaults.
  const inputsLost = (job.parameters?.length ?? 0) > 0 && !last?.parameters
  const paused = isPaused(job)
  const onEvents = !!job.installed?.events
  const resume = () => {
    setConfirmResume(false)
    setPaused.mutate(false)
  }
  const err = [run.error, setPaused.error].find(Boolean)
  return (
    <>
      <nav className="crumbs" aria-label="Breadcrumbs">
        <Link to="/jobs">Workflows</Link> / {job.displayName}
      </nav>
      <div className="dhead job-head">
        <KindLogo kind={engineKind(job.engine)} big />
        <div className="grow">
          <div className="row">
            <h1 className="flush">{job.displayName}</h1>
            {last && <Pill status={outcomeStatus(last.outcome)} label={outcomeLabel(last.outcome)} />}
          </div>
          <div className="urlbar muted small">
            Next: <NextRun job={job} />
          </div>
        </div>
        <div className="actions-col">
          <div className="actions">
            <RunNow job={job} run={run} />
            {(job.schedule || onEvents || paused) && (
              <Button icon={paused ? Play : Pause} disabled={setPaused.isPending} onClick={() => (!paused ? setPaused.mutate(true) : job.resumeNotice ? setConfirmResume(true) : resume())}>
                {paused ? 'Resume' : 'Pause'}{job.schedule && !onEvents ? ' schedule' : ''}
              </Button>
            )}
            <Link className="btn" to={`/jobs/${encodeURIComponent(job.name)}/edit`}>
              <Pencil size={16} aria-hidden="true" />
              Edit
            </Link>
            <PublishJob job={job} />
            <Button ref={deleteBtn} variant="ghost" icon={Trash2} onClick={() => setConfirmDelete(true)}>
              Delete
            </Button>
          </div>
          {err && <span className="errmsg">{problemText(err)}</span>}
        </div>
      </div>
      {confirmDelete && (
        <ConfirmDeleteJob
          job={job}
          onDeleted={() => navigate('/jobs')}
          onCancel={() => {
            setConfirmDelete(false)
            deleteBtn.current?.focus()
          }}
        />
      )}

      <div className="stack section">
        {startError && <Banner tone="err" title="The first run did not start">{startError}</Banner>}
        {paused && confirmResume && job.resumeNotice && (
          <Banner
            tone="info"
            title={job.resumeNotice}
            actions={
              <>
                <Button variant="primary" disabled={setPaused.isPending} onClick={resume}>
                  Resume anyway
                </Button>
                <Button onClick={() => setConfirmResume(false)}>
                  Cancel
                </Button>
              </>
            }
          />
        )}
        {job.connectors && !job.connectors.valid && (
          <Banner tone="warn" title="This job's connector calls are refused">
            {voidText(job.connectors)} Each call fails its run until a new plan for the job is approved: ask
            your coding agent to propose it again.
          </Banner>
        )}
        {job.problem && (
          <FailureCard
            title={job.problem.title}
            what={
              <>
                {job.problem.what}
                {fromLastRun && last?.message && <pre className="evidence run-message">{last.message}</pre>}
              </>
            }
            todo={
              <>
                {job.problem.todo}
                {SIZE_FIXES.has(job.problem.reason) && (
                  <div className="row wrap fail-actions">
                    <Button
                      onClick={() => {
                        setPickedSize(choiceOf(job))
                        setRevealSize((n) => n + 1)
                      }}
                    >
                      Change size
                    </Button>
                  </div>
                )}
                {fromLastRun && (
                  <div className="row wrap fail-actions">
                    <Button
                      icon={RotateCcw}
                      disabled={run.isPending || inputsLost}
                      onClick={() => run.start(name, { parameters: last?.parameters })}
                    >
                      Re-run with same inputs
                    </Button>
                    {inputsLost && <span className="muted">This run did not keep its inputs.</span>}
                    {output && (
                      <a className="btn" href={openFileUrl(output)} target="_blank" rel="noopener">
                        {notebookHtml ? 'Open executed notebook' : 'Open output'}
                      </a>
                    )}
                  </div>
                )}
              </>
            }
            blame={job.problem.blame}
            who={job.problem.who}
            evidence={job.problem.evidence ?? []}
          />
        )}
        <div className="two">
          <div className="card atable-wrap">
            <table className="atable">
              <caption className="sr-only">Runs of {job.displayName}</caption>
              <thead>
                <tr>
                  <th scope="col">Started</th>
                  <th scope="col">Outcome</th>
                  <th scope="col" className="col-file">
                    Took
                  </th>
                  <th scope="col" className="col-type">
                    Output
                  </th>
                  <th scope="col" className="col-act">
                    <span className="sr-only">Actions</span>
                  </th>
                </tr>
              </thead>
              <tbody>
                {runs.length === 0 ? (
                  <tr>
                    <td colSpan={5} className="muted">
                      No runs yet.
                    </td>
                  </tr>
                ) : (
                  runs.map((r) => (
                    <RunRow
                      key={r.id}
                      job={job}
                      run={r}
                      logOpen={shownLog === r.id}
                      onLog={() => setOpenLog(shownLog === r.id ? '' : r.id)}
                    />
                  ))
                )}
              </tbody>
            </table>
          </div>
          <Details job={job} size={{ picked: pickedSize, setPicked: setPickedSize, reveal: revealSize }} />
        </div>
        <InstalledFrom job={job} />
        <EventAddress job={job} />
        <JobState job={job} />
        {job.connectors && <Connectors job={job} grant={job.connectors} />}
      </div>
    </>
  )
}
