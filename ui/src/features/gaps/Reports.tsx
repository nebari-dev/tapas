import { Plus } from 'lucide-react'
import { Link, useNavigate } from 'react-router'
import { Banner } from '../../components/Banner'
import { Button } from '../../components/Button'
import { Card } from '../../components/Card'
import { EmptyState } from '../../components/EmptyState'
import { problemText } from '../../lib/http'
import { day, KIND_LABEL, kindOf } from './copy'
import { useGapReports } from './queries'

/** The reports the person sent, newest first. */
export function Reports() {
  const reports = useGapReports()
  const navigate = useNavigate()
  const list = reports.data ?? []
  return (
    <>
      <div className="section-head page-head">
        <h1 className="flush">Your reports</h1>
        <div className="right">
          <Button variant="primary" icon={Plus} onClick={() => navigate('/report')}>
            Report a gap
          </Button>
        </div>
      </div>
      <p className="sub">The bugs and feature requests you sent to the team.</p>
      {reports.isError && (
        <div className="section">
          <Banner tone="err" title={problemText(reports.error)} />
        </div>
      )}
      {reports.data && (
        <section className="section">
          {list.length === 0 ? (
            <Card className="pad">
              <EmptyState title="No reports yet" body="Found a bug, or missing something? Tell the team." action={{ label: 'Report a gap', to: '/report' }} />
            </Card>
          ) : (
            <div className="card atable-wrap">
              <table className="atable">
                <caption className="sr-only">Your reports</caption>
                <thead>
                  <tr>
                    <th scope="col">Report</th>
                    <th scope="col">Kind</th>
                    <th scope="col">Sent</th>
                    <th scope="col">Issue</th>
                  </tr>
                </thead>
                <tbody>
                  {list.map((r) => (
                    <tr key={r.id}>
                      <th scope="row">
                        <Link to={`/reports/${encodeURIComponent(r.id)}`}>{r.title}</Link>
                      </th>
                      <td>{KIND_LABEL[kindOf(r.kind)]}</td>
                      <td>{day(r.createdAt)}</td>
                      <td>
                        {r.issue?.url ? (
                          <a href={r.issue.url} target="_blank" rel="noreferrer">{`Issue #${r.issue.number}`}</a>
                        ) : r.issue ? (
                          `Issue #${r.issue.number}`
                        ) : (
                          <span className="faint">Not yet</span>
                        )}
                      </td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          )}
        </section>
      )}
    </>
  )
}
