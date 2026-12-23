import { Plus } from 'lucide-react'
import { Link, Navigate, useSearchParams } from 'react-router'
import { Banner } from '../../components/Banner'
import { EmptyState } from '../../components/EmptyState'
import { problemText } from '../../lib/http'
import { SettingsPage } from '../settings/SettingsPage'
import { ADMIN_REPORTS, YOUR_REPORTS } from './BackLink'
import { useGapReports, useUnseenGapUpdates } from './queries'
import { ReportTable } from './ReportTable'

/** A new chat with /report started: people report a gap from the chat, where the agent drafts it. */
const REPORT_IN_CHAT = '/chat?prompt=' + encodeURIComponent('/report ')

/** Settings, Your reports: what the person sent, newest first, with its issue and any news on it. A report opens as a page of its own. */
export function YourReports() {
  const reports = useGapReports()
  const news = new Map((useUnseenGapUpdates().data ?? []).map((r) => [r.id, r.updates]))
  const list = reports.data ?? []
  return (
    <SettingsPage
      label="Your reports"
      intro="The bugs and feature requests you sent to the team."
      actions={
        <Link className="btn" to={REPORT_IN_CHAT}>
          <Plus size={16} aria-hidden="true" />
          Report a gap
        </Link>
      }
    >
      {reports.isError ? (
        <Banner tone="err" title={problemText(reports.error)} />
      ) : reports.isPending ? (
        <div className="muted">Loading</div>
      ) : list.length === 0 ? (
        <EmptyState title="No reports yet" body="Found a bug, or missing something? Tell the team." />
      ) : (
        <ReportTable reports={list} caption="Your reports" news={news} />
      )}
    </SettingsPage>
  )
}

/** /reports, which was a page: the person's own list is in Settings, and everyone's in Admin. */
export function ReportsMoved() {
  const [params] = useSearchParams()
  return <Navigate to={params.get('tab') === 'all' ? ADMIN_REPORTS : YOUR_REPORTS} replace />
}
