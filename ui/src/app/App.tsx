import { lazy, Suspense, useRef } from 'react'
import { matchRoutes, Navigate, useLocation, useNavigate, useParams, useRoutes, type Location, type RouteObject } from 'react-router'
import { AppShell } from './AppShell'
import { features } from '../features'
import { AppDetail } from '../features/apps/AppDetail'
import { EditingPage } from '../features/editing/EditingPage'
import { Login } from '../features/auth/Login'
import { NewApp } from '../features/apps/NewApp'
import { NotFound } from './NotFound'
import { usePageViews } from './pageViews'
import { PlanPage } from '../features/ai/PlanPage'
import { SessionGuard } from './SessionGuard'
import { ConnectionCallback } from '../features/settings/ConnectionCallback'
import { SettingsDialog } from '../features/settings/SettingsDialog'
import { ReportChat } from '../features/gaps/ReportChat'
import { ReportPage } from '../features/gaps/ReportPage'
import { ADMIN, isSettingsPath, SETTINGS } from '../features/settings/sections'
import { Admin } from '../features/settings/admin/Admin'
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

/**
 * Settings pages of earlier releases, and where each is now. A person's own
 * settings are entries of the Settings dialog; the platform's are tabs of
 * Admin; Memories is a tab of Knowledge. Old links and bookmarks keep working.
 */
const MOVED: [from: string, to: string][] = [
  ['new', '/chat'],
  ['settings/agent', '/knowledge/memories'],
  ['settings/memories', '/knowledge/memories'],
  ['settings/api', '/settings/tokens'],
  ['settings/access', '/settings/tokens'],
  ['settings/ai', '/admin/models'],
  ['settings/models', '/admin/models'],
  ['settings/agents', '/admin/agents'],
  ['settings/connectors', '/admin/connectors'],
  ['settings/connectors/policies/:id', '/admin/policies/:id'],
  ['settings/policies', '/admin/policies'],
  ['settings/policies/:id', '/admin/policies/:id'],
  ['settings/apps', '/admin/apps'],
  ['settings/usage', '/admin/usage'],
  ['settings/data', '/admin/storage'],
  ['settings/storage', '/admin/storage'],
  ['settings/backups', '/admin/backups'],
]

const ROUTES: RouteObject[] = [
  { path: 'login', element: <Login /> },
  {
    element: <AppShell />,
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
        path: 'admin',
        element: <Admin />,
        children: [
          // Admin opens on its first tab.
          { index: true, element: <Navigate to={ADMIN[0].slug} replace /> },
          ...ADMIN.map((t) => ({ path: t.slug, element: t.element })),
          { path: 'policies/:id', element: <AdminPolicy /> },
          { path: 'feedback/:id', element: <ReportPage at="admin" /> },
          { path: 'feedback/:id/chats/:chat', element: <ReportChat at="admin" /> },
        ],
      },
      // The page a connector's vendor sends the browser back to. Its address is registered with each vendor, so it stays under /settings.
      {
        path: 'settings/connections/callback/:slug',
        element: (
          <>
            <h1>Connecting an account</h1>
            <ConnectionCallback />
          </>
        ),
      },
      ...MOVED.map(([path, to]) => ({ path, element: <Moved to={to} /> })),
      { path: 'plans/:id', element: <PlanPage /> },
      { path: 'shared', element: <Navigate to="/apps?show=shared" replace /> },
      ...features.flatMap((f) => f.routes),
      { path: '*', element: <NotFound /> },
    ],
  },
]

/** Every address by its pattern: the routes, and the Settings dialog's own, which are not routes. */
const PAGES: RouteObject[] = [
  ...['settings', ...SETTINGS.map((s) => `settings/${s.slug}`), 'settings/feedback/:id', 'settings/feedback/:id/chats/:chat'].map((path) => ({ path })),
  ...ROUTES,
]

/** The page an address is, without what names an app, a person or a chat: /apps/sales is /apps/:name. */
export function pageOf(pathname: string): string {
  const parts = (matchRoutes(PAGES, pathname) ?? []).flatMap((m) => m.route.path ?? [])
  return `/${parts.join('/')}`
}

/** Home, for the page under Settings when Settings was opened by its address. */
const HOME: Location = { pathname: '/', search: '', hash: '', state: null, key: 'home' }

export function AppRoutes() {
  const location = useLocation()
  const navigate = useNavigate()
  usePageViews(pageOf)
  // Settings is a dialog over a page, not a page: the routes below draw the
  // last page that was not under /settings, and the dialog is drawn over it.
  const settings = isSettingsPath(location.pathname)
  const under = useRef<Location>(undefined)
  // /reports only leads on to Settings: drawn under it, it would open Settings again.
  if (!/^\/(settings|reports\/?$)/.test(location.pathname)) under.current = location
  const behind = under.current ?? HOME
  const page = useRoutes(ROUTES, settings ? behind : location)
  return (
    <>
      {/* Outside the routes, so it sees the address in the bar (a Settings entry) and comes back to it after sign-in. */}
      {location.pathname !== '/login' && <SessionGuard />}
      {page}
      {settings && <SettingsDialog onClose={() => navigate(behind)} />}
    </>
  )
}
