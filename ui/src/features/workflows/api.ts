// The shared-workflow API (nebari-dev/tapas#319), through the generated SDK.
import {
  deleteWorkflow,
  getWorkflow,
  getWorkflowChanges,
  getWorkflowVersion,
  installWorkflow,
  listWorkflows,
  previewFolderPublish,
  previewJobPublish,
  publishFolder,
  publishJob,
  setJobWorkflowVersion,
  type AccessView,
  type Changes,
  type FileView,
  type InstallInputBody,
  type Preview,
  type PreviewFile,
  type Published,
  type VersionDetail,
  type VersionView,
  type WorkflowDetail,
  type WorkflowInput,
  type WorkflowTrigger,
  type WorkflowView,
} from '../../api'
import type { GrantCall, GrantRule } from '../approvals/JobConnectorsPlan'

export type { AccessView, Changes, FileView, InstallInputBody, Preview, PreviewFile, Published, VersionDetail, VersionView, WorkflowDetail, WorkflowInput, WorkflowTrigger, WorkflowView }

/** A path segment; "." and ".." are refused, as encodeURIComponent leaves them as they are. */
function enc(segment: string): string {
  if (segment === '.' || segment === '..') throw new Error(`not a name: ${segment}`)
  return encodeURIComponent(segment)
}

export const workflowsApi = {
  list: async () => (await listWorkflows({ throwOnError: true })).data.items ?? [],
  get: async (id: string) => (await getWorkflow({ path: { id: enc(id) }, throwOnError: true })).data,
  version: async (id: string, version: number) => (await getWorkflowVersion({ path: { id: enc(id), version }, throwOnError: true })).data,
  changes: async (id: string, version: number, from: number) => (await getWorkflowChanges({ path: { id: enc(id), version }, query: { from }, throwOnError: true })).data,
  /** plan is the preview's: only the files it listed go out, else the server refuses. */
  publish: async (job: string, body: { changes: string; plan: string }) => (await publishJob({ path: { name: enc(job) }, body, throwOnError: true })).data,
  publishFolder: async (body: { folder: string; changes: string; plan: string }) => (await publishFolder({ body, throwOnError: true })).data,
  publishPreview: async (job: string) => (await previewJobPublish({ path: { name: enc(job) }, throwOnError: true })).data,
  folderPreview: async (folder: string) => (await previewFolderPublish({ body: { folder }, throwOnError: true })).data,
  install: async (id: string, body: InstallInputBody) => (await installWorkflow({ path: { id: enc(id) }, body, throwOnError: true })).data,
  move: async (job: string, version: number) => (await setJobWorkflowVersion({ path: { name: enc(job) }, body: { version }, throwOnError: true })).data,
  withdraw: async (id: string) => {
    await deleteWorkflow({ path: { id: enc(id) }, throwOnError: true })
  },
}

/** A list the API may answer as null, as an empty one. */
export function list<T>(items: T[] | null | undefined): T[] {
  return items ?? []
}

/**
 * A version's access list in the shape the job-connectors plan card shows.
 * A call with no known mode counts as a write. A rule is shown as its
 * template and parameters: the API sends no words for it, and words the
 * publisher wrote would be theirs, not Tapas's.
 */
export function grantOf(access: Pick<AccessView, 'calls' | 'rules'>): { calls: GrantCall[]; rules: GrantRule[] } {
  return {
    calls: list(access.calls).map((c) => ({ tool: c.tool, mode: c.mode === 'read' ? 'read' : 'write', connectorName: c.connectorName })),
    rules: list(access.rules).map((r) => ({ title: r.template, description: JSON.stringify(r.params ?? {}), template: r.template, tool: r.tool })),
  }
}

/** The publisher's suggested schedule, if the version has a schedule trigger with one. */
export function suggestedSchedule(triggers: WorkflowTrigger[] | null): { cron: string; timeZone: string } | undefined {
  const t = list(triggers).find((x) => x.kind === 'schedule')
  return t?.cron ? { cron: t.cron, timeZone: t.timeZone || 'UTC' } : undefined
}
