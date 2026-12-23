import type { FeatureModule } from '..'
import { ReportChat } from './ReportChat'
import { ReportPage } from './ReportPage'
import { ReportsMoved } from './YourFeedback'
import { useGapsAttention } from './queries'

// Report a gap has no sidebar item and no form: people report from the chat
// (/report, or under a reply), where the agent drafts the report with the MCP
// tool report_gap and the person approves it on a card. These pages show one
// report, linked from the issue, Slack and Needs your attention; the lists are
// in Settings (their own) and in Admin, Feedback (everyone's).
export const gapsFeature: FeatureModule = {
  id: 'gaps',
  routes: [
    { path: 'reports', element: <ReportsMoved /> },
    { path: 'reports/:id', element: <ReportPage /> },
    { path: 'reports/:id/chats/:chat', element: <ReportChat /> },
  ],
  useAttention: useGapsAttention,
}
