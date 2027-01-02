import { useInfiniteQuery, useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import {
  startWorkspace,
  adminBackUpEverythingNow,
  adminGetAiSettings,
  adminGetAgentSettings,
  adminGetAgentAccess,
  adminRevokeAgentAccess,
  adminAllowAgentAccess,
  adminSetAgentSettings,
  adminListProviderModels,
  adminResetAiModels,
  adminResetAiSettings,
  adminSetAiModels,
  adminSetAiSettings,
  adminBackUpNow,
  adminConnectorCatalog,
  adminConnectorPolicies,
  adminTryConnectorPolicy,
  adminCreateConnector,
  adminDeleteConnector,
  adminListConnectors,
  adminAddSharedKey,
  adminConfirmSharedConnection,
  adminConnectSharedConnection,
  adminDeleteSharedConnection,
  adminRefreshConnectorTools,
  adminRenewSharedKey,
  adminSetSharedGroups,
  adminUpdateConnector,
  adminListApps,
  adminListBackups,
  adminListRestores,
  adminPreviewRestore,
  adminReleaseRestore,
  adminRestore,
  adminRestoreNow,
  adminUsage,
  createJob,
  deleteWorkspace,
  stopWorkspace,
  adminListAiLimits,
  getAuditAccess,
  listAuditEvents,
  adminSetAiLimitDefault,
  adminSetAiLimitGroup,
  adminSetAiLimitPerson,
  adminDeleteAiLimitDefault,
  adminDeleteAiLimitGroup,
  adminDeleteAiLimitPerson,
  type AdminSetAiModelsData,
  type AdminSetAiSettingsData,
  type ConnectorInput,
  type SharedConnectInput,
  type SharedKeyInput,
  type PolicyTry,
  type RestoreScope,
  type RunRequestBody,
} from '../../../api'
import { POLL_MS, SHARED_KEY, useMe, useServerInfo } from '../../../lib/queries'
import type { LimitValue } from '../../ai/limits'
import { useGapStatus } from '../../gaps/queries'

const keys = {
  apps: ['admin', 'apps'] as const,
  usage: (by: string, days: number) => ['admin', 'usage', by, days] as const,
  backups: ['admin', 'backups'] as const,
  restores: ['admin', 'restores'] as const,
  ai: ['admin', 'ai'] as const,
  limits: ['admin', 'ai', 'limits'] as const,
  aiModels: ['admin', 'ai', 'models'] as const,
  agents: ['admin', 'agents'] as const,
  agentAccessOf: (name: string) => ['admin', 'agent-access', name] as const,
  connectors: ['admin', 'connectors'] as const,
  catalog: ['admin', 'connectors', 'catalog'] as const,
  policies: ['admin', 'connector-policies'] as const,
  audit: (q: AuditQuery) => ['admin', 'audit', q] as const,
  auditAccess: ['admin', 'audit-access'] as const,
}

/** Whether the signed-in person is a platform admin (GET /api/me roles). */
export function useIsAdmin(): boolean {
  return !!useMe().data?.roles?.includes('platform-admin')
}

/** Every person's apps; polled while any is changing. */
export function useAdminApps() {
  return useQuery({
    queryKey: keys.apps,
    queryFn: async () => (await adminListApps({ throwOnError: true })).data.items ?? [],
    refetchInterval: (q) => (q.state.data?.some((a) => ['Starting', 'Pending', 'Stopping'].includes(a.app.phase)) ? POLL_MS : false),
  })
}

type OwnedApp = { name: string; owner: string }

/** A change to someone else's app; the lists that show it, All apps and the shared apps, are asked again. */
function useOthersAppChange<T>(fn: (app: OwnedApp) => Promise<T>) {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: fn,
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: keys.apps })
      void qc.invalidateQueries({ queryKey: SHARED_KEY })
    },
  })
}

/** Stop someone's app; the owner is told an admin stopped it. */
export function useAdminStop() {
  return useOthersAppChange(async ({ name, owner }) => (await stopWorkspace({ path: { name }, query: { owner }, throwOnError: true })).data)
}

export function useAdminStart() {
  return useOthersAppChange(async ({ name, owner }) => (await startWorkspace({ path: { name }, query: { owner }, throwOnError: true })).data)
}

/** Delete someone's app; it goes for its owner and everyone it is shared with. */
export function useAdminDelete() {
  return useOthersAppChange(async ({ name, owner }) => {
    await deleteWorkspace({ path: { name }, query: { owner }, throwOnError: true })
  })
}

export function useUsage(by: 'person' | 'group', days: number) {
  return useQuery({
    queryKey: keys.usage(by, days),
    queryFn: async () => (await adminUsage({ query: { by, days }, throwOnError: true })).data,
  })
}

/** Whether a run of the backup or restore job has not ended yet. */
export function runGoing(outcome?: string): boolean {
  return outcome === '' || outcome === 'Running'
}

/** The Backups page; polled while a full backup or a restore runs. */
export function useBackups() {
  return useQuery({
    queryKey: keys.backups,
    queryFn: async () => (await adminListBackups({ throwOnError: true })).data,
    refetchInterval: (q) => {
      const b = q.state.data?.bucket
      return b && (runGoing(b.lastRun?.outcome) || runGoing(b.lastRestore?.outcome)) ? POLL_MS : false
    },
  })
}

/** Run the backup job now: one full backup of the database, every home folder and every shared folder. */
export function useBackUpEverythingNow() {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: async () => (await adminBackUpEverythingNow({ body: {}, throwOnError: true })).data,
    onSuccess: () => void qc.invalidateQueries({ queryKey: keys.backups }),
  })
}

/** Run the restore job now: one full backup, for everyone or one person. */
export function useRestoreNow() {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: async (body: RunRequestBody) => (await adminRestoreNow({ body, throwOnError: true })).data,
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: keys.backups })
      void qc.invalidateQueries({ queryKey: keys.restores })
    },
  })
}

/**
 * Set up backups: the backup job (every night at 01:00 in this browser's
 * time zone) and the restore job, made through the ordinary jobs API as New
 * job makes any job, from the built-in template "backup".
 */
export function useSetUpBackups() {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: async () => {
      const timeZone = Intl.DateTimeFormat().resolvedOptions().timeZone || 'UTC'
      await createJob({
        body: { displayName: 'Backup', template: 'backup', engine: 'command', command: '/javo backup run', schedule: { cron: '0 1 * * *', timeZone } },
        throwOnError: true,
      })
      await createJob({
        body: {
          displayName: 'Restore',
          template: 'backup',
          engine: 'command',
          command: '/javo backup restore-run',
          parameters: [
            { name: 'from', type: 'string', default: '' },
            { name: 'person', type: 'string', default: '' },
            { name: 'mode', type: 'string', default: 'replace' },
          ],
        },
        throwOnError: true,
      })
    },
    onSettled: () => void qc.invalidateQueries({ queryKey: keys.backups }),
  })
}

export function useBackUpNow() {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: async () => (await adminBackUpNow({ throwOnError: true })).data,
    onSuccess: () => void qc.invalidateQueries({ queryKey: keys.backups }),
  })
}

/** What restoring apps from a backup would do; changes nothing. */
export function useRestorePreview() {
  return useMutation({
    mutationFn: async ({ name, scope }: { name: string; scope: RestoreScope }) =>
      (await adminPreviewRestore({ path: { name }, body: scope, throwOnError: true })).data.rows ?? [],
  })
}

/** Bring back the apps the preview says come back; they wait for a release. */
export function useRestore() {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: async ({ name, scope }: { name: string; scope: RestoreScope }) =>
      (await adminRestore({ path: { name }, body: scope, throwOnError: true })).data.rows ?? [],
    onSuccess: () => void qc.invalidateQueries({ queryKey: keys.restores }),
  })
}

/** Restores whose apps wait for a release; polled while some are scheduled. */
export function useRestores() {
  return useQuery({
    queryKey: keys.restores,
    queryFn: async () => (await adminListRestores({ throwOnError: true })).data.items ?? [],
    refetchInterval: (q) => (q.state.data?.some((r) => r.scheduled > 0) ? POLL_MS : false),
  })
}

export function useRelease() {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: async ({ name, mode, perMinute }: { name: string; mode: 'start' | 'stopped'; perMinute?: number }) =>
      (await adminReleaseRestore({ path: { name }, body: mode === 'start' ? { mode, perMinute } : { mode }, throwOnError: true })).data,
    onSuccess: () => void qc.invalidateQueries({ queryKey: keys.restores }),
  })
}

/** The AI settings in force; asked only for a platform admin. */
/** Whether owners may let their coding agents act without asking. */
export function useAgentSettings(enabled: boolean) {
  return useQuery({ queryKey: keys.agents, enabled, queryFn: async () => (await adminGetAgentSettings({ throwOnError: true })).data })
}

/** Allow or refuse it; refusing ends it on every agent at once, so the apps are asked again. */
export function useSetAgentSettings() {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: async (allowTrusted: boolean) => (await adminSetAgentSettings({ body: { allowTrusted }, throwOnError: true })).data,
    onSuccess: (s) => {
      qc.setQueryData(keys.agents, s)
      void qc.invalidateQueries({ queryKey: ['workspaces'] })
    },
  })
}

export function useAISettings(enabled: boolean) {
  return useQuery({ queryKey: keys.ai, enabled, queryFn: async () => (await adminGetAiSettings({ throwOnError: true })).data })
}

/** Whether model calls are made as each person (ai.identity: person), as the admin's AI settings say. False until known, and for anyone but an admin. */
export function usePersonMode(): boolean {
  return useAISettings(useIsAdmin()).data?.identity === 'person'
}

/** Every spending limit set in the pack. The pack answers 403 to an admin without its limits rights. */
export function useAdminLimits(enabled: boolean) {
  return useQuery({ queryKey: keys.limits, enabled, queryFn: async () => (await adminListAiLimits({ throwOnError: true })).data })
}

/** Whose limit a change is for. A person is named by their `sub`; name is kept by the pack for display. */
export type LimitTarget = { kind: 'default' } | { kind: 'group'; group: string } | { kind: 'person'; subject: string; name?: string }

/** Set a limit (null: an entry that says "no limit"). Tapas stores none: the pack does, with the admin's own rights there. */
export function useSaveLimit() {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: async ({ target, limit }: { target: LimitTarget; limit: LimitValue }) => {
      if (target.kind === 'default') return adminSetAiLimitDefault({ body: { limit }, throwOnError: true })
      if (target.kind === 'group') return adminSetAiLimitGroup({ body: { group: target.group, limit }, throwOnError: true })
      return adminSetAiLimitPerson({ body: { subject: target.subject, limit, ...(target.name ? { name: target.name } : {}) }, throwOnError: true })
    },
    onSuccess: () => qc.invalidateQueries({ queryKey: keys.limits }),
  })
}

/** Remove a limit entry, so the next rule applies: a person's groups, then the default, then no limit. */
export function useRemoveLimit() {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: async (target: LimitTarget) => {
      if (target.kind === 'default') return adminDeleteAiLimitDefault({ throwOnError: true })
      if (target.kind === 'group') return adminDeleteAiLimitGroup({ query: { group: target.group }, throwOnError: true })
      return adminDeleteAiLimitPerson({ query: { subject: target.subject }, throwOnError: true })
    },
    onSuccess: () => qc.invalidateQueries({ queryKey: keys.limits }),
  })
}

/**
 * Save or reset the AI settings. Every AI answer and the coding agents'
 * model follow at once, so what the UI knows of them is asked again.
 */
export function useSaveAISettings() {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: async (body: AdminSetAiSettingsData['body']) => (await adminSetAiSettings({ body, throwOnError: true })).data,
    onSuccess: (s) => {
      qc.setQueryData(keys.ai, s)
      void qc.invalidateQueries({ queryKey: ['ai'] })
    },
  })
}

export function useResetAISettings() {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: async () => {
      await adminResetAiSettings({ throwOnError: true })
    },
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: keys.ai })
      void qc.invalidateQueries({ queryKey: ['ai'] })
    },
  })
}

/** The models the provider in force lists, with its word on which take images. */
export function useProviderModels(enabled: boolean) {
  return useQuery({
    queryKey: keys.aiModels,
    enabled,
    staleTime: 5 * 60_000,
    queryFn: async () => (await adminListProviderModels({ throwOnError: true })).data,
  })
}

/** Saves the chat's and the coding agents' models in place of the platform config's. */
export function useSaveAIModels() {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: async (body: AdminSetAiModelsData['body']) => (await adminSetAiModels({ body, throwOnError: true })).data,
    onSuccess: (s) => {
      qc.setQueryData(keys.ai, s)
      void qc.invalidateQueries({ queryKey: ['ai'] })
    },
  })
}

/** Goes back to the platform config's models. */
export function useResetAIModels() {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: async () => {
      await adminResetAiModels({ throwOnError: true })
    },
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: keys.ai })
      void qc.invalidateQueries({ queryKey: ['ai'] })
    },
  })
}

/** One person's agent access, by their identity name; nothing is asked for an empty name. */
export function useAgentAccessOf(name: string) {
  return useQuery({
    queryKey: keys.agentAccessOf(name),
    enabled: name !== '',
    retry: false,
    queryFn: async () => (await adminGetAgentAccess({ path: { name }, throwOnError: true })).data,
  })
}

/** Revoke a person's agent access and block it until an admin allows it again; the state is read again after. */
export function useRevokeAgentAccessFor() {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: async (name: string) => {
      await adminRevokeAgentAccess({ path: { name }, throwOnError: true })
    },
    onSuccess: (_, name) => qc.invalidateQueries({ queryKey: keys.agentAccessOf(name) }),
  })
}

/** Clear the block, so the person's next sign-in collects a token again; the state is read again after. */
export function useAllowAgentAccessFor() {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: async (name: string) => {
      await adminAllowAgentAccess({ path: { name }, throwOnError: true })
    },
    onSuccess: (_, name) => qc.invalidateQueries({ queryKey: keys.agentAccessOf(name) }),
  })
}
/** Every connector; asked only for a platform admin. */
export function useConnectors(enabled: boolean) {
  return useQuery({
    queryKey: keys.connectors,
    enabled,
    queryFn: async () => (await adminListConnectors({ throwOnError: true })).data.items ?? [],
  })
}

/** The built-in catalogue an admin adds connectors from. */
export function useConnectorCatalog(enabled: boolean) {
  return useQuery({
    queryKey: keys.catalog,
    enabled,
    queryFn: async () => {
      const d = (await adminConnectorCatalog({ throwOnError: true })).data
      return { items: d.items ?? [], redirectUriPrefix: d.redirectUriPrefix ?? '' }
    },
  })
}

export function useCreateConnector() {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: async (body: ConnectorInput) => (await adminCreateConnector({ body, throwOnError: true })).data,
    onSuccess: () => void qc.invalidateQueries({ queryKey: keys.connectors }),
  })
}

/**
 * Change a connector. body.rev is the rev it was read at; a 409 means someone
 * saved it first (or connectors were turned off), so the list is asked again
 * either way.
 */
export function useUpdateConnector() {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: async ({ id, body }: { id: string; body: ConnectorInput }) => (await adminUpdateConnector({ path: { id }, body, throwOnError: true })).data,
    onSettled: () => void qc.invalidateQueries({ queryKey: keys.connectors }),
  })
}

/** Remove a connector; everyone's connection to it goes with it. */
export function useDeleteConnector() {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: async (id: string) => {
      await adminDeleteConnector({ path: { id }, throwOnError: true })
    },
    onSuccess: () => void qc.invalidateQueries({ queryKey: keys.connectors }),
  })
}

/**
 * Read a connector's tool list from its server again. The answer is the
 * connector at its new rev; the list is left alone so an open form is not
 * made again from it, losing what was typed.
 */
export function useRefreshConnectorTools() {
  return useMutation({
    mutationFn: async (id: string) => (await adminRefreshConnectorTools({ path: { id }, throwOnError: true })).data,
  })
}

/** Start an admin's sign-in to a shared account, a new one or one to connect again: answers the vendor's sign-in address to send the browser to. */
export function useConnectShared() {
  return useMutation({
    mutationFn: async ({ id, body }: { id: string; body: SharedConnectInput }) =>
      (await adminConnectSharedConnection({ path: { id }, body, throwOnError: true })).data.authorizeUrl,
  })
}

/** A change to a connector's shared accounts. They have no rev: the list is asked again. */
function useSharedChange<T, R>(fn: (v: T) => Promise<R>) {
  const qc = useQueryClient()
  return useMutation({ mutationFn: fn, onSettled: () => void qc.invalidateQueries({ queryKey: keys.connectors }) })
}

/** Names one shared account of a connector. */
type OneShared = { id: string; shared: string }

/** Add a shared account by its key. */
export const useAddSharedKey = () => useSharedChange(({ id, body }: { id: string; body: SharedKeyInput }) => adminAddSharedKey({ path: { id }, body, throwOnError: true }))

/** Confirm that a shared account, as the admin saw it at rev, is the right one, so people can use it. */
export const useConfirmShared = () => 
  useSharedChange(({ rev, ...path }: OneShared & { rev: string }) => adminConfirmSharedConnection({ path, body: { rev }, throwOnError: true }))

/** Change who may use a shared account. */
export const useSetSharedGroups = () =>
  useSharedChange(({ groups, ...path }: OneShared & { groups: string[] }) => adminSetSharedGroups({ path, body: { groups }, throwOnError: true }))

/** Give a new key of the same shared account, which then needs confirming again. */
export const useRenewSharedKey = () =>
  useSharedChange(({ key, ...path }: OneShared & { key: string }) => adminRenewSharedKey({ path, body: { key, sameAccount: true }, throwOnError: true }))

/** Remove a shared account: answers how the access at the service ended. */
export const useDeleteShared = () => useSharedChange(async (path: OneShared) => (await adminDeleteSharedConnection({ path, throwOnError: true })).data)

/** Ask for the connector list again, such as after a form that refreshed tools closes. */
export function useReloadConnectors() {
  const qc = useQueryClient()
  return () => void qc.invalidateQueries({ queryKey: keys.connectors })
}

/** The connector policy rules the gateway has loaded; asked again every minute, as a ConfigMap change reaches the gateway in about one. */
export function useConnectorPolicies(enabled = true) {
  return useQuery({
    queryKey: keys.policies,
    queryFn: async () => (await adminConnectorPolicies({ throwOnError: true })).data,
    enabled,
    refetchInterval: 60_000,
  })
}

/** What the loaded rules decide for a call; nothing is sent to the connector. */
export function useTryConnectorPolicy() {
  return useMutation({
    mutationFn: async (body: PolicyTry) => (await adminTryConnectorPolicy({ body, throwOnError: true })).data,
  })
}

/** What narrows the audit events; an empty text is no filter. from and to are RFC 3339. */
export interface AuditQuery {
  app: string
  action: string
  person: string
  objectKind: string
  objectId: string
  result: '' | 'allowed' | 'refused'
  from: string
  to: string
}

/**
 * Whether the audit route admits this person, for someone who is not a platform
 * admin, while the Audit page is on. A platform admin is always shown the page, so
 * nothing is asked; with the page off nothing is either. The gateway keeps the
 * route's answer for 5 minutes, and so does this. A check that could not be made
 * is never kept: it is asked again on the next visit, on Try again, and every
 * minute, so an auditor's Audit link shows once the route is back, without a reload.
 */
export function useAuditAccess() {
  const audit = useServerInfo().data?.audit === true
  const me = useMe().data
  const admin = useIsAdmin()
  return useQuery({
    queryKey: keys.auditAccess,
    enabled: audit && !!me && !admin,
    // A second, not 0: the sidebar and the page ask together, and one that starts just after the answer must not ask again.
    staleTime: (q) => (q.state.data?.reason === 'route_unavailable' ? 1000 : 5 * 60_000),
    refetchInterval: (q) => (q.state.data?.reason === 'route_unavailable' ? 60_000 : false),
    queryFn: async () => (await getAuditAccess({ throwOnError: true })).data,
  })
}

/** Someone who is not a platform admin and whom the audit route admits: Admin shows them the Audit tab alone. */
export function useIsAuditor(): boolean {
  const show = useAuditAccess().data?.show === true
  const admin = useIsAdmin()
  return show && !admin
}

/** Someone who is not a platform admin and reads every gap report (gapReports.reviewers): Admin shows them the Feedback tab. */
export function useIsReviewer(): boolean {
  const status = useGapStatus().data
  const admin = useIsAdmin()
  return status?.enabled === true && status.reviewer === true && !admin
}

/**
 * Audit events, newest first, a page at a time: every application's where the
 * audit route can be read, otherwise Tapas's own. Another filter is
 * another cache entry, so it starts from the newest and shows nothing of the old one.
 */
export function useAuditEvents(q: AuditQuery, enabled: boolean) {
  return useInfiniteQuery({
    queryKey: keys.audit(q),
    enabled,
    // A 504 already spent the search's 10 seconds, and a 502 says to try again in a few minutes: the page offers Try again instead.
    retry: false,
    initialPageParam: undefined as string | undefined,
    queryFn: async ({ pageParam }) => {
      const query = Object.fromEntries(Object.entries({ ...q, cursor: pageParam }).filter(([, v]) => v)) as NonNullable<Parameters<typeof listAuditEvents>[0]>['query']
      return (await listAuditEvents({ query, throwOnError: true })).data
    },
    getNextPageParam: (last) => last.next,
  })
}
