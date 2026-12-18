// The shared-workflow API (nebari-dev/tapas#319). Reads and publish go through
// the generated SDK. Install, move, withdraw and the publish previews are not
// in ui/openapi.json yet (part C writes them next); their calls below are
// hand-written in the shapes agreed on #319 and move to the SDK when they land.
import {
  getWorkflow,
  getWorkflowChanges,
  getWorkflowVersion,
  listWorkflows,
  publishFolder,
  publishJob,
  type AccessView,
  type Changes,
  type FileView,
  type JobDetail,
  type JobScheduleBody,
  type PublishBody,
  type PublishFolderInputBody,
  type Published,
  type VersionDetail,
  type VersionView,
  type WorkflowDetail,
  type WorkflowInput,
  type WorkflowTrigger,
  type WorkflowView,
} from '../../api'
import { client } from '../../api/client.gen'
import type { GrantCall, GrantRule } from '../approvals/JobConnectorsPlan'

export type { AccessView, Changes, FileView, Published, VersionDetail, VersionView, WorkflowDetail, WorkflowInput, WorkflowTrigger, WorkflowView }

/** What installing or moving made: the job, and the plan its connector calls wait on. */
export interface Installed {
  job: JobDetail
  plan?: { id: string }
}

export interface InstallBody {
  version: number
  /** The digest of the version reviewed; the server refuses when the version is not that digest. */
  digest: string
  /** The installer's own schedule; null runs it only on demand. */
  schedule: Pick<JobScheduleBody, 'cron' | 'timeZone'> | null
  inputs: Record<string, string>
}

/** A move to another version: the one reviewed, by digest, and values for the inputs it adds. */
export interface MoveBody {
  version: number
  digest: string
  inputs?: Record<string, string>
}

/** What publishing a job would send: SKILL.md's name and description, the files, the paths left out, and nebi's tag of those files. */
export interface PublishPreview {
  name: string
  description: string
  /** nebi's bundle tag (sha-<12 hex>) of these files; publish sends it back so the server publishes only what was shown. */
  tag: string
  files: FileView[]
  left: string[]
  refused?: string[]
}

/** Where an installed copy came from: the job's installed field. */
export interface InstalledFrom {
  workflow: string
  version: number
}

/** A path segment; "." and ".." are refused, as encodeURIComponent leaves them as they are. */
function enc(segment: string): string {
  if (segment === '.' || segment === '..') throw new Error(`not a name: ${segment}`)
  return encodeURIComponent(segment)
}

// For the routes not in the API document yet; see the note at the top.
async function call<T>(method: 'GET' | 'POST' | 'PUT' | 'DELETE', url: string, body?: unknown): Promise<T> {
  const opts = { url, throwOnError: true as const, ...(body === undefined ? {} : { body, headers: { 'Content-Type': 'application/json' } }) }
  const res =
    method === 'GET' ? await client.get(opts) : method === 'POST' ? await client.post(opts) : method === 'PUT' ? await client.put(opts) : await client.delete(opts)
  return res.data as T
}

export const workflowsApi = {
  list: async () => (await listWorkflows({ throwOnError: true })).data.items ?? [],
  get: async (id: string) => (await getWorkflow({ path: { id: enc(id) }, throwOnError: true })).data,
  version: async (id: string, version: number) => (await getWorkflowVersion({ path: { id: enc(id), version }, throwOnError: true })).data,
  changes: async (id: string, version: number, from: number) => (await getWorkflowChanges({ path: { id: enc(id), version }, query: { from }, throwOnError: true })).data,
  // tag is the preview's; the publish body takes it once the preview route lands (asked of part C on #319).
  publish: async (job: string, body: { changes: string; tag: string }) => (await publishJob({ path: { name: job }, body: body as PublishBody, throwOnError: true })).data,
  install: (id: string, body: InstallBody) => call<Installed>('POST', `/api/workflows/${enc(id)}/install`, body),
  move: (job: string, body: MoveBody) => call<Installed>('PUT', `/api/jobs/${enc(job)}/workflow-version`, body),
  withdraw: (id: string) => call<unknown>('DELETE', `/api/workflows/${enc(id)}`),
  publishPreview: (job: string) => call<PublishPreview>('GET', `/api/jobs/${enc(job)}/publish-preview`),
  folderPreview: (folder: string) => call<PublishPreview>('POST', '/api/workflows/publish-preview', { folder }),
  // tag as for publish above.
  publishFolder: async (body: { folder: string; changes: string; tag: string }) =>
    (await publishFolder({ body: body as PublishFolderInputBody, throwOnError: true })).data,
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
