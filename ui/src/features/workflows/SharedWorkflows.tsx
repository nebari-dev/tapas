import { useMutation, useQueryClient } from '@tanstack/react-query'
import { Trash2 } from 'lucide-react'
import { useState } from 'react'
import { Link } from 'react-router'
import { Button } from '../../components/Button'
import { Confirm } from '../../components/Confirm'
import { useMe } from '../../lib/queries'
import { visibleText } from '../../lib/visibleText'
import { importPath, workflowsApi, type WorkflowView as Workflow } from './api'
import { ImportDialog } from './ImportDialog'
import { Banner } from '../../components/Banner'
import { Card } from '../../components/Card'
import { EmptyState } from '../../components/EmptyState'
import { problemText } from '../../lib/http'
import { whenUtc } from '../jobs/format'
import { PublishFolder } from './PublishFolder'
import { useWorkflows, workflowKeys } from './queries'

/** The question before a workflow is withdrawn, with every version. */
function ConfirmWithdraw({ workflow, onDone }: { workflow: Workflow; onDone: () => void }) {
  const qc = useQueryClient()
  const withdraw = useMutation({
    mutationFn: () => workflowsApi.withdraw(workflow.id),
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: workflowKeys.all })
      onDone()
    },
  })
  return (
    <Confirm
      title={`Withdraw ${visibleText(workflow.name)}?`}
      body="Nobody can read or install it any more, and every version leaves the catalogue. Copies already installed stay their owners' workflows and keep running the version they have."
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

/** The page of workflows colleagues published, each opened to review before installing. */
export function SharedWorkflows() {
  const list = useWorkflows()
  const me = useMe().data
  const admin = me?.roles?.includes('platform-admin') ?? false
  const [withdrawing, setWithdrawing] = useState<Workflow | null>(null)
  return (
    <>
      <nav className="crumbs" aria-label="Breadcrumbs">
        <Link to="/jobs">Workflows</Link> / Shared
      </nav>
      <div className="page-top">
        <div>
          <h1>Shared workflows</h1>
          <p>Workflows your colleagues published. Your copy runs as you, and changes only when you move it to another version.</p>
        </div>
        {list.data && (
          <div className="actions">
            <PublishFolder />
            <ImportDialog />
          </div>
        )}
      </div>
      {list.isError && <Banner tone="err" title={problemText(list.error)} />}
      {list.data === null && <Banner tone="info" title="Sharing workflows is not turned on on this install." />}
      {list.data && (
        <section className="section quiet">
          {list.data.length === 0 ? (
            <Card className="pad">
              <EmptyState title="Nothing shared yet" body="Publish one of your workflows from its page, or import one from a Git repository or a registry." />
            </Card>
          ) : (
            <ul className="stack plain">
              {list.data.map((w) => (
                <li key={w.id} className="card pad row wrap">
                  <div className="grow">
                    <b>{visibleText(w.name)}</b>
                    {w.description && <p className="tight">{visibleText(w.description)}</p>}
                    <span className="muted small">
                      {w.source ? (
                        <>
                          Version {w.latest}, imported by {visibleText(w.publisher)} from <code>{visibleText(w.source.url)}</code>
                          {w.source.path && <> ({visibleText(w.source.path)})</>} on {whenUtc(w.updatedAt)}
                        </>
                      ) : (
                        <>
                          Version {w.latest}, published by {visibleText(w.publisher)} on {whenUtc(w.updatedAt)}
                        </>
                      )}
                    </span>
                  </div>
                  <Link className="btn" to={`/workflows/shared/${encodeURIComponent(w.id)}?version=${w.latest}`}>
                    Review and install
                  </Link>
                  {w.source?.kind === 'git' && w.publisher === me?.id && (
                    // The same folder at the newest commit of its default branch: a newer version, reviewed before it is added.
                    <Link className="btn ghost" to={importPath({ git: { url: w.source.url, path: w.source.path } })}>
                      Import newer
                    </Link>
                  )}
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
      {withdrawing && <ConfirmWithdraw workflow={withdrawing} onDone={() => setWithdrawing(null)} />}
    </>
  )
}
