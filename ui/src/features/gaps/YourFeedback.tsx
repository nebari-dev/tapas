import { Plus } from 'lucide-react'
import { Link, Navigate, Route, Routes, useSearchParams } from 'react-router'
import { Banner } from '../../components/Banner'
import { EmptyState } from '../../components/EmptyState'
import { problemText } from '../../lib/http'
import { SettingsPage } from '../settings/SettingsPage'
import { ADMIN_REPORTS, YOUR_FEEDBACK } from './BackLink'
import { useGapReports, useUnseenGapUpdates } from './queries'
import { ReportChat } from './ReportChat'
import { ReportPage } from './ReportPage'
import { ReportTable } from './ReportTable'

/** A new chat with /report started: people report a gap from the chat, where the agent drafts it. */
const REPORT_IN_CHAT = '/chat?prompt=' + encodeURIComponent('/report ')

/** Settings, Your feedback: the list, or the report or chat its address names. The dialog is outside the app's routes, so it has its own. */
export function YourFeedback() {
  return (
    <Routes>
      <Route path={YOUR_FEEDBACK} element={<List />} />
      <Route path={`${YOUR_FEEDBACK}/:id`} element={<ReportPage at="settings" />} />
      <Route path={`${YOUR_FEEDBACK}/:id/chats/:chat`} element={<ReportChat at="settings" />} />
    </Routes>
  )
}

/** What the person sent, newest first, with its issue and any news on it. */
function List() {
  const reports = useGapReports()
  const news = new Map((useUnseenGapUpdates().data ?? []).map((r) => [r.id, r.updates]))
  const list = reports.data ?? []
  return (
    <SettingsPage
      label="Your feedback"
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
        <EmptyState title="No feedback yet" body="Found a bug, or missing something? Tell the team." />
      ) : (
        <ReportTable reports={list} caption="Your feedback" news={news} />
      )}
    </SettingsPage>
  )
}

/** /reports, which was a page: the person's own list is in Settings, and everyone's in Admin. */
export function ReportsMoved() {
  const [params] = useSearchParams()
  return <Navigate to={params.get('tab') === 'all' ? ADMIN_REPORTS : YOUR_FEEDBACK} replace />
}
