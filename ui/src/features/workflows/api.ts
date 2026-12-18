// The shared-workflow API (nebari-dev/tapas#319), called through the generated
// client's transport. Hand-written until the gateway's routes and
// ui/openapi.json carry them; then these calls move to the generated SDK.
import { client } from '../../api/client.gen'
import type { JobDetail, JobPlanCall, JobPlanExample, JobPlanRule, JobScheduleBody } from '../../api'

/** A published workflow, as the catalogue lists it. */
export interface Workflow {
  id: string
  /** SKILL.md's name, unique per publisher. */
  name: string
  /** SKILL.md's description. */
  description: string
  /** Identity name of the person who published it. */
  publisher: string
  /** Its newest version number. */
  latest: number
  updatedAt: string
}

/** One immutable version: a nebi bundle pinned by digest. */
export interface VersionSummary {
  version: number
  /** The OCI repository of the bundle. */
  repository: string
  /** The manifest digest every install pulls by. */
  digest: string
  /** nebi's content tag, sha-<12 hex>. */
  tag: string
  /** repository@digest */
  ref: string
  /** What changed since the version before, in the publisher's words. */
  changes: string
  publishedAt: string
}

export interface WorkflowDetail extends Workflow {
  versions: VersionSummary[]
}

/** One file of the bundle. text is left out for a binary file or one too large to show. */
export interface BundleFile {
  path: string
  size: number
  sha256: string
  text?: string
}

/** Something the installer fills in; it reaches the run as a parameter. */
export interface WorkflowInput {
  name: string
  type?: 'string' | 'integer' | 'number' | 'boolean'
  label?: string
  description?: string
  required?: boolean
  default?: string
}

export interface Trigger {
  kind: string
  /** For kind "schedule": the publisher's own schedule, a suggestion only. */
  schedule?: { cron: string; timeZone: string }
}

/** The connector calls a version needs, in the words of a job-connectors plan. */
export interface Access {
  calls: JobPlanCall[]
  rules: JobPlanRule[]
  examples: JobPlanExample[]
}

/** What workflow.yaml declares, as the server read and checked it. */
export interface WorkflowSpec {
  task: string
  triggers: Trigger[]
  access: Access
  inputs: WorkflowInput[]
}

export interface WorkflowVersion extends VersionSummary {
  workflow: WorkflowSpec
  files: BundleFile[]
}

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

/** What publishing a job would send: the files that go out, the paths left out, and files refused as credentials. */
export interface PublishPreview {
  /** SKILL.md's name and description: the workflow this folder publishes a version of. */
  name: string
  description: string
  /** nebi's bundle tag (sha-<12 hex>) of these files; publish sends it back so the server publishes only what was shown. */
  tag: string
  files: BundleFile[]
  left: string[]
  refused?: string[]
}

export interface PublishBody {
  /** What this version changes. */
  changes: string
  tag: string
}

/** The workflow after publishing, and the version just made. */
export interface Published {
  workflow: Workflow
  version: VersionSummary
}

/** How one version differs from the one a copy runs: its files, and what the installer has not approved or filled in yet. */
export interface VersionChanges {
  files: { path: string; change: 'added' | 'removed' | 'changed' }[]
  /** Connector calls and rules the installer has not approved yet. */
  accessAdded: Pick<Access, 'calls' | 'rules'>
  inputsAdded: WorkflowInput[]
}

/** A move to another version: the one reviewed, by digest, and values for the inputs it adds. */
export interface MoveBody {
  version: number
  digest: string
  inputs?: Record<string, string>
}

/** Where an installed copy came from: the job's installed field. */
export interface InstalledFrom {
  workflow: string
  version: number
}

async function call<T>(method: 'GET' | 'POST' | 'PUT' | 'DELETE', url: string, body?: unknown): Promise<T> {
  const opts = { url, throwOnError: true as const, ...(body === undefined ? {} : { body, headers: { 'Content-Type': 'application/json' } }) }
  const res =
    method === 'GET' ? await client.get(opts) : method === 'POST' ? await client.post(opts) : method === 'PUT' ? await client.put(opts) : await client.delete(opts)
  return res.data as T
}

/** A path segment; "." and ".." are refused, as encodeURIComponent leaves them as they are. */
function enc(segment: string): string {
  if (segment === '.' || segment === '..') throw new Error(`not a name: ${segment}`)
  return encodeURIComponent(segment)
}

export const workflowsApi = {
  list: async () => (await call<{ items: Workflow[] | null }>('GET', '/api/workflows')).items ?? [],
  get: (id: string) => call<WorkflowDetail>('GET', `/api/workflows/${enc(id)}`),
  version: (id: string, version: number) => call<WorkflowVersion>('GET', `/api/workflows/${enc(id)}/versions/${version}`),
  install: (id: string, body: InstallBody) => call<Installed>('POST', `/api/workflows/${enc(id)}/install`, body),
  changes: (id: string, version: number, from: number) => call<VersionChanges>('GET', `/api/workflows/${enc(id)}/versions/${version}/changes?from=${from}`),
  move: (job: string, body: MoveBody) => call<Installed>('PUT', `/api/jobs/${enc(job)}/workflow-version`, body),
  withdraw: (id: string) => call<unknown>('DELETE', `/api/workflows/${enc(id)}`),
  publishPreview: (job: string) => call<PublishPreview>('GET', `/api/jobs/${enc(job)}/publish-preview`),
  publish: (job: string, body: PublishBody) => call<Published>('POST', `/api/jobs/${enc(job)}/publish`, body),
}
