import type { FeatureModule } from '..'
import { ImportReview } from './ImportReview'
import { InstallWorkflow } from './InstallWorkflow'
import { SharedWorkflows } from './SharedWorkflows'

// Under /workflows, not /jobs: a job's own page is /jobs/<name>, and a job may be called "shared".
export const workflowsFeature: FeatureModule = {
  id: 'workflows',
  routes: [
    { path: 'workflows/shared', element: <SharedWorkflows /> },
    { path: 'workflows/shared/:id', element: <InstallWorkflow /> },
    { path: 'workflows/import', element: <ImportReview /> },
  ],
}
