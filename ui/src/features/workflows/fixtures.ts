// Canned API answers for the shared-workflow tests and the mock server.
import { weeklyDetail } from '../../test/fixtures'
import type { MyConnector } from '../../api'
import type { Changes, FileView, VersionDetail, VersionView, WorkflowDetail, WorkflowView } from './api'

export const workflow: WorkflowView = {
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

/** Its two versions, newest first. */
export const versions: VersionView[] = [
    { version: 2, repository: repo, digest: digest2, tag: 'sha-222222222222', ref: `${repo}@${digest2}`, changes: 'Adds a recipient', publishedAt: '2026-12-10T09:00:00Z' },
    { version: 1, repository: repo, digest: digest1, tag: 'sha-111111111111', ref: `${repo}@${digest1}`, changes: '', publishedAt: '2026-12-01T09:00:00Z' },
]

export const mailer: WorkflowDetail = { ...workflow, versions }

const sha = (n: number) => `sha256:${String(n).repeat(64).slice(0, 64)}`

const files: FileView[] = [
    { path: 'SKILL.md', size: 120, digest: sha(3), text: '---\nname: weekly-mailer\ndescription: Mails the week by region.\n---\n\nMails the week.' },
    { path: 'pixi.lock', size: 2048, digest: sha(4), text: 'version: 6' },
    { path: 'pixi.toml', size: 200, digest: sha(5), text: '[workspace]\nname = "weekly-mailer"' },
    { path: 'scripts/mail.py', size: 24, digest: sha(6), text: 'print("mail the week")' },
    { path: 'workflow.yaml', size: 300, digest: sha(7), text: 'task: mail' },
    { path: 'logo.png', size: 5120, digest: sha(8) },
]

/** The files Tapas can show the text of: a version made of only these needs no extra confirmation. */
export const textFiles = files.filter((f) => f.text !== undefined)

export const mailerV2: VersionDetail = {
  ...versions[0],
  skill: files[0].text ?? '',
  workflow: {
    task: 'mail',
    model: false,
    triggerInputs: [],
    triggers: [{ kind: 'schedule', cron: '0 8 * * 1', timeZone: 'Europe/London' }],
    access: {
      askPeople: false,
      calls: [{ connector: 'gmail', connectorName: 'Gmail', tool: 'gmail__send_message', mode: 'write' }],
      rules: [
        {
          template: 'recipient-is-owner',
          tool: 'gmail__send_message',
          params: { tool: 'gmail__send_message' },
          title: 'Mail goes only to you',
          description: 'gmail__send_message may send only to your own verified address.',
        },
      ],
      examples: [
        { title: 'Mail to you', tool: 'gmail__send_message', arguments: { to: ['alice@example.com'] }, calls: 1, expect: 'allowed' },
        { title: 'Mail to someone else', tool: 'gmail__send_message', arguments: { to: ['bob@example.com'] }, calls: 1, expect: 'denied' },
      ],
    },
    inputs: [
      { name: 'region', type: 'string', description: 'Which region to sum.', default: 'emea' },
      { name: 'recipient', type: 'string', description: 'Who gets the mail.' },
    ],
  },
  files,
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
export const changes: Changes = {
  modelAdded: false,
  files: [
    { path: 'scripts/mail.py', change: 'changed' },
    { path: 'scripts/old.py', change: 'removed' },
    { path: 'templates/mail.html', change: 'added' },
  ],
  accessAdded: {
    askPeople: false,
    calls: [{ connector: 'gdrive', connectorName: 'Google Drive', tool: 'gdrive__read_file', mode: 'read' }],
    rules: [],
    examples: [],
  },
  accessRemoved: { calls: [], rules: [], examples: [], askPeople: false },
  inputsAdded: [{ name: 'recipient', type: 'string', description: 'Who gets the mail.' }],
}
