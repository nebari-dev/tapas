import { ShieldCheck } from 'lucide-react'
import type { ReactNode } from 'react'
import { Link } from 'react-router'
import type { JobView, Template } from '../../api'
import { ConnectorLogo } from '../../components/KindLogo'
import { chatWithPrompt } from '../chat/shell'
import type { DiscoverWorkflow } from './discover'
import { isFailedOutcome, isPaused, scheduleText } from './format'
import { isRunning } from './queries'
import { FeaturedPreview, RunsPreview, WorkflowPreview } from './WorkflowPreview'

interface WorkflowCardProps {
  title: string
  to: string
  body: ReactNode
  schedule: string
  /** A chip under the schedule, for a workflow that needs a look. */
  status?: ReactNode
  preview?: ReactNode
}

/** One workflow: the whole card is its title's link. */
function WorkflowCard({ title, to, body, schedule, status, preview }: WorkflowCardProps) {
  return (
    <li className="wf-card">
      <h3>
        <Link to={to}>{title}</Link>
      </h3>
      <p className="wf-body">{body}</p>
      <p className="wf-when">{schedule}</p>
      {status}
      {preview}
    </li>
  )
}

/** When a job runs, in the words its card shows and a search matches. */
export function jobSchedule(job: Pick<JobView, 'paused' | 'schedule'>): string {
  if (isPaused(job)) return 'Paused'
  return job.schedule ? scheduleText(job.schedule) : 'On demand'
}

function JobStatus({ job, waiting }: { job: JobView; waiting: boolean }) {
  if (waiting) {
    return (
      <Link className="wf-chip warn" to="/activity">
        <ShieldCheck size={12} aria-hidden="true" />
        Waiting for you
      </Link>
    )
  }
  if (isRunning(job.lastRun)) return <span className="wf-chip now">Running</span>
  if (job.lastRun && isFailedOutcome(job.lastRun.outcome)) return <span className="wf-chip err">Failed to run</span>
  // A problem that is not a failed run, such as a definition that cannot run.
  return job.problem ? <span className="wf-chip err">Needs a fix</span> : null
}

/** A job of the person's own; waiting when a plan for it needs their approval. */
export function JobCard({ job, waiting }: { job: JobView; waiting: boolean }) {
  return (
    <WorkflowCard
      title={job.displayName}
      to={`/jobs/${encodeURIComponent(job.name)}`}
      body={<span className="mono">{job.command || job.source}</span>}
      schedule={jobSchedule(job)}
      status={<JobStatus job={job} waiting={waiting} />}
      preview={<RunsPreview recent={job.recent ?? []} />}
    />
  )
}

/** A workflow from Discover: it opens the chat with its prompt ready to send. */
export function DiscoverCard({ item }: { item: DiscoverWorkflow }) {
  return (
    <WorkflowCard
      title={item.title}
      to={chatWithPrompt(item.prompt)}
      body={item.body}
      schedule={item.schedule}
      preview={<WorkflowPreview kind={item.preview} title={item.previewTitle} />}
    />
  )
}

/** A Discover workflow as a large card, with a picture of what it produces. */
export function FeaturedCard({ item }: { item: DiscoverWorkflow }) {
  return (
    <li className="wf-feat">
      <div className="wf-feat-art">
        <FeaturedPreview kind={item.preview} />
      </div>
      <div className="wf-feat-text">
        <div className="wf-feat-top">
          <h3>
            <Link to={chatWithPrompt(item.prompt)}>{item.title}</Link>
          </h3>
          {item.connectors.map((id) => (
            <ConnectorLogo key={id} catalogId={id} inline />
          ))}
        </div>
        <p className="wf-body">{item.body}</p>
        <div className="wf-feat-foot">
          <p className="wf-when">{item.schedule}</p>
          {/* Drawn as a button, but the card's link is what is pressed. */}
          <span className="btn primary sm wf-use" aria-hidden="true">
            Use workflow
          </span>
        </div>
      </div>
    </li>
  )
}

/** A template's sample job: it opens New job filled in, and nothing is made until Create job. */
export function SampleCard({ template }: { template: Template }) {
  const sample = template.jobs?.sample
  if (!sample) return null
  return (
    <WorkflowCard
      title={sample.title}
      to={`/jobs/new?sample=${encodeURIComponent(template.name)}`}
      body={`A ready-made example to start from, with ${template.displayName}.`}
      schedule="On demand"
    />
  )
}
