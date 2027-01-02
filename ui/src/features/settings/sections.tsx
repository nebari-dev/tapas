import type { ReactNode } from 'react'
import type { Part } from '../../components/Section'
import { useAgentAccess, useServerInfo } from '../../lib/queries'
import { useAgentStatus } from '../ai/ai'
import { useGapsShown, useGapStatus } from '../gaps/queries'
import { YourFeedback } from '../gaps/YourFeedback'
import { About } from './About'
import { AdminAgents } from './admin/AdminAgents'
import { AdminAI } from './admin/AdminAI'
import { AdminApps } from './admin/AdminApps'
import { AdminAudit } from './admin/AdminAudit'
import { AdminConnectors } from './admin/AdminConnectors'
import { AdminGapReports } from './admin/AdminGapReports'
import { AdminLimits } from './admin/AdminLimits'
import { AdminPolicies } from './admin/AdminPolicies'
import { Backups } from './admin/Backups'
import { useIsAdmin, useIsAuditor, useIsReviewer, usePersonMode } from './admin/queries'
import { Storage } from './admin/Storage'
import { Usage } from './admin/Usage'
import { AgentAccess } from './AgentAccess'
import { AgentSettings } from './AgentSettings'
import { ApiTokens, Deploy } from './ApiTokens'
import { Connections } from './Connections'
import { Notifications } from './Notifications'
import { Secrets } from './Secrets'

/** One place in Settings or in Admin: its last path segment, its name and icon, and its page. */
export interface Place {
  slug: string
  label: string
  icon: Part
  element: ReactNode
  /** Extra words the command palette finds it by. */
  keywords?: string[]
  /** What to say in its place where the platform does not have it. */
  off?: { title: string; body: string }
}

/**
 * Settings, which is a person's own: one entry each, in the order the dialog
 * lists them. What everyone uses comes first, then what people who build
 * apps and workflows need, then what developers need, then what they told the
 * team, and About last.
 */
export const SETTINGS: Place[] = [
  { slug: 'connections', label: 'Connected accounts', icon: 'connectors', element: <Connections />, keywords: ['connectors', 'slack', 'github', 'sign in'] },
  { slug: 'notifications', label: 'Notifications', icon: 'notify', element: <Notifications />, keywords: ['email', 'mail', 'unsubscribe', 'slack'] },
  {
    slug: 'model',
    label: 'Model',
    icon: 'ai',
    element: <AgentSettings />,
    keywords: ['agent', 'key', 'ai'],
    off: { title: 'No model to set', body: 'You cannot use the coding agent on this platform.' },
  },
  {
    slug: 'acting-for-you',
    label: 'Acting for you',
    icon: 'trust',
    element: <AgentAccess />,
    keywords: ['agent access', 'ai access', 'turn off'],
    off: { title: 'Not turned on', body: 'Agents do not act for people on this platform.' },
  },
  { slug: 'secrets', label: 'Secrets', icon: 'secrets', element: <Secrets />, keywords: ['password', 'environment', 'variable', 'key'] },
  { slug: 'deploy', label: 'Deploy from your computer', icon: 'start', element: <Deploy />, keywords: ['coding agent', 'cli', 'laptop'] },
  { slug: 'tokens', label: 'API tokens', icon: 'tokens', element: <ApiTokens />, keywords: ['api', 'key', 'ci', 'script'] },
  {
    slug: 'feedback',
    label: 'Your feedback',
    icon: 'feedback',
    element: <YourFeedback />,
    keywords: ['your reports', 'report a gap', 'bug', 'feature request'],
    off: { title: 'Not turned on', body: 'Report a gap is not turned on for this platform.' },
  },
  { slug: 'about', label: 'About', icon: 'about', element: <About />, keywords: ['version', 'build'] },
]

/**
 * Admin, which is the platform's and for platform admins: one tab each. What
 * an install needs set up comes first (Models, Connectors), then the rules on
 * them (Policies, Agents, Limits), then what is happening (Usage, All apps,
 * Audit, Feedback), then the data (Storage, Backups).
 */
export const ADMIN: Place[] = [
  { slug: 'models', label: 'Models', icon: 'ai', element: <AdminAI />, keywords: ['ai', 'provider', 'key'] },
  { slug: 'connectors', label: 'Connectors', icon: 'connectors', element: <AdminConnectors />, keywords: ['mcp', 'oauth', 'services'] },
  { slug: 'policies', label: 'Policies', icon: 'policies', element: <AdminPolicies />, keywords: ['rules', 'rego', 'deny', 'approval'] },
  { slug: 'agents', label: 'Agents', icon: 'trust', element: <AdminAgents />, keywords: ['trusted', 'agent access', 'ai access'] },
  { slug: 'limits', label: 'Limits', icon: 'limits', element: <AdminLimits />, keywords: ['spend', 'budget'] },
  { slug: 'usage', label: 'Usage', icon: 'usage', element: <Usage />, keywords: ['hours', 'people'] },
  { slug: 'apps', label: 'All apps', icon: 'apps', element: <AdminApps />, keywords: ['everyone', 'stop', 'start'] },
  { slug: 'audit', label: 'Audit', icon: 'evidence', element: <AdminAudit /> },
  { slug: 'feedback', label: 'Feedback', icon: 'feedback', element: <AdminGapReports />, keywords: ['gap reports', 'bug', 'feature request', 'report a gap'] },
  { slug: 'storage', label: 'Storage', icon: 'storage', element: <Storage />, keywords: ['files', 'disk', 'volumes'] },
  { slug: 'backups', label: 'Backups', icon: 'backups', element: <Backups />, keywords: ['restore', 'database'] },
]

/**
 * The Settings entries this person has. Model needs coding agents on the
 * platform, Acting for you its platform switch and Your feedback Report a gap: each is listed only
 * where its page has something to show.
 */
export function useSettingsPlaces(): { places: Place[]; pending: string[] } {
  const status = useAgentStatus()
  const access = useAgentAccess()
  const gaps = useGapStatus()
  const has: Record<string, boolean> = { model: status.data?.available === true, 'acting-for-you': access.data?.enabled === true, feedback: gaps.data?.enabled === true }
  return {
    places: SETTINGS.filter((p) => has[p.slug] ?? true),
    // Not answered yet: too early to say an entry is not here.
    pending: [...(status.isPending ? ['model'] : []), ...(access.isPending ? ['acting-for-you'] : []), ...(gaps.isPending ? ['feedback'] : [])],
  }
}

/**
 * The Admin tabs this person has. Limits are per person, so the tab shows
 * only in person mode; Audit only while the server has its page on (GET
 * /api/info audit); Feedback only while Report a gap is on. Of someone who is
 * not a platform admin, one the audit route admits (GET /api/audit/access) has
 * Audit, and a reviewer of gap reports has Feedback; anyone else has none.
 */
export function useAdminPlaces(): Place[] {
  const person = usePersonMode()
  const audit = useServerInfo().data?.audit === true
  const gaps = useGapsShown()
  const admin = useIsAdmin()
  const auditor = useIsAuditor()
  const reviewer = useIsReviewer()
  if (!admin) return ADMIN.filter((p) => (p.slug === 'audit' && auditor && audit) || (p.slug === 'feedback' && reviewer))
  return ADMIN.filter((p) => (p.slug !== 'limits' || person) && (p.slug !== 'audit' || audit) && (p.slug !== 'feedback' || gaps))
}

/** Whether a path opens the Settings dialog: /settings, one of its entries, or a report (or its chat) under Your feedback. The page a connector's vendor returns to is a page of its own. */
export function isSettingsPath(pathname: string): boolean {
  const [, first, slug, ...rest] = pathname.replace(/\/+$/, '').split('/')
  if (first !== 'settings') return false
  if (rest.length > 0) return slug === 'feedback' && (rest.length === 1 || (rest.length === 3 && rest[1] === 'chats'))
  return slug === undefined || SETTINGS.some((p) => p.slug === slug)
}
