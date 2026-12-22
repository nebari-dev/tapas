import { useId } from 'react'
import type { JobDetail } from '../../api'
import { Card } from '../../components/Card'
import { ago } from '../../lib/ago'
import { problemText } from '../../lib/http'
import { visibleLines, visibleText } from '../../lib/visibleText'
import { useJobState } from './queries'

/**
 * What a workflow job keeps between its runs (its state), read-only: each
 * key with its JSON value. Its runs write it; it goes when the job does.
 */
export function JobState({ job }: { job: JobDetail }) {
  const titleId = useId()
  const state = useJobState(job.name, job.engine === 'workflow')
  if (job.engine !== 'workflow') return null
  const items = state.data ?? []
  return (
    <Card className="pad stack" role="region" aria-labelledby={titleId}>
      <h2 className="label" id={titleId}>
        What it keeps between runs
      </h2>
      {state.isError && <span className="errmsg">{problemText(state.error)}</span>}
      {state.isSuccess && items.length === 0 && <p className="tight muted">Nothing yet. Its runs keep values here with state_set, and they go when you delete the workflow.</p>}
      {items.length > 0 && (
        <dl className="kv q-state">
          {items.map((e) => (
            <div key={e.key}>
              <dt>
                <code>{visibleText(e.key)}</code> <span className="muted small">written {ago(e.updatedAt)}</span>
              </dt>
              <dd>
                <pre className="code small">{visibleLines(JSON.stringify(e.value, null, 2))}</pre>
              </dd>
            </div>
          ))}
        </dl>
      )}
    </Card>
  )
}
