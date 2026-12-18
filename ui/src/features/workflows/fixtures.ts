// Canned API answers for the shared-workflow tests and the mock server.
import { weeklyDetail } from '../../test/fixtures'
import type { MyConnector } from '../../api'
import type { VersionChanges, Workflow, WorkflowDetail, WorkflowVersion } from './api'

export const workflow: Workflow = {
  id: 'w-1',
  name: 'weekly-mailer',
  description: 'Mails the week by region.',
  publisher: 'bob',
  latest: 2,
  updatedAt: '2026-12-10T09:00:00Z',
}

const digest2 = 'sha256:2222222222222222222222222222222222222222222222222222222222222222'
const repo = 'registry.example.com/workflows/bob--weekly-mailer'
const digest1 = 'sha256:1111111111111111111111111111111111111111111111111111111111111111'

export const mailer: WorkflowDetail = {
  ...workflow,
  versions: [
    { version: 2, repository: repo, digest: digest2, tag: 'sha-222222222222', ref: `${repo}@${digest2}`, changes: 'Adds a recipient', publishedAt: '2026-12-10T09:00:00Z' },
    { version: 1, repository: repo, digest: digest1, tag: 'sha-111111111111', ref: `${repo}@${digest1}`, changes: '', publishedAt: '2026-12-01T09:00:00Z' },
  ],
}

const sha = (n: number) => `sha256:${String(n).repeat(64).slice(0, 64)}`

export const mailerV2: WorkflowVersion = {
  ...mailer.versions[0],
  workflow: {
    task: 'mail',
    triggers: [{ kind: 'schedule', schedule: { cron: '0 8 * * 1', timeZone: 'Europe/London' } }],
    access: {
      calls: [{ connector: 'gmail', connectorName: 'Gmail', tool: 'gmail__send_message', mode: 'write' }],
      rules: [{ template: 'recipient-is-owner', tool: 'gmail__send_message', title: 'Mail only to the owner', description: "gmail__send_message sends only to the job's owner" }],
      examples: [],
    },
    inputs: [
      { name: 'region', type: 'string', description: 'Which region to sum.', default: 'emea' },
      { name: 'recipient', type: 'string', description: 'Who gets the mail.' },
    ],
  },
  files: [
    { path: 'SKILL.md', size: 120, sha256: sha(3), text: '# Weekly mailer\n\nMails the week.' },
    { path: 'pixi.lock', size: 2048, sha256: sha(4), text: 'version: 6' },
    { path: 'pixi.toml', size: 200, sha256: sha(5), text: '[workspace]\nname = "weekly-mailer"' },
    { path: 'scripts/mail.py', size: 24, sha256: sha(6), text: 'print("mail the week")' },
    { path: 'workflow.yaml', size: 300, sha256: sha(7), text: 'task: mail' },
    { path: 'logo.png', size: 5120, sha256: sha(8) },
  ],
}

/** The installer's Gmail account is not connected yet. */
export const notConnected: MyConnector = {
  catalogId: 'google-gmail',
  connectUrl: '/settings/connections',
  connected: false,
  id: 'c-gmail',
  name: 'Gmail',
  slug: 'gmail',
  state: 'not_connected',
} as MyConnector

/** The installer's paused copy, as the install answers it. */
export const installedJob = {
  ...weeklyDetail,
  name: 'weekly-mailer',
  displayName: 'Weekly mailer',
  schedule: { cron: '0 8 * * 1', timeZone: 'Europe/London', paused: true, concurrency: 'Forbid' as const },
  runs: [],
  lastRun: undefined,
  installed: { workflow: 'w-1', version: 2 },
}

/** How version 2 differs from version 1, as the changes route answers it. */
export const changes: VersionChanges = {
  files: [
    { path: 'scripts/mail.py', change: 'changed' },
    { path: 'scripts/old.py', change: 'removed' },
    { path: 'templates/mail.html', change: 'added' },
  ],
  accessAdded: {
    calls: [{ connector: 'gdrive', connectorName: 'Google Drive', tool: 'gdrive__read_file', mode: 'read' }],
    rules: [],
  },
  inputsAdded: [{ name: 'recipient', type: 'string', description: 'Who gets the mail.' }],
}
