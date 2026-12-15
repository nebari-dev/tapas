import type { FeatureModule } from '..'
import { Zap } from 'lucide-react'
import { JobDetail } from './JobDetail'
import { useJobsAttention } from './attention'
import { JobsList } from './JobsList'
import { EditJob, NewJob } from './NewJob'
import { SharedWorkflows } from './sharing'

export const jobsFeature: FeatureModule = {
  id: 'jobs',
  routes: [
    { path: 'jobs', element: <JobsList /> },
    { path: 'jobs/new', element: <NewJob /> },
    { path: 'jobs/shared', element: <SharedWorkflows /> },
    { path: 'jobs/:name', element: <JobDetail /> },
    { path: 'jobs/:name/edit', element: <EditJob /> },
  ],
  // Jobs are shown as Workflows, above Apps, as the Intelligence Hub sidebar has them.
  nav: { to: '/jobs', label: 'Workflows', icon: Zap, first: true },
  useAttention: useJobsAttention,
}
