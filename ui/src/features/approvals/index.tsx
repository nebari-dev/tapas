import { Activity as ActivityIcon } from 'lucide-react'
import { Navigate } from 'react-router'
import type { FeatureModule } from '..'
import { Activity } from '../activity/Activity'
import { useQuestionCount } from '../questions/queries'
import { ApprovalPage } from './ApprovalPage'
import { usePendingCount } from './queries'
import { RequestPage } from './RequestPage'

/** How many things wait on the person: plans to decide and questions to answer. */
function useWaitingCount(): number {
  return usePendingCount() + useQuestionCount()
}

// Approvals live on the Activity page, at the top; /approvals still leads there.
export const approvalsFeature: FeatureModule = {
  id: 'approvals',
  routes: [
    { path: 'activity', element: <Activity /> },
    { path: 'approvals', element: <Navigate to="/activity" replace /> },
    { path: 'approvals/requests/:id', element: <RequestPage /> },
    { path: 'approvals/:id', element: <ApprovalPage /> },
  ],
  nav: { to: '/activity', label: 'Activity', icon: ActivityIcon, useCount: useWaitingCount },
}
