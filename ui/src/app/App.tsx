import { lazy, Suspense } from 'react'
import { Navigate, useRoutes } from 'react-router'
import { AppShell } from './AppShell'
import { features } from '../features'
import { AppDetail } from '../features/apps/AppDetail'
import { Login } from '../features/auth/Login'
import { NewApp } from '../features/apps/NewApp'
import { PlanPage } from '../features/ai/PlanPage'
import { SessionGuard } from './SessionGuard'
import { About } from '../features/settings/About'
import { ConnectionCallback } from '../features/settings/ConnectionCallback'
import { Connections } from '../features/settings/Connections'
import { Memories } from '../features/settings/Memories'
import { Secrets } from '../features/settings/Secrets'
import { ApiTokens, Settings } from '../features/settings/Settings'
import { AdminAI } from '../features/settings/admin/AdminAI'
import { AdminAgents } from '../features/settings/admin/AdminAgents'
import { AdminApps } from '../features/settings/admin/AdminApps'
import { AdminConnectors } from '../features/settings/admin/AdminConnectors'
import { AdminPolicies, AdminPolicy } from '../features/settings/admin/AdminPolicies'
import { Backups } from '../features/settings/admin/Backups'
import { Storage } from '../features/settings/admin/Storage'
import { Usage } from '../features/settings/admin/Usage'
import { Templates } from '../features/templates/Templates'

// Home is the daily brief, so the Apps page is not the first screen: its own chunk.
const Apps = lazy(() => import('../features/apps/Apps').then((m) => ({ default: m.Apps })))

export function AppRoutes() {
  return useRoutes([
    { path: 'login', element: <Login /> },
    {
      element: (
        <>
          <SessionGuard />
          <AppShell />
        </>
      ),
      children: [
        {
          path: 'apps',
          element: (
            <Suspense fallback={null}>
              <Apps />
            </Suspense>
          ),
        },
        { path: 'apps/new', element: <NewApp /> },
        { path: 'apps/:name', element: <AppDetail /> },
        { path: 'templates', element: <Templates /> },
        {
          path: 'settings',
          element: <Settings />,
          children: [
            // Settings opens on its first section.
            { index: true, element: <Navigate to="tokens" replace /> },
            { path: 'tokens', element: <ApiTokens /> },
            { path: 'secrets', element: <Secrets /> },
            { path: 'connections', element: <Connections /> },
            { path: 'connections/callback/:slug', element: <ConnectionCallback /> },
            { path: 'memories', element: <Memories /> },
            { path: 'models', element: <AdminAI /> },
            // The page was Settings > AI before it held the chat's models.
            { path: 'ai', element: <Navigate to="/settings/models" replace /> },
            { path: 'connectors', element: <AdminConnectors /> },
            { path: 'policies', element: <AdminPolicies /> },
            { path: 'policies/:id', element: <AdminPolicy /> },
            { path: 'agents', element: <AdminAgents /> },
            { path: 'apps', element: <AdminApps /> },
            { path: 'usage', element: <Usage /> },
            { path: 'storage', element: <Storage /> },
            { path: 'backups', element: <Backups /> },
            { path: 'about', element: <About /> },
          ],
        },
        { path: 'plans/:id', element: <PlanPage /> },
        { path: 'admin/storage', element: <Navigate to="/settings/storage" replace /> },
        { path: 'shared', element: <Navigate to="/apps?show=shared" replace /> },
        ...features.flatMap((f) => f.routes),
      ],
    },
  ])
}
