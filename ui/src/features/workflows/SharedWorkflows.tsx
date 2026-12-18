import { Link } from 'react-router'
import { Banner } from '../../components/Banner'
import { Card } from '../../components/Card'
import { EmptyState } from '../../components/EmptyState'
import { problemText } from '../../lib/http'
import { whenUtc } from '../jobs/format'
import { useWorkflows } from './queries'

/** The page of workflows colleagues published, each opened to review before installing. */
export function SharedWorkflows() {
  const list = useWorkflows()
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
      </div>
      {list.isError && <Banner tone="err" title={problemText(list.error)} />}
      {list.data === null && <Banner tone="info" title="Sharing workflows is not turned on on this install." />}
      {list.data && (
        <section className="section quiet">
          {list.data.length === 0 ? (
            <Card className="pad">
              <EmptyState title="Nothing shared yet" body="Publish one of your workflows from its page to share it." />
            </Card>
          ) : (
            <ul className="stack plain">
              {list.data.map((w) => (
                <li key={w.id} className="card pad row wrap">
                  <div className="grow">
                    <b>{w.displayName}</b>
                    {w.description && <p className="tight">{w.description}</p>}
                    <span className="muted small">
                      Version {w.latest}, published by {w.publisher} on {whenUtc(w.updatedAt)}
                    </span>
                  </div>
                  <Link className="btn" to={`/workflows/shared/${encodeURIComponent(w.id)}`}>
                    Review and install
                  </Link>
                </li>
              ))}
            </ul>
          )}
        </section>
      )}
    </>
  )
}
