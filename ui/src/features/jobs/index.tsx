import { lazy, Suspense } from 'react'
import type { FeatureModule } from '..'
import { Zap } from 'lucide-react'
import { JobDetail } from './JobDetail'
import { useJobsAttention } from './attention'
import { JobsList } from './JobsList'
import { EditJob, NewJob } from './NewJob'

// A run's page draws it with the chat's reply parts: its own chunk, as the chat's are.
const RunPage = lazy(() => import('./RunPage'))

export const jobsFeature: FeatureModule = {
  id: 'jobs',
  routes: [
    { path: 'jobs', element: <JobsList /> },
    { path: 'jobs/new', element: <NewJob /> },
    { path: 'jobs/:name', element: <JobDetail /> },
    { path: 'jobs/:name/edit', element: <EditJob /> },
    {
      path: 'jobs/:name/runs/:run',
      element: (
        <Suspense fallback={<div className="muted">Loading</div>}>
          <RunPage />
        </Suspense>
      ),
    },
  ],
  // Jobs are shown as Workflows, above Apps, as the Intelligence Hub sidebar has them.
  nav: { to: '/jobs', label: 'Workflows', icon: Zap, first: true },
  useAttention: useJobsAttention,
}
