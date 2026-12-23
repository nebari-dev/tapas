import { Plus } from 'lucide-react'
import type { UseQueryResult } from '@tanstack/react-query'
import { Link, useSearchParams } from 'react-router'
import { Banner } from '../../components/Banner'
import { Card } from '../../components/Card'
import { EmptyState } from '../../components/EmptyState'
import { Tabs } from '../../components/Tabs'
import { problemText } from '../../lib/http'
import type { GapReportView } from '../../api'
import { useAllGapReports, useGapReports, useGapStatus } from './queries'
import { ReportTable } from './ReportTable'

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
  return <ReportList q={useAllGapReports(true)} caption="All reports" everyone />
}

/** A list of reports, newest first; everyone adds who sent each. */
function ReportList({ q, caption, everyone }: { q: UseQueryResult<GapReportView[]>; caption: string; everyone?: boolean }) {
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
            <ReportTable reports={list} caption={caption} everyone={everyone} />
          )}
        </section>
      )}
    </>
  )
}
