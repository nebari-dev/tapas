import { Plus } from 'lucide-react'
import type { UseQueryResult } from '@tanstack/react-query'
import { Link, useSearchParams } from 'react-router'
import { Banner } from '../../components/Banner'
import { Card } from '../../components/Card'
import { EmptyState } from '../../components/EmptyState'
import { Tabs } from '../../components/Tabs'
import { problemText } from '../../lib/http'
import { day, KIND_LABEL, kindOf } from './copy'
import type { GapReportView } from '../../api'
import { useAllGapReports, useGapReports, useGapStatus } from './queries'

/** The reports the person sent, newest first; a reviewer also sees everyone's. */
/** A new chat with /report started: people report a gap from the chat, where the agent drafts it. */
const REPORT_IN_CHAT = '/chat?prompt=' + encodeURIComponent('/report ')

export function Reports() {
  const reviewer = useGapStatus().data?.reviewer === true
  const [params, setParams] = useSearchParams()
  const reports = useGapReports()
  return (
    <>
      <div className="section-head page-head">
        <h1 className="flush">{reviewer ? 'Reports' : 'Your reports'}</h1>
        <div className="right">
          <Link className="btn primary" to={REPORT_IN_CHAT}>
            <Plus size={16} aria-hidden="true" />
            Report a gap
          </Link>
        </div>
      </div>
      <p className="sub">{reviewer ? 'The bugs and feature requests people sent to the team.' : 'The bugs and feature requests you sent to the team.'}</p>
      {reviewer ? (
        <Tabs
          label="Reports"
          selected={params.get('tab') === 'all' ? 'all' : 'yours'}
          onSelect={(id) => setParams(id === 'all' ? { tab: 'all' } : {}, { replace: true })}
          tabs={[
            { id: 'yours', label: 'Yours', panel: <ReportList q={reports} caption="Your reports" /> },
            { id: 'all', label: 'All reports', panel: <AllReports /> },
          ]}
        />
      ) : (
        <ReportList q={reports} caption="Your reports" />
      )}
    </>
  )
}

function AllReports() {
  return <ReportList q={useAllGapReports(true)} caption="All reports" from />
}

/** A list of reports, newest first; from adds who sent each. */
function ReportList({ q, caption, from }: { q: UseQueryResult<GapReportView[]>; caption: string; from?: boolean }) {
  const list = q.data ?? []
  return (
    <>
      {q.isError && (
        <div className="section">
          <Banner tone="err" title={problemText(q.error)} />
        </div>
      )}
      {q.data && (
        <section className="section">
          {list.length === 0 ? (
            <Card className="pad">
              <EmptyState title="No reports yet" body="Found a bug, or missing something? Tell the team." action={{ label: 'Report a gap', to: REPORT_IN_CHAT }} />
            </Card>
          ) : (
            <div className="card atable-wrap">
              <table className="atable">
                <caption className="sr-only">{caption}</caption>
                <thead>
                  <tr>
                    <th scope="col">Report</th>
                    {from && <th scope="col">From</th>}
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
                      {from && <td>{r.reporter?.displayName || r.reporter?.username || ''}</td>}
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
