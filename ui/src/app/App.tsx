import { lazy, Suspense } from 'react'
import { Navigate, useLocation, useParams, useRoutes } from 'react-router'
import { AppShell } from './AppShell'
import { features } from '../features'
import { AppDetail } from '../features/apps/AppDetail'
import { EditingPage } from '../features/editing/EditingPage'
import { Login } from '../features/auth/Login'
import { NewApp } from '../features/apps/NewApp'
import { PlanPage } from '../features/ai/PlanPage'
import { SessionGuard } from './SessionGuard'
import { About } from '../features/settings/About'
import { ConnectionCallback } from '../features/settings/ConnectionCallback'
import { Connections } from '../features/settings/Connections'
import { PlatformAI, PlatformApps, PlatformConnectors, PlatformData, YourAgent } from '../features/settings/Groups'
import { Secrets } from '../features/settings/Secrets'
import { ApiTokens, Settings } from '../features/settings/Settings'
import { AdminPolicy } from '../features/settings/admin/AdminPolicies'
import { Templates } from '../features/templates/Templates'

// Home is the daily brief, so the Apps page is not the first screen: its own chunk.
const Apps = lazy(() => import('../features/apps/Apps').then((m) => ({ default: m.Apps })))

/** A page that moved: goes to its new path, keeping the query (?token=new) and an :id. */
function Moved({ to }: { to: string }) {
  const { search } = useLocation()
  const { id } = useParams()
  return <Navigate to={`${id === undefined ? to : to.replace(':id', encodeURIComponent(id))}${search}`} replace />
}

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
        { path: 'editing/:owner/:name', element: <EditingPage /> },
        { path: 'templates', element: <Templates /> },
        {
          path: 'settings',
          element: <Settings />,
          children: [
            // Settings opens on its first section.
            { index: true, element: <Navigate to="agent" replace /> },
            { path: 'api', element: <ApiTokens /> },
            { path: 'secrets', element: <Secrets /> },
            { path: 'connections', element: <Connections /> },
            { path: 'connections/callback/:slug', element: <ConnectionCallback /> },
            { path: 'agent', element: <YourAgent /> },
            { path: 'ai', element: <PlatformAI /> },
            { path: 'connectors', element: <PlatformConnectors /> },
            { path: 'connectors/policies/:id', element: <AdminPolicy /> },
            { path: 'apps', element: <PlatformApps /> },
            { path: 'data', element: <PlatformData /> },
            // Pages that were merged into the ones above, for old links and bookmarks.
            { path: 'tokens', element: <Moved to="/settings/api" /> },
            { path: 'access', element: <Moved to="/settings/api" /> },
            { path: 'memories', element: <Moved to="/settings/agent" /> },
            { path: 'models', element: <Moved to="/settings/ai" /> },
            { path: 'agents', element: <Moved to="/settings/ai" /> },
            { path: 'policies', element: <Moved to="/settings/connectors" /> },
            { path: 'policies/:id', element: <Moved to="/settings/connectors/policies/:id" /> },
            { path: 'usage', element: <Moved to="/settings/apps" /> },
            { path: 'storage', element: <Moved to="/settings/data" /> },
            { path: 'backups', element: <Moved to="/settings/data" /> },
            { path: 'about', element: <About /> },
          ],
        },
        { path: 'plans/:id', element: <PlanPage /> },
        { path: 'admin/storage', element: <Navigate to="/settings/data" replace /> },
        { path: 'shared', element: <Navigate to="/apps?show=shared" replace /> },
        ...features.flatMap((f) => f.routes),
      ],
    },
  ])
}
