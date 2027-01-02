import { CircleStop } from 'lucide-react'
import { Link, useParams } from 'react-router'
import { Button } from '../../components/Button'
import { Card } from '../../components/Card'
import { Pill } from '../../components/Pill'
import { problemText } from '../../lib/http'
import { visibleText } from '../../lib/visibleText'
import { outcomeLabel, outcomeStatus, triggerLabel, when } from './format'
import { isRunning, useJob, useJobActions, useRunActivity } from './queries'
import { RunLog } from './RunLog'
import { RunView } from './RunView'

/** One run of a workflow, live while it goes and kept afterwards: Run now opens it. */
export default function RunPage() {
  const { name = '', run = '' } = useParams()
  const job = useJob(name)
  const activity = useRunActivity(name, run)
  const { cancel } = useJobActions(name)
  if (job.isError) {
    return (
      <Card className="empty">
        {problemText(job.error)} <Link to="/jobs">Back to Workflows</Link>
      </Card>
    )
  }
  if (!job.data) return <div className="muted">Loading</div>
  const view = activity.data?.run
  return (
    <>
      <nav className="crumbs" aria-label="Breadcrumbs">
        <Link to="/jobs">Workflows</Link> / <Link to={`/jobs/${encodeURIComponent(name)}`}>{job.data.displayName}</Link> / Run
      </nav>
      <div className="dhead">
        <div className="grow">
          <div className="row">
            <h1 className="flush">{job.data.displayName}</h1>
            {view && <Pill status={outcomeStatus(view.outcome)} label={outcomeLabel(view.outcome)} />}
          </div>
          {view && <div className="urlbar muted small">{triggerLabel(view.trigger)} {when(view.startTime ?? view.scheduledTime, job.data.schedule?.timeZone)}</div>}
          {view?.event && <div className="muted small run-event">{visibleText(view.event.id)}</div>}
        </div>
        {view && isRunning(view) && (
          <div className="actions">
            <Button icon={CircleStop} disabled={cancel.isPending} onClick={() => cancel.mutate(run)}>
              Cancel
            </Button>
          </div>
        )}
      </div>
      {cancel.isError && <p className="errmsg">{problemText(cancel.error)}</p>}
      <div className="section">
        <RunView job={job.data} run={run} />
      </div>
      <details className="section run-full-log">
        <summary>Full log</summary>
        <RunLog job={name} run={run} running={!!view && isRunning(view)} />
      </details>
    </>
  )
}
