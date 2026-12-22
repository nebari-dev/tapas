import { Plus } from 'lucide-react'
import { Link } from 'react-router'
import { Banner } from '../../components/Banner'
import { Card } from '../../components/Card'
import { EmptyState } from '../../components/EmptyState'
import { problemText } from '../../lib/http'
import { day, KIND_LABEL, kindOf } from './copy'
import { useGapReports } from './queries'

/** The reports the person sent, newest first. */
/** A new chat with /report started: people report a gap from the chat, where the agent drafts it. */
const REPORT_IN_CHAT = '/chat?prompt=' + encodeURIComponent('/report ')

export function Reports() {
  const reports = useGapReports()
  const list = reports.data ?? []
  return (
    <>
      <div className="section-head page-head">
        <h1 className="flush">Your reports</h1>
        <div className="right">
          <Link className="btn primary" to={REPORT_IN_CHAT}>
            <Plus size={16} aria-hidden="true" />
            Report a gap
          </Link>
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
              <EmptyState title="No reports yet" body="Found a bug, or missing something? Tell the team." action={{ label: 'Report a gap', to: REPORT_IN_CHAT }} />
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
