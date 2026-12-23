// The shared-workflow API (nebari-dev/tapas#319), through the generated SDK.
import {
  deleteWorkflow,
  getWorkflow,
  getWorkflowChanges,
  getWorkflowVersion,
  importWorkflow,
  installWorkflow,
  listWorkflows,
  previewFolderPublish,
  previewJobPublish,
  previewWorkflowImport,
  publishFolder,
  publishJob,
  setJobWorkflowVersion,
  type AccessView,
  type Changes,
  type FileView,
  type ImportPreview,
  type InstallInputBody,
  type PublishBody,
  type PublishFolderInputBody,
  type Preview,
  type PreviewFile,
  type Published,
  type VersionDetail,
  type VersionView,
  type WorkflowDetail,
  type WorkflowImportInputBody,
  type WorkflowImportPreviewInputBody,
  type WorkflowInput,
  type WorkflowSourceView,
  type WorkflowTrigger,
  type WorkflowView,
} from '../../api'
import type { GrantCall, GrantExample, GrantRule } from '../approvals/JobConnectorsPlan'

export type { AccessView, Changes, FileView, ImportPreview, InstallInputBody, Preview, PreviewFile, Published, VersionDetail, VersionView, WorkflowDetail, WorkflowInput, WorkflowSourceView, WorkflowTrigger, WorkflowView }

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
  publish: async (job: string, body: PublishBody) => (await publishJob({ path: { name: enc(job) }, body, throwOnError: true })).data,
  publishFolder: async (body: PublishFolderInputBody) => (await publishFolder({ body, throwOnError: true })).data,
  publishPreview: async (job: string, folder?: string) => (await previewJobPublish({ path: { name: enc(job) }, query: folder ? { folder } : undefined, throwOnError: true })).data,
  folderPreview: async (folder: string) => (await previewFolderPublish({ body: { folder }, throwOnError: true })).data,
  install: async (id: string, body: InstallInputBody) => (await installWorkflow({ path: { id: enc(id) }, body, throwOnError: true })).data,
  move: async (job: string, version: number) => (await setJobWorkflowVersion({ path: { name: enc(job) }, body: { version }, throwOnError: true })).data,
  withdraw: async (id: string) => {
    await deleteWorkflow({ path: { id: enc(id) }, throwOnError: true })
  },
  importPreview: async (body: WorkflowImportPreviewInputBody) => (await previewWorkflowImport({ body, throwOnError: true })).data,
  /** plan is the preview's, and a Git source's ref its commit: only the files reviewed are imported, else the server refuses. */
  import: async (body: WorkflowImportInputBody) => (await importWorkflow({ body, throwOnError: true })).data,
}

/** Where a workflow is imported from, as the import page's address carries it. */
export type ImportFrom = Pick<WorkflowImportPreviewInputBody, 'git' | 'oci'>

/** The import review page for from: /workflows/import?git=...&ref=...&path=... or ?oci=.... Empty fields are left out. */
export function importPath(from: ImportFrom): string {
  const q = new URLSearchParams()
  if (from.git) {
    q.set('git', from.git.url)
    if (from.git.ref) q.set('ref', from.git.ref)
    if (from.git.path) q.set('path', from.git.path)
  } else if (from.oci) q.set('oci', from.oci.ref)
  return `/workflows/import?${q}`
}

/** The source an import page's address names; undefined when it names none. */
export function importFrom(q: URLSearchParams): ImportFrom | undefined {
  const url = q.get('git')?.trim()
  if (url) {
    const ref = q.get('ref')?.trim()
    const path = q.get('path')?.trim()
    return { git: { url, ...(ref ? { ref } : {}), ...(path ? { path } : {}) } }
  }
  const oci = q.get('oci')?.trim()
  return oci ? { oci: { ref: oci } } : undefined
}

/** A commit or digest short enough to read in a line: 12 hex digits. */
export function shortRevision(rev: string): string {
  return rev.replace(/^sha256:/, '').slice(0, 12)
}

/** A list the API may answer as null, as an empty one. */
export function list<T>(items: T[] | null | undefined): T[] {
  return items ?? []
}

/**
 * A version's access list in the shape the job-connectors plan card shows.
 * A call with no known mode counts as a write. A rule's title and
 * description are Tapas's words for its template and parameters, as the
 * server worded them; a rule it could not word shows its template, with
 * Tapas's reason, never words of the publisher's. The examples are the
 * calls Tapas made up for the rules.
 */
export function grantOf(access: Pick<AccessView, 'calls' | 'rules'> & Partial<Pick<AccessView, 'examples'>>): {
  calls: GrantCall[]
  rules: GrantRule[]
  examples: GrantExample[]
} {
  return {
    calls: list(access.calls).map((c) => ({ tool: c.tool, mode: c.mode === 'read' ? 'read' : 'write', connectorName: c.connectorName })),
    rules: list(access.rules).map((r) =>
      r.title
        ? { title: r.title, description: r.description ?? '', template: r.template, tool: r.tool }
        : { title: r.template, description: r.problem ?? '', template: r.template, tool: r.tool },
    ),
    examples: list(access.examples).map((e) => ({ title: e.title, tool: e.tool, arguments: e.arguments, expect: e.expect })),
  }
}

/** The publisher's suggested schedule, if the version has a schedule trigger with one. */
export function suggestedSchedule(triggers: WorkflowTrigger[] | null): { cron: string; timeZone: string } | undefined {
  const t = list(triggers).find((x) => x.kind === 'schedule')
  return t?.cron ? { cron: t.cron, timeZone: t.timeZone || 'UTC' } : undefined
}
