import { MessageSquareWarning } from 'lucide-react'
import type { FeatureModule } from '..'
import { ReportChat } from './ReportChat'
import { ReportGap } from './ReportGap'
import { ReportPage } from './ReportPage'
import { Reports } from './Reports'
import { useGapsAttention, useGapsShown, useUnseenCount } from './queries'

export const gapsFeature: FeatureModule = {
  id: 'gaps',
  routes: [
    // /report is the link people share or pin; ?kind=bug or ?kind=feature opens that path.
    { path: 'report', element: <ReportGap /> },
    { path: 'reports', element: <Reports /> },
    { path: 'reports/:id', element: <ReportPage /> },
    { path: 'reports/:id/chats/:chat', element: <ReportChat /> },
  ],
  nav: { to: '/report', label: 'Report a gap', icon: MessageSquareWarning, useShown: useGapsShown, useCount: useUnseenCount },
  useAttention: useGapsAttention,
}
