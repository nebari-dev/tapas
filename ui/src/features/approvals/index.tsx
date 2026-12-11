import { ShieldCheck } from 'lucide-react'
import type { FeatureModule } from '..'
import { ApprovalPage } from './ApprovalPage'
import { Approvals } from './Approvals'
import { usePendingCount } from './queries'
import { RequestPage } from './RequestPage'

export const approvalsFeature: FeatureModule = {
  id: 'approvals',
  routes: [
    { path: 'approvals', element: <Approvals /> },
    { path: 'approvals/requests/:id', element: <RequestPage /> },
    { path: 'approvals/:id', element: <ApprovalPage /> },
  ],
  nav: { to: '/approvals', label: 'Approvals', icon: ShieldCheck, useCount: usePendingCount },
}
