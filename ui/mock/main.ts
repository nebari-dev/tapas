// Dev-only: runs the real UI against canned API answers so pages can be
// looked at without a cluster (pnpm mock). Not part of the production build,
// which starts from ui/index.html.
import catalogJSON from '../../internal/connectors/catalog/catalog.json?raw'
import type { ApprovalRequest, Ask, CatalogEntry, Workspace } from '../src/api'
import { FakeXHR } from '../src/test/xhr'
import {
  allReady,
  allStopped,
  containerTemplate,
  LIMIT_TEXT,
  goTemplate,
  nodeTemplate,
  NPM_ERRORS,
  SITE_TYPES,
  previewApp,
  repoApp,
  staticTemplate,
  customTemplate,
  customJobTemplate,
  engines,
  jobTemplate,
  me as member,
  NOTICES,
  storageView,
  grantJobDetail,
  JOB_PLANS_OFF,
  jobConnectorsPlan,
  printTimeDetail,
  voidGrantJobDetail,
  REASONS,
  AI_TEXT,
  aiOff,
  aiOn,
  diagnosis,
  plan,
  allowance,
  singleNodeSizes,
  idlePolicy,
  stepsAt,
  stoppedIdle,
  stoppedByAdmin,
  heldSteps,
  templateCategories,
  templates,
  weeklyDetail,
  weeklyView,
  ws,
} from '../src/test/fixtures'
import * as wf from '../src/features/workflows/fixtures'
import * as morning from '../src/features/jobs/runFixtures'

// Today's meetings, relative to the clock, as the calendar route serves them:
// one over, two that clash at the next hour, a maybe, a declined one and an
// all-day event Home leaves out.
function todayMeetings() {
  const at = (h: number, m = 0) => {
    const d = new Date()
    d.setHours(Math.min(23, Math.max(0, h)), m, 0, 0)
    return d.toISOString()
  }
  const now = new Date().getHours()
  const day = new Date().toISOString().slice(0, 10)
  const meet = (id: string, title: string, from: number, to: number, over: object = {}) => ({
    id, title, start: at(from), end: at(to), allDay: false, rsvp: 'going', link: `https://calendar.google.com/calendar/event?eid=${id}`, attendees: [], attendeeCount: 0, ...over,
  })
  return [
    { ...meet('holiday', 'Team offsite week', 0, 0), allDay: true, start: day, end: day },
    meet('standup', 'Standup', now - 1, now - 1, { attendees: ['Bob Ruiz', 'Carol Diaz', 'Dev Patel'], attendeeCount: 3 }),
    meet('roadmap', 'Roadmap sync', now + 1, now + 2, { attendees: ['Bob Ruiz', 'Carol Diaz'], attendeeCount: 6, location: 'Room 4 / meet.google.com/abc-defg-hij' }),
    meet('halcyon', 'Halcyon rate review', now + 1, now + 2, { rsvp: 'maybe', attendees: ['Halcyon finance'], attendeeCount: 1 }),
    meet('lunch', 'Lunch & learn', now + 3, now + 4, { rsvp: 'declined', location: 'Cafeteria' }),
  ].map((e) => (e.id === 'standup' ? { ...e, end: at(now - 1, 15) } : e))
}

// Meetings on another day of the week, from its midnight, so a day picked on Home has rows.
function otherDayMeetings(day: Date) {
  const at = (h: number) => new Date(day.getFullYear(), day.getMonth(), day.getDate(), h).toISOString()
  const n = day.getDate()
  const meet = (id: string, title: string, h: number, over: object = {}) => ({
    id: `${id}-${n}`, title, start: at(h), end: at(h + 1), allDay: false, rsvp: 'going', link: `https://calendar.google.com/calendar/event?eid=${id}`, attendees: [], attendeeCount: 0, ...over,
  })
  return [
    meet('standup', 'Standup', 9, { attendees: ['Bob Ruiz', 'Carol Diaz', 'Dev Patel'], attendeeCount: 3 }),
    ...(n % 2 ? [meet('design', 'Design review', 11, { attendees: ['Carol Diaz'], attendeeCount: 4 })] : [meet('one-on-one', '1:1 with Bob', 13, { attendees: ['Bob Ruiz'], attendeeCount: 1 })]),
    meet('planning', 'Sprint planning', 15, { rsvp: 'maybe', attendeeCount: 8 }),
  ]
}

// Workflows that run today, relative to the clock, so Home's "Today" has rows.
function todayJobs() {
  const hour = (h: number) => {
    const d = new Date()
    d.setHours(h, 0, 0, 0)
    return d.toISOString()
  }
  const now = new Date().getHours()
  const done = Math.max(0, now - 2)
  return [
    {
      ...weeklyView,
      name: 'daily-brief',
      displayName: 'Your daily brief',
      schedule: { cron: `0 ${done} * * *`, timeZone: 'UTC', concurrency: 'Forbid', paused: false },
      lastRun: { id: 'brief-1', trigger: 'schedule', outcome: 'Succeeded', scheduledTime: hour(done), startTime: hour(done), finishTime: new Date(Date.parse(hour(done)) + 95_000).toISOString(), outputs: ['jobs/daily-brief/brief.html'] },
      nextRuns: [new Date(Date.parse(hour(done)) + 86_400_000).toISOString()],
      problem: undefined,
      recent: ['Succeeded', 'Succeeded', 'Succeeded'],
    },
    {
      ...weeklyView,
      name: 'pipeline-sync',
      displayName: 'Pipeline sync',
      schedule: { cron: `0 ${Math.min(23, now + 1)},${Math.min(23, now + 4)} * * *`, timeZone: 'UTC', concurrency: 'Forbid', paused: false },
      lastRun: undefined,
      nextRuns: [hour(Math.min(23, now + 1)), hour(Math.min(23, now + 4))],
      problem: undefined,
      recent: [],
    },
    // A failed run, one going now and two more to come: the list fills past four rows and scrolls.
    {
      ...weeklyView,
      name: 'crm-export',
      displayName: 'CRM export',
      schedule: { cron: `30 ${Math.max(0, now - 1)} * * *`, timeZone: 'UTC', concurrency: 'Forbid', paused: false },
      lastRun: { id: 'crm-1', trigger: 'schedule', outcome: 'Failed', scheduledTime: hour(Math.max(0, now - 1)), startTime: hour(Math.max(0, now - 1)), finishTime: hour(Math.max(0, now - 1)), outputs: [], message: 'The CRM answered 401: its token has expired.' },
      nextRuns: [],
      problem: undefined,
      recent: ['Failed', 'Succeeded'],
    },
    {
      ...weeklyView,
      name: 'inbox-digest',
      displayName: 'Inbox digest',
      schedule: { cron: `0 ${now} * * *`, timeZone: 'UTC', concurrency: 'Forbid', paused: false },
      lastRun: { id: 'digest-1', trigger: 'schedule', outcome: 'Running', scheduledTime: hour(now), startTime: hour(now), outputs: [] },
      nextRuns: [],
      problem: undefined,
      recent: ['Succeeded'],
    },
    {
      ...weeklyView,
      name: 'weekly-metrics',
      displayName: 'Weekly metrics rollup for the leadership team',
      schedule: { cron: `0 ${Math.min(23, now + 6)} * * *`, timeZone: 'UTC', concurrency: 'Forbid', paused: false },
      lastRun: undefined,
      nextRuns: [hour(Math.min(23, now + 6))],
      problem: undefined,
      recent: [],
    },
  ]
}

// Every template kind, so each logo can be looked at.
const allTemplates = [
  ...templates,
  customJobTemplate,
  jobTemplate,
  ...([
    ['panel', 'Panel', 'Python dashboards', '.py'],
    ['bokeh', 'Bokeh', 'Interactive plots', '.py'],
    ['dash', 'Dash', 'Plotly dashboards', '.py'],
    ['gradio', 'Gradio', 'Python ML demos', '.py'],
    ['voila', 'Voila', 'Notebooks as apps', '.ipynb'],
    ['marimo', 'marimo', 'Reactive notebooks', '.py'],
    ['fastapi', 'FastAPI', 'Python web APIs', '.py'],
    ['vscode', 'VS Code', 'Code in the browser', ''],
    ['rstudio', 'RStudio', 'R in the browser', ''],
    ['claude-code', 'Claude Code', 'Claude coding agent', ''],
    ['pi', 'pi coding agent', 'pi coding agent', ''],
    ['herdr', 'herdr', 'Agents in a terminal', ''],
    ['terminal', 'Terminal', 'Shell in your files', ''],
  ] as const).map(([kind, displayName, description, ext]) => ({
    name: kind,
    displayName,
    description,
    category: ['panel', 'bokeh', 'dash', 'gradio', 'voila'].includes(kind) ? 'dashboards' : ['marimo', 'vscode', 'rstudio', 'terminal'].includes(kind) ? 'notebooks' : kind === 'fastapi' ? 'web' : 'agents',
    kind,
    fileExtensions: ext ? [ext] : [],
    sample: { title: `${displayName} sample`, file: ext ? `samples/${kind}/app${ext}` : `samples/${kind}`, command: '' },
    userCommand: 'None',
    userImage: false,
    fromRepo: ['panel', 'bokeh', 'dash', 'gradio', 'voila', 'marimo', 'fastapi'].includes(kind) ? 'Optional' : 'None',
    port: 8080,
    // Coding agents call the API as their owner unless told otherwise.
    apiAccessDefault: ['claude-code', 'pi', 'herdr'].includes(kind) ? 'ReadWrite' : 'None',
    maxApiAccess: 'ReadWrite',
  })),
  customTemplate,
  containerTemplate,
  staticTemplate,
  nodeTemplate,
  goTemplate,
]

// Preview apps of 'site': hidden from the list unless asked for.
const previewApps = [previewApp('site', 12), previewApp('site', 14, 'Starting'), previewApp('site', 15, 'Failed')]

// The last look at the pull requests of 'site', and its settings.
const previewSettings: Record<string, { enabled: boolean; max: number; forks: boolean }> = {
  site: { enabled: true, max: 3, forks: false },
  'private-docs': { enabled: false, max: 3, forks: false },
  'broken-docs': { enabled: true, max: 3, forks: false },
  'team-blog': { enabled: false, max: 3, forks: false },
}
const FORKS_WARNING =
  'A pull request from a fork runs code you have not reviewed. It gets no home folder and no token, but it can still use the network. Turn this on only if you trust everyone who can open pull requests.'
const previewItems: Record<string, unknown[]> = {
  site: [
    { number: 15, title: 'Add dark mode to the docs', app: 'site--pr-15' },
    { number: 14, title: 'Fix the footer links', app: 'site--pr-14' },
    { number: 12, title: 'Document the new export option', app: 'site--pr-12' },
    { number: 9, title: 'Try a different sidebar', reason: 'PreviewLimitReached', text: LIMIT_TEXT },
    { number: 7, title: 'Rework search from a fork', reason: 'PreviewForkSkipped', text: 'This pull request comes from a fork, and previews of forks are off because they run code you have not reviewed.' },
  ],
}
const previewsView = (name: string) => ({
  ...previewSettings[name],
  maxAllowed: 5,
  forksWarning: FORKS_WARNING,
  syncedAt: new Date(Date.now() - 3 * 60_000).toISOString(),
  ...(name === 'broken-docs'
    ? {
        reason: 'PreviewsUnavailable',
        title: 'Cannot read pull requests',
        text: 'GitHub did not answer the request for the repository\'s pull requests, so previews are not being updated.',
        todo: 'Wait a few minutes. If it keeps failing, check the repository address and tell a cluster admin.',
      }
    : {}),
  items: previewItems[name] ?? [],
})

// What the controller records for each done step of a running app; its
// events expired long ago, so the recorded lines are all that is left.
const recorded: Record<string, string[]> = {
  Scheduled: ['node node-1', 'placed at 2026-10-31 10:07:12 UTC'],
  HomeReady: ['claim home-alice-1a2b, 10Gi, storage class standard', 'mounted within 2s of placement'],
  ImageReady: ['image javo-python-apps:dev', 'digest sha256:9c4e0d7a1f2b3c4d5e6f708192a3b4c5d6e7f8091a2b3c4d5e6f708192a3b4c5', 'already on the node, not downloaded'],
  Started: ['container app started at 2026-10-31 10:07:15 UTC', 'restarts 0'],
  Ready: ['checked TCP :8080', 'answered 4s after the container started'],
}
const recordedSteps = () => allReady().map((s) => ({ ...s, evidence: recorded[s.type] }))
// ?scenario=noshared shows the per-user disk banners; ?admin=1 signs in a platform admin.
const params = new URLSearchParams(window.location.search)
const noshared = params.get('scenario') === 'noshared'
const me = params.get('admin') === '1' ? { ...member, roles: ['platform-admin'] } : member

const quiet = params.get('scenario') === 'quiet'
const storage = storageView({
  ...(quiet
    ? { notices: [NOTICES.ScratchPaths] as never }
    : noshared
    ? { notices: [NOTICES.MigrationScheduled, NOTICES.ScratchPaths] as never }
    : { mode: 'shared', modeLabel: 'Files on shared storage', notices: [NOTICES.ScratchPaths] as never }),
  folders: [
    { dir: 'data-science', group: 'data-science', ready: true },
    { dir: 'ml', group: 'ml', ready: false, reason: { code: 'SharedFoldersUnavailable', title: 'Group folders are not available', what: '', todo: '' } },
  ],
})

const notice = (code: string, tone: string, title: string, text: string, action: string) => ({ code, tone, title, text, action })

// The admin storage report, in the catalog's words. ?scenario=quiet is one
// machine with its own disk: nothing needs attention.
const row = (fact: string, attention: boolean, code: string, tone: string, title: string, text: string, action: string, detail: string, evidence: string[] = []) => ({
  fact,
  provenance: 'known',
  attention,
  evidence,
  notice: { code, tone, title, text, action, detail },
})
const facts = [
  row('home', false, 'AdminHomeShared', 'info', 'Files are on shared storage', 'Every machine can reach every home folder, so apps can run anywhere.', 'Nothing to do.', 'StorageClass filestore, one ReadWriteMany drive with a folder per person (storage.home.mode shared).'),
  row('snapshots', false, 'AdminNoSnapshots', 'info', 'Backups copy files one by one', 'This storage cannot take instant copies, so backups of home folders are slower.', 'To change this, add snapshot support to the cluster.', 'No VolumeSnapshotClass was found.'),
]
// The admin's AI settings (Admin > Models), kept while the page is open.
const aiSettingsFromConfig: Record<string, unknown> & { keyStored: boolean; keyLast4: string } = {
  enabled: true,
  overridden: false,
  provider: 'anthropic',
  baseURL: '',
  model: 'claude-opus-5-5',
  keyStored: false,
  keyLast4: '',
  keyFrom: 'config',
  config: { provider: 'anthropic', baseURL: '', model: 'claude-opus-5-5', key: true },
}
// ?identity=person is person mode: model calls are made as each person, Admin > Models offers the model alone and Limits shows.
const personMode = params.get('identity') === 'person'
if (personMode) Object.assign(aiSettingsFromConfig, { identity: 'person', provider: 'openai', model: 'gpt-4o', keyFrom: 'none', config: { provider: 'openai', baseURL: '', model: 'gpt-4o', key: false } })
let aiSettings = { ...aiSettingsFromConfig }
// The pack's spending limits (Admin > Limits), kept while the page is open. ?limits=none has none set;
// ?limits=denied is an admin the pack refuses. ?limit=over is a person over theirs: a chat reply fails and chat says why.
const limitSet: { default: { limit: string | null } | null; groups: { group: string; limit: string | null }[]; people: { subject: string; username?: string; limit: string | null }[] } =
  params.get('limits') === 'none'
    ? { default: null, groups: [], people: [] }
    : {
        default: { limit: '25' },
        groups: [
          { group: '/org/data-science', limit: '100' },
          { group: '/org/platform', limit: null },
        ],
        people: [
          { subject: '8c1f0a52-3f6e-4a57-9d0b-2f1f6f0f9a11', username: 'bob', limit: '250.50' },
          { subject: '1d7e44c9-0b1a-4a39-8f0e-6f3a1c2b7d55', limit: '0' },
        ],
      }
const nextMonth = () => {
  const d = new Date()
  return new Date(Date.UTC(d.getUTCFullYear(), d.getUTCMonth() + 1, 1)).toISOString()
}
let agentSettings = { allowTrusted: true, configAllows: true }
let noticeSettings = { mail: true, slackRuns: true }

// The hidden places of a home and how a locked agent is held to each, as an app's folders carry them.
const shellStart = { what: 'commands your terminal runs every time it opens', means: 'They often hold passwords, and an agent that can change them can run commands as you, outside its lock.' }
const LOCK_PLACES = [
  { path: '.ssh', rule: 'risky', what: 'your SSH keys', means: 'Anyone who has these keys can sign in to your servers and push code as you.' },
  { path: '.gnupg', rule: 'risky', what: 'your GPG keys', means: 'Anyone who has these keys can sign and decrypt as you.' },
  { path: '.git-credentials', rule: 'risky', what: 'your Git passwords', means: 'Anyone who has them can read and change your repositories as you.' },
  { path: '.config/gh', rule: 'risky', what: 'your GitHub sign-in', means: 'Anyone who has it can act as you on GitHub.' },
  { path: '.aws', rule: 'risky', what: 'your cloud login', means: 'Anyone who has it can use your cloud account, and spend money on it.' },
  { path: '.bashrc', rule: 'risky', ...shellStart },
  { path: '.profile', rule: 'risky', ...shellStart },
  { path: '.gitconfig', rule: 'open', mode: 'read', what: "Git's settings" },
  { path: '.claude', rule: 'open', mode: 'write', what: "Claude Code's own settings" },
  { path: '.pi', rule: 'open', mode: 'write', what: "Pi's own settings" },
  { path: '.cache', rule: 'open', mode: 'write', what: 'Tool caches' },
  { path: '.javo', rule: 'closed', what: "the platform's own files", means: 'They belong to the platform, not to an agent.' },
  { path: '.config/javo', rule: 'closed', what: 'your sign-in to this platform', means: 'An agent that has it can lift its own lock.' },
  { path: '.config', rule: 'around', what: 'your sign-in to this platform, in ~/.config/javo', means: 'An agent that has it can lift its own lock. To open something else in ~/.config, tick it there, not the whole folder.' },
] as const
const LOCK_HIDDEN = {
  path: '.', rule: 'risky', what: "a tool's settings or sign-ins",
  means: "Anyone who has a sign-in kept there can act as you with that tool, and an agent that can change a tool's settings can make it run commands as you.",
} as const
type Grant = { path: string; mode: 'read' | 'write'; risky?: boolean }
const lockView = (project: string, grants: Grant[] = []) => ({ project, grants, places: [...LOCK_PLACES], hidden: LOCK_HIDDEN })
// The kinds this mock platform starts locked in.
const LOCKED_KINDS = ['claude-code', 'pi', 'herdr', 'harf']
/** The refusal of a list of grants, as the API words it, or undefined when all are kept. */
function grantProblem(project: string, grants: Grant[]): string | undefined {
  const no = (g: Grant, why: string) => `Not added. "${g.path}": ${why}.`
  if (grants.length > 16) return no(grants[16], 'an agent can open at most 16 added folders and files')
  for (const g of grants) {
    if (`~/${g.path}` === project || `~/${g.path}`.startsWith(`${project}/`)) return no(g, "it is in the app's project, which is already open")
    if (!g.path.startsWith('.')) continue
    const place = LOCK_PLACES.filter((p) => g.path === p.path || (p.rule !== 'around' && g.path.startsWith(`${p.path}/`))).sort((a, b) => b.path.length - a.path.length)[0] ?? LOCK_HIDDEN
    if (place.rule === 'open') return no(g, 'every agent has access to it already')
    if (place.rule !== 'risky') return no(g, `it holds ${place.what}. ${place.means}`.replace(/\.$/, ''))
    if (!g.risky) return no(g, `it holds ${place.what}. ${place.means} Allow it in the browser first`.replace(/\.$/, ''))
  }
  return undefined
}

/** The folder a new app would be locked to, or undefined for one that does not start locked in. */
function lockProject(b: { template: string; displayName: string; file?: string; sample?: boolean }): string | undefined {
  const t = allTemplates.find((x) => x.name === b.template)
  if (!t || !LOCKED_KINDS.includes(t.kind)) return undefined
  const file = b.sample ? t.sample?.file : b.file
  const own = b.displayName.toLowerCase().replace(/[^a-z0-9]+/g, '-').replace(/^-+|-+$/g, '')
  return file && !file.startsWith('.') ? `~/${file}` : `~/projects/${own}`
}

const adminStorage = quiet
  ? { summary: "Files are stored on this machine's disk. Nothing needs attention.", rows: facts }
  : {
      summary: 'Files are on shared storage that every machine can use.',
      rows: [
        row('probe', true, 'AdminProbeFailed', 'err', 'The shared storage test failed', 'This storage is not used for home folders until the test passes.', 'Fix the cause on the cluster, then run the test again.',
          'StorageClass filestore failed at the mount step. Run it again with javo storage verify filestore.', ['step mount failed on node-2: no NFS client']),
        row('mismatch', true, 'AdminModeMismatch', 'warn', 'Home folders are waiting to move', 'The storage setting changed to shared storage, but 2 home folders are still on the old storage.', 'Run javo storage migrate to move them.',
          'javo storage migrate plan shows the move and javo storage migrate schedule --at <time> starts it. Each owner\'s apps stop while their files copy.'),
        ...facts,
      ],
    }


// Model access of an app whose template allows it, on a platform that allows it.
function modelAccessOf(on: boolean): Partial<Workspace> {
  return { modelAccess: on, modelAccessAvailable: true, modelAccessNotice: undefined }
}

const apps = [
  // Coding-agent apps built from a prompt: a short one and one long enough to fold.
  ws('stock-explorer', 'Nvidia stock explorer', 'Running', allReady(), {
    kind: 'claude-code', template: 'claude-code', file: '', apiAccess: 'ReadWrite',
    // Acts without asking for the next few hours.
    trust: { allowed: true, until: new Date(Date.now() + 3 * 3600_000).toISOString() },
    agentPrompt: 'Create a Streamlit app that lets me look at Nvidia stock prices over time, with a date range picker and a moving average.',
  }),
  // A coding agent that starts locked in, with two folders its owner added.
  ws('sales-agent', 'Sales dashboard agent', 'Running', allReady(), {
    kind: 'claude-code', template: 'claude-code', file: 'projects/sales-dashboard', apiAccess: 'ReadWrite', trust: { allowed: true },
    folders: lockView('~/projects/sales-dashboard', [{ path: 'data/sales-2026', mode: 'read' }, { path: 'projects/shared-lib', mode: 'write' }]),
  }),
  ws('churn-notebook', 'Churn analysis notebook', 'Stopped', allStopped(), {
    kind: 'pi', template: 'pi', file: '', apiAccess: 'ReadWrite', trust: { allowed: true },
    agentPrompt: [
      'Build a Jupyter notebook in ~/projects/churn that analyses customer churn from data/customers.csv.',
      'Start with a short data quality check: missing values, duplicate customer ids and odd dates.',
      'Then plot churn rate by plan, by signup month and by region, and fit a simple logistic regression with plan, tenure and monthly spend as features.',
      'Explain each step in a markdown cell written for a non-technical reader, and finish with three concrete recommendations for the retention team.',
      'Keep the notebook runnable top to bottom and pin the packages you use in a pixi.toml next to it.',
    ].join('\n'),
  }),
  ws('plots', 'Plot explorer', 'Running', recordedSteps(), {
    kind: 'bokeh', template: 'bokeh', file: 'plots/app.py', filePath: '/home/user/plots/app.py', idleStopMinutes: 60,
    run: { image: 'ghcr.io/example/pixi:1', command: [], line: '/opt/javo/pod-user.sh bokeh serve /home/user/plots/app.py --port 8080', environment: '' },
    env: [{ name: 'LOG_LEVEL', value: 'info' }, { name: 'OPENAI_API_KEY', secret: 'OPENAI_KEY' }, { name: 'PGPASSWORD', secret: 'WAREHOUSE_PASSWORD' }],
  }),
  ws('sales-app', 'Sales app', 'Starting', stepsAt(2, 'Starting')),
  ws('churn', 'Churn dashboard', 'Failed', stepsAt(3, 'AppCrashed', [
    'container app terminated: Error, exit code 1',
    "ModuleNotFoundError: No module named 'plotly'",
  ])),
  ws('research-lab', 'Research lab', 'Running', allReady(), { kind: 'jupyterlab', template: 'jupyterlab', file: '' }),
  ws('report', 'Weekly report', 'Starting', stepsAt(0, 'NoCapacity', ['0/3 nodes are available: 3 Insufficient cpu.'])),
  ws('model', 'Model trainer', 'Failed', stepsAt(2, 'ImagePullFailed', ['container app waiting: ErrImagePull: manifest unknown'])),
  ws('big-model', 'Big model', 'Failed', stepsAt(0, 'SizeTooBig', ['needs 8 CPU and 32 GB; the largest machine has 8 CPU and 15.6 GB']), { size: 'large' }),
  ws('tuned', 'Tuned model', 'Running', allReady(), { kind: 'jupyterlab', template: 'jupyterlab', file: '', size: '', resources: { cpu: 2.5, memory: 6 * 2 ** 30 } }),
  ws('archive', 'Archive explorer', 'Stopped', allStopped()),
  ws('notebook', 'Idle notebook', 'Stopped', stoppedIdle('60 minutes'), { kind: 'jupyterlab', template: 'jupyterlab', file: '', idleStopMinutes: 60, stoppedIdleAfter: 60 }),
  ws('gpu-run', 'GPU run', 'Stopped', stoppedByAdmin(), { kind: 'jupyterlab', template: 'jupyterlab', file: '' }),
  ws('restored', 'Restored dashboard', 'Pending', heldSteps(), { kind: 'panel', template: 'panel', file: 'dash/app.py' }),
  ws('orders-api', 'Orders API', 'Running', allReady(), {
    kind: 'custom',
    template: 'custom',
    file: '',
    command: './orders-api --port={{.Port}}',
    apiAccess: 'Read',
    ...modelAccessOf(false),
  }),
  // Made by the agent in a Slack channel, which turning model access on ends.
  ws('lunch-votes', 'Lunch votes', 'Running', allReady(), {
    template: 'streamlit',
    ...modelAccessOf(false),
    modelAccessNotice:
      'The agent in a Slack channel made this app. Once you turn on model access, that agent can no longer change this app, or any other app it made there.',
  }),
  ws('clock', 'Server clock', 'Running', allReady(), {
    template: 'custom',
    kind: 'custom',
    file: 'clock/app.py',
    command: 'python app.py --port={{.Port}} --base-url={{.BaseURL}}',
  }),
  ws('web', 'Team site', 'Running', allReady(), { template: 'container', kind: 'container', file: '', image: 'nginxinc/nginx-unprivileged:1.27-alpine', port: 8080 }),
  // Apps from Git: a public repository with previews on, a private one with previews off,
  // a clone that fails, a back-end from a non-GitHub host, and a static page from a home file.
  repoApp('site', { displayName: 'Docs site' }),
  repoApp('private-docs', {
    displayName: 'Private docs',
    source: { managed: false, url: 'https://github.com/example-org/private-docs', ref: '', path: 'web', commit: 'a1b2c3d4e5f60718293a4b5c6d7e8f9012345678', hasToken: true, tokenSecret: 'GH_DOCS_TOKEN', webURL: 'https://github.com/example-org/private-docs/commit/a1b2c3d4e5f60718293a4b5c6d7e8f9012345678', previewsAvailable: true, webhookConfigured: true },
  }),
  repoApp('broken-docs', {
    displayName: 'Broken docs',
    phase: 'Failed',
    steps: stepsAt(3, 'RefNotFound', ['fatal: Remote branch release not found in upstream origin']),
    source: { managed: false, url: 'https://github.com/example-org/broken-docs', ref: 'release', path: '', commit: '', hasToken: false, tokenSecret: '', webURL: '', previewsAvailable: true, webhookConfigured: false },
  }),
  ws('orders-node', 'Orders back-end', 'Running', allReady(), {
    template: 'backend-node',
    kind: 'custom',
    file: '',
    command: 'node server.js',
    redeployable: true,
    source: { managed: false, url: 'https://git.example.org/example-org/orders', ref: 'main', path: '', commit: '9f8e7d6c5b4a39281706f5e4d3c2b1a098765432', hasToken: true, tokenSecret: '', webURL: '', previewsAvailable: false, webhookConfigured: false },
  }),
  ws('page', 'Landing page', 'Running', allReady(), { template: 'static-site', kind: 'static', file: 'pages/index.html', redeployable: true }),
  // A static site whose npm build failed: the Build step carries the build's log.
  repoApp('team-blog', {
    displayName: 'Team blog',
    template: 'static-site',
    kind: 'static',
    file: '',
    phase: 'Failed',
    steps: stepsAt(3, 'BuildFailed', NPM_ERRORS, SITE_TYPES),
    source: { managed: false, url: 'https://github.com/example-org/team-blog', ref: '', path: '', commit: '', hasToken: false, tokenSecret: '', webURL: '', previewsAvailable: true, webhookConfigured: false },
  }),
  ws('root-web', 'Root image', 'Failed', stepsAt(3, 'ImageRunsAsRoot', [
    'container app waiting: CreateContainerConfigError: container has runAsNonRoot and image will run as root (pod: "alice-root-web_javo-apps(5f1c)", container: app)',
  ]), { template: 'container', kind: 'container', file: '', image: 'traefik/whoami:v1.11', port: 80 }),
]

const dirEntry = (name: string) => ({ name, kind: 'folder' as const, size: 0, modified: '2026-11-02T09:00:00Z' })
const fileEntry = (name: string, size = 2048) => ({ name, kind: 'file' as const, size, modified: '2026-10-30T11:02:00Z' })
const folders: Record<string, { name: string; kind: 'file' | 'folder'; size: number; modified: string }[]> = {
  '': [
    ...['.aws', '.claude', '.config', '.javo', '.ssh', 'Documents', 'Downloads', 'data', 'notebooks', 'projects', 'sales'].map(dirEntry),
    fileEntry('.bashrc', 220),
    fileEntry('.gitconfig', 180),
    fileEntry('README.md'),
  ],
  '.aws': [fileEntry('config', 310)],
  '.claude': [fileEntry('settings.json', 640)],
  '.config': ['gh', 'ghostty', 'javo'].map(dirEntry),
  '.config/gh': [fileEntry('hosts.yml', 120)],
  '.config/ghostty': [fileEntry('config', 900)],
  '.config/javo': [],
  '.javo': [],
  '.ssh': [fileEntry('config', 400), fileEntry('known_hosts', 5200)],
  Documents: [dirEntry('contracts'), fileEntry('notes.md')],
  'Documents/contracts': [fileEntry('acme.pdf', 482000)],
  Downloads: [fileEntry('report.zip', 9400000)],
  data: ['customers', 'sales-2026'].map(dirEntry),
  'data/customers': [fileEntry('people.csv', 730000)],
  'data/sales-2026': [fileEntry('q1.csv', 1200000), fileEntry('q2.csv', 1400000)],
  projects: ['marketing-site', 'sales-dashboard', 'shared-lib'].map(dirEntry),
  'projects/marketing-site': [fileEntry('index.html', 5100)],
  'projects/sales-dashboard': [dirEntry('tests'), fileEntry('app.py', 4096), fileEntry('load.py', 2100)],
  'projects/sales-dashboard/tests': [fileEntry('test_load.py', 1500)],
  'projects/shared-lib': [dirEntry('src'), fileEntry('README.md')],
  'projects/shared-lib/src': [fileEntry('utils.py', 3300)],
  notebooks: [fileEntry('forecast.ipynb', 88000), fileEntry('scratch.ipynb', 12000)],
  plots: [{ name: 'app.py', kind: 'file', size: 92, modified: '2026-10-30T11:02:00Z' }],
  'sales/pages': [],
  sales: [
    { name: 'pages', kind: 'folder', size: 0, modified: '2026-10-29T10:00:00Z' },
    { name: 'app.py', kind: 'file', size: 4096, modified: '2026-10-30T11:02:00Z' },
    { name: 'utils.py', kind: 'file', size: 2100, modified: '2026-10-29T10:00:00Z' },
    { name: 'pixi.toml', kind: 'file', size: 900, modified: '2026-10-25T10:00:00Z' },
    { name: 'sales.csv', kind: 'file', size: 18874368, modified: '2026-10-27T10:00:00Z' },
  ],
}

// ?samples=copied: an app has started before, so the samples are already in the home.
if (new URLSearchParams(window.location.search).get('samples') === 'copied') {
  const dir = (name: string) => ({ name, kind: 'folder' as const, size: 0, modified: '2026-10-28T09:00:00Z' })
  const file = (name: string, size: number) => ({ name, kind: 'file' as const, size, modified: '2026-10-28T09:00:00Z' })
  folders[''].splice(3, 0, dir('samples'))
  folders.samples = [dir('claude-code'), dir('jupyterlab'), dir('streamlit')]
  folders['samples/streamlit'] = [file('app.py', 3100), file('sales.csv', 52000), file('pixi.toml', 400)]
  folders['samples/claude-code'] = [dir('.claude'), file('README.md', 1800), file('hello.js', 240)]
}

// Canned Kubernetes events (oldest first) and app log lines per app.
const T0 = Date.parse('2026-10-30T12:00:00Z')
const at = (s: number) => new Date(T0 + s * 1000).toISOString()
const ev = (s: number, step: string, reason: string, message: string, type = 'Normal', count = 1) => ({ step, time: at(s), type, reason, message, count })
const startEvents = [
  ev(0, 'HomeReady', 'ProvisioningSucceeded', 'Successfully provisioned volume pvc-7f3a for claim javo-apps/home-alice'),
  ev(1, 'Scheduled', 'Scheduled', 'Successfully assigned javo-apps/alice-sales-app to node-1'),
  ev(2, 'HomeReady', 'SuccessfulAttachVolume', 'AttachVolume.Attach succeeded for volume "pvc-7f3a"'),
  ev(3, 'ImageReady', 'Pulling', 'Pulling image "javo-streamlit:dev"'),
  ev(30, 'ImageReady', 'Pulled', 'Successfully pulled image "javo-streamlit:dev" in 27.1s (27.1s including waiting). Image size: 412 MB.'),
  ev(31, 'Started', 'Created', 'Created container: app'),
  ev(31, 'Started', 'Started', 'Started container app'),
  ev(33, 'Ready', 'Unhealthy', 'Readiness probe failed: Get "http://10.42.0.17:8501/u/alice/sales-app/": dial tcp 10.42.0.17:8501: connect: connection refused', 'Warning', 3),
]
const events: Record<string, unknown[]> = {
  'sales-app': startEvents.slice(0, 5),
  'research-lab': startEvents,
  churn: [
    ...startEvents.slice(0, 7),
    ev(40, 'Started', 'BackOff', 'Back-off restarting failed container app in pod alice-churn', 'Warning', 6),
  ],
  report: [ev(1, 'Scheduled', 'FailedScheduling', '0/3 nodes are available: 3 Insufficient cpu. preemption: 0/3 nodes are available: 3 No preemption victims found for incoming pod.', 'Warning', 4)],
  model: [
    ...startEvents.slice(0, 4),
    ev(5, 'ImageReady', 'Failed', 'Failed to pull image "registry.example.org/model:1": manifest unknown', 'Warning', 2),
    ev(6, 'ImageReady', 'BackOff', 'Back-off pulling image "registry.example.org/model:1"', 'Warning', 5),
  ],
  'team-blog': [
    ...startEvents.slice(0, 4),
    ev(18, 'Built', 'Started', 'Started container build'),
    ev(26, 'Built', 'BackOff', 'Back-off restarting failed container build in pod alice-team-blog', 'Warning', 3),
  ],
}
// Real line shapes: Streamlit, Jupyter Server (tornado LogFormatter, coloured
// prefix when it thinks it has a terminal), a Python traceback, Go slog/zap
// lines and a Go panic.
const ESC = '\x1b'
const streamlitLines = [
  '',
  '  You can now view your Streamlit app in your browser.',
  '',
  '  URL: http://0.0.0.0:8501/u/alice/sales-app/',
  '',
  "2026-10-30 12:00:33.412 WARNING streamlit.runtime.scriptrunner_utils.script_run_context: Thread 'MainThread': missing ScriptRunContext! This warning can be ignored when running in bare mode.",
  '2026-10-30 12:00:34.020 Uncaught app execution',
  'Traceback (most recent call last):',
  '  File "/opt/pixi/envs/default/lib/python3.12/site-packages/streamlit/runtime/scriptrunner/exec_code.py", line 121, in exec_func_with_error_handling',
  '    result = func()',
  '  File "/home/alice/sales/app.py", line 18, in <module>',
  '    totals = df.groupby("region")["revenue"].sum()',
  "KeyError: 'region'",
  '<script>alert("log lines are text")</script>',
]
const jupyterLines = [
  `${ESC}[32m[I 2026-10-30 12:00:31.104 ServerApp]${ESC}(B${ESC}[m jupyter_lsp | extension was successfully loaded.`,
  '[I 2026-10-30 12:00:31.311 ServerApp] Serving notebooks from local directory: /home/alice',
  '[I 2026-10-30 12:00:31.311 ServerApp] Jupyter Server 2.14.2 is running at:',
  '[I 2026-10-30 12:00:31.311 ServerApp] http://research-lab:8888/u/alice/research-lab/lab',
  '[D 2026-10-30 12:00:31.402 ServerApp] Searching [\'/home/alice\', \'/opt/pixi/envs/default/etc/jupyter\'] for config files',
  '[W 2026-10-30 12:00:32.950 ServerApp] 404 GET /u/alice/research-lab/api/kernels/4f1c2a7e-0b8d-4c5e-9a61-2f3d7e8b9c10 (alice@10.42.0.1) 1.52ms referer=None',
  '[I 2026-10-30 12:00:33.120 ServerApp] 201 POST /u/alice/research-lab/api/sessions (alice@10.42.0.1) 48.31ms',
  '[I 2026-10-30 12:00:33.188 KernelManager] Kernel started: 4f1c2a7e-0b8d-4c5e-9a61-2f3d7e8b9c10',
  `${ESC}[31m[E 2026-10-30 12:00:40.004 ServerApp]${ESC}(B${ESC}[m 500 GET /u/alice/research-lab/api/contents/sales/data.parquet?content=1 (alice@10.42.0.1) 12.10ms referer=http://research-lab:8888/u/alice/research-lab/lab`,
  '    Traceback (most recent call last):',
  '      File "/opt/pixi/envs/default/lib/python3.12/site-packages/tornado/web.py", line 1790, in _execute',
  '        result = await result',
  '    UnicodeDecodeError: \'utf-8\' codec can\'t decode byte 0x8b in position 1: invalid start byte',
  '[I 2026-10-30 12:00:41.300 ServerApp] Saving file at /sales/explore.ipynb',
]
const goLines = [
  'time=2026-10-30T12:00:31.002Z level=INFO msg="listening" addr=:8080 version=1.4.2',
  '{"level":"info","ts":1730289632.118,"caller":"orders/handler.go:88","msg":"request","method":"GET","path":"/u/alice/orders-api/v1/orders","status":200,"duration":0.0042}',
  'time=2026-10-30T12:00:33.410Z level=WARN msg="slow query" table=orders duration=1.82s rows=48210',
  '{"level":"error","ts":1730289634.551,"caller":"orders/store.go:131","msg":"insert failed","error":"pq: duplicate key value violates unique constraint \\"orders_pkey\\"","status":500}',
  'time=2026-10-30T12:00:35.000Z level=DEBUG msg="cache refresh" entries=1204',
]
const goPanic = [
  'time=2026-10-30T11:58:02.513Z level=INFO msg="listening" addr=:8080 version=1.4.2',
  'panic: runtime error: invalid memory address or nil pointer dereference',
  '[signal SIGSEGV: segmentation violation code=0x1 addr=0x18 pc=0x6f2b1c]',
  '',
  'goroutine 37 [running]:',
  'main.(*Store).Insert(0x0, {0x8a1c28, 0xc000134000}, 0xc0001b2000)',
  '\t/src/orders/store.go:131 +0x3c',
  'net/http.HandlerFunc.ServeHTTP(0xc0000a6040, {0x8a3d10, 0xc0001c8000}, 0xc0001ba000)',
  '\t/usr/local/go/src/net/http/server.go:2220 +0x29',
  'exit status 2',
]
// Bokeh's default "%(asctime)s %(message)s", as `bokeh serve` prints it.
const bokehLines = [
  '2026-10-31 10:07:18,494 Starting Bokeh server version 3.9.2 (running on Tornado 6.6)',
  '2026-10-31 10:07:18,497 User authentication hooks NOT provided (default user enabled)',
  '2026-10-31 10:07:18,500 Bokeh app running at: http://localhost:8080/u/alice/plots/app',
  '2026-10-31 10:07:18,500 Starting Bokeh server with process id: 1',
  '2026-10-31 10:07:25,123 200 GET /u/alice/plots/app (10.244.0.5) 120.45ms',
  '2026-10-31 10:07:25,456 WebSocket connection opened',
  '2026-10-31 10:07:25,457 ServerConnection created',
]
const logLines: Record<string, string[]> = {
  plots: bokehLines,
  'sales-app': streamlitLines.slice(0, 5),
  'research-lab': jupyterLines,
  churn: [
    "2026-10-30 12:00:31.880 Uncaught app execution",
    'Traceback (most recent call last):',
    '  File "/home/alice/sales/app.py", line 3, in <module>',
    '    import plotly.express as px',
    "ModuleNotFoundError: No module named 'plotly'",
  ],
  'orders-api': goLines,
}
const previousLines: Record<string, string[]> = { 'orders-api': goPanic, churn: streamlitLines }
// The whole output of a failed npm build, as the build container wrote it.
const npmLog = [
  'npm error code EUSAGE',
  'npm error',
  'npm error The `npm ci` command can only install with an existing package-lock.json or',
  'npm error npm-shrinkwrap.json with lockfileVersion >= 1. Run an install with npm@5 or',
  'npm error later to generate a package-lock.json file, then try again.',
  'npm error',
  'npm error Clean install a project',
  'npm error',
  'npm error Usage:',
  'npm error npm ci',
  'npm error',
  'npm error Run "npm help ci" for more info',
  'npm error A complete log of this run can be found in: /tmp/npm/_logs/2026-11-02T09_05_34_949Z-debug-0.log',
]
const buildLines = (name: string) => (name === 'team-blog' ? npmLog : []).map((text, i) => ({ time: at(20 + i / 10), text }))

const lines = (name: string, previous = false) =>
  ((previous ? previousLines[name] : logLines[name]) ?? []).map((text, i) => ({ time: at(31 + i), text }))

// The live log stream: replays the app's lines, then adds one every second.
class MockEventSource extends EventTarget {
  onopen: ((e: Event) => void) | null = null
  onerror: ((e: Event) => void) | null = null
  readyState = 0
  private timer = 0
  constructor(url: string | URL) {
    super()
    const name = String(url).match(/\/api\/workspaces\/([^/]+)\/logs\/stream/)?.[1] ?? ''
    setTimeout(() => {
      this.readyState = 1
      this.onopen?.(new Event('open'))
      const send = (l: unknown) => this.dispatchEvent(new MessageEvent('line', { data: JSON.stringify(l) }))
      lines(name).forEach(send)
      if (name !== 'research-lab') return
      let n = 0
      this.timer = window.setInterval(() => {
        const ms = (12 + (n % 7) * 3.7).toFixed(2)
        const text = `[I ${new Date().toISOString().replace('T', ' ').slice(0, 23)} ServerApp] 200 GET /u/alice/research-lab/api/kernels?${++n} (alice@10.42.0.1) ${ms}ms`
        send({ time: new Date().toISOString(), text })
      }, 1000)
    }, 50)
  }
  close() {
    this.readyState = 2
    clearInterval(this.timer)
  }
}
Object.assign(window, { EventSource: MockEventSource })

// papermill's own output for a run that fails in cell 14.
const papermillLog = [
  'Input Notebook:  /home/alice/reports/sales.ipynb',
  'Output Notebook: /home/alice/reports/runs/run-3.ipynb',
  'Executing notebook with kernel: python3',
  'Executing:  65%|██████▌   | 13/20 [00:04<00:02,  3.10cell/s]',
  'Traceback (most recent call last):',
  '  File "/opt/pixi/envs/default/bin/papermill", line 10, in <module>',
  '    sys.exit(papermill())',
  '  File "/opt/pixi/envs/default/lib/python3.12/site-packages/papermill/execute.py", line 251, in raise_for_execution_errors',
  '    raise error',
  'papermill.exceptions.PapermillExecutionError: ',
  '---------------------------------------------------------------------------',
  'Exception encountered at "In [14]":',
  "KeyError: 'region'",
  '',
].join('\n')

// papermill's output for a run that went through.
const papermillDone = [
  'Input Notebook:  /home/alice/reports/sales.ipynb',
  'Output Notebook: /home/alice/reports/runs/run-2.ipynb',
  'Executing notebook with kernel: python3',
  'Executing: 100%|██████████| 20/20 [00:06<00:00,  3.22cell/s]',
  'Wrote jobs/weekly-report/run-2/output.html',
  '',
].join('\n')

// ?files=starting|busy|stale shows the picker's waiting, failure and updating states.
const filesMode = new URLSearchParams(window.location.search).get('files')
// ?empty=1 shows a user with no apps.
// ?embed=1: every app has an address of its own, and the web UI may frame it (HomeView.embedApps).
const embedApps = new URLSearchParams(window.location.search).get('embed') === '1'
if (embedApps) for (const a of apps) if (a.url) a.url = `/sample-app.html?app=${encodeURIComponent(a.displayName || a.name)}`
const listed = new URLSearchParams(window.location.search).get('empty') === '1' ? [] : apps

// alice's API tokens; ?tokens=none shows the empty list, ?docs=0 hides the API docs link.
const tokenParams = new URLSearchParams(window.location.search)
const aiParams = tokenParams
let sharingView = {
  access: 'Restricted',
  maxAccess: 'Public',
  apiAccess: 'None',
  users: [{ id: 'bob-5e6f7a8b', displayName: 'Bob', email: 'bob@example.com' }],
  groups: [],
  link: 'https://apps.example.com/u/alice/churn/',
  levels: [
    { value: 'Restricted', label: 'Only people added' },
    { value: 'SignedIn', label: 'Anyone signed in' },
    { value: 'Public', label: 'Anyone with the link' },
  ],
}
const tokens: { id: string; name: string; scope: 'read' | 'read-write'; prefix: string; createdAt: string; lastUsedAt?: string; expiresAt?: string; app?: string }[] =
  tokenParams.get('tokens') === 'none'
    ? []
    : [
        { id: 'tok-4', name: 'Agent login', scope: 'read-write', prefix: 'javo_9d2e4a71_', createdAt: at(-1800), lastUsedAt: at(-60), expiresAt: at(3600 * 7.5) },
        { id: 'tok-3', name: 'agent', scope: 'read-write', prefix: 'javo_51c08f2b_', createdAt: at(-86400 * 2), app: 'agent' },
        { id: 'tok-2', name: 'ci', scope: 'read-write', prefix: 'javo_b24e6d90_', createdAt: at(-86400 * 12), lastUsedAt: at(-86400), expiresAt: at(86400 * 78) },
        { id: 'tok-1', name: 'laptop', scope: 'read', prefix: 'javo_7f3a9c1e_', createdAt: at(-86400 * 40), lastUsedAt: at(-3600) },
      ]
// alice's secrets (names only: the API never returns a value); ?secrets=none shows the empty list.
type Use = { name: string; displayName: string }
const secrets: { name: string; note: string; createdAt: string; updatedAt: string; apps: Use[]; jobs: Use[] }[] =
  tokenParams.get('secrets') === 'none'
    ? []
    : [
        { name: 'OPENAI_KEY', note: 'Team billing account', createdAt: at(-86400 * 30), updatedAt: at(-86400 * 3), apps: [{ name: 'plots', displayName: 'Plot explorer' }], jobs: [] },
        {
          name: 'WAREHOUSE_PASSWORD', note: 'Read-only warehouse user', createdAt: at(-86400 * 20), updatedAt: at(-86400 * 20),
          apps: [{ name: 'plots', displayName: 'Plot explorer' }], jobs: [{ name: 'weekly-report', displayName: 'Weekly report' }],
        },
        { name: 'SLACK_WEBHOOK_URL', note: '', createdAt: at(-86400 * 2), updatedAt: at(-86400 * 2), apps: [], jobs: [] },
        { name: 'GH_DOCS_TOKEN', note: 'Read-only token for example-org', createdAt: at(-86400 * 9), updatedAt: at(-86400 * 9), apps: [{ name: 'private-docs', displayName: 'Private docs' }], jobs: [] },
      ]
// The weekly report's runs get the warehouse password; changing its secrets changes this copy.
const weekly = { ...weeklyDetail, env: [{ name: 'PGPASSWORD', secret: 'WAREHOUSE_PASSWORD' }, { name: 'REGION', value: 'emea' }] }
const hex = (n: number) => Array.from(crypto.getRandomValues(new Uint8Array(n)), (b) => b.toString(16).padStart(2, '0')).join('')
// Connector policy (Admin, Policies): the example rules of deploy/policy/examples as the gateway describes them, with
// one more check on Greenhouse that has no words, to show a check only its Rego says.
// ?policies=broken answers as if a newer version of the files did not load.
const exampleRule = (id: string, effect: 'deny' | 'require_approval', title: string, description: string, connector: string, tools: string[], conditions: { kind?: 'connector' | 'tool' | 'group' | 'approval'; negated?: boolean; values?: string[]; text?: string; rego?: string }[], body: string) => {
  const [file, line] = id.split(':')
  const source = `# METADATA\n# title: ${title}\n# description: ${description}\n${effect} contains rego.metadata.rule() if {\n${body}\n}`
  return { id, package: `tapas.rules.${file.replace('.rego', '')}`, effect, title, description, file, line: Number(line), connectors: [connector], tools, conditions, source }
}
const policyRules = [
  exampleRule(
    'email.rego:9',
    'require_approval',
    'Email sends need approval',
    "An email leaves the company in the person's name, so they approve each send in the browser first.",
    'gmail',
    ['send_draft', 'send_email', 'send_message'],
    [
      { kind: 'connector', values: ['gmail'], text: 'The connector is gmail', rego: 'input.where.connector == "gmail"' },
      { kind: 'tool', values: ['send_draft', 'send_email', 'send_message'], text: 'The tool is one of send_draft, send_email, send_message', rego: 'input.where.tool in send' },
      { kind: 'approval', negated: true, text: 'The call is not approved yet', rego: 'not input.approval' },
    ],
    '\tinput.where.connector == "gmail"\n\tinput.where.tool in send\n\tnot input.approval',
  ),
  exampleRule(
    'frames.rego:10',
    'require_approval',
    'Frames changes need approval',
    'A Frame is shared context the whole organization reads, so a person approves each change to one in the browser.',
    'frames',
    ['create_frame', 'update_frame'],
    [
      { kind: 'connector', values: ['frames'], text: 'The connector is frames', rego: 'input.where.connector == "frames"' },
      { kind: 'tool', values: ['create_frame', 'update_frame'], text: 'The tool is one of create_frame, update_frame', rego: 'input.where.tool in write' },
      { kind: 'approval', negated: true, text: 'The call is not approved yet', rego: 'not input.approval' },
    ],
    '\tinput.where.connector == "frames"\n\tinput.where.tool in write\n\tnot input.approval',
  ),
  exampleRule(
    'greenhouse.rego:6',
    'deny',
    'Only recruiting uses Greenhouse',
    "Greenhouse holds candidates' personal data, so only people in the recruiting group may use it through an agent.",
    'greenhouse',
    [],
    [
      { kind: 'connector', values: ['greenhouse'], text: 'The connector is greenhouse', rego: 'input.where.connector == "greenhouse"' },
      { kind: 'group', negated: true, values: ['recruiting'], text: 'The person is not in the recruiting group', rego: 'not "recruiting" in input.who.groups' },
      { rego: 'count(input.what.arguments) < 100' },
    ],
    '\tinput.where.connector == "greenhouse"\n\tnot "recruiting" in input.who.groups\n\tcount(input.what.arguments) < 100',
  ),
]
const policySet = {
  revision: 'c177efd6afde',
  files: policyRules.map((r) => ({ name: r.file, source: `package ${r.package}\n\n${r.source}\n` })),
  rules: policyRules,
  ...(params.get('policies') === 'broken'
    ? { failed: { revision: '9d1e0b77a2c4', error: '1 error occurred: slack.rego:7: rego_parse_error: unexpected eof token\n\tdeny contains\n\t            ^' } }
    : {}),
}
// How each check of a mock rule goes for a call: the checks the mock rules have, read by their kind.
function traceRule(r: (typeof policyRules)[number], b: { connector: string; tool: string; groups?: string[]; approved?: boolean }) {
  let held = true
  const checks = r.conditions.map((c) => {
    if (!held) return 'skipped'
    const ok =
      c.kind === 'connector'
        ? (c.values ?? []).includes(b.connector)
        : c.kind === 'tool'
          ? (c.values ?? []).includes(b.tool)
          : c.kind === 'group'
            ? (b.groups ?? []).includes((c.values ?? [])[0]) !== !!c.negated
            : c.kind === 'approval'
              ? !!b.approved !== !!c.negated
              : true
    held = ok
    return ok ? 'held' : 'failed'
  })
  return { rule: r.id, held, checks }
}
function tryPolicy(b: { connector: string; tool: string; groups?: string[]; approved?: boolean; rule?: string }) {
  const traces = policyRules.map((r) => traceRule(r, b))
  const hit = policyRules.filter((_, i) => traces[i].held)
  const deny = hit.filter((r) => r.effect === 'deny')
  const rules = deny.length ? deny : hit
  const trace = b.rule ? traces.find((t) => t.rule === b.rule) : undefined
  if (!rules.length) return { effect: 'allow', rules: [], revision: policySet.revision, ...(trace ? { trace } : {}) }
  return {
    effect: rules[0].effect,
    reason: rules.map((r) => r.description).join('; '),
    rules: rules.map((r) => ({ id: r.id, title: r.title })),
    revision: policySet.revision,
    ...(trace ? { trace } : {}),
  }
}

// Connectors (Admin, Connectors). ?connectors=off answers as a platform with connectors.enabled false.
const connectorsOff = params.get('connectors') === 'off'
// Each connector's redirect address is this followed by its slug.
const connectorRedirect = `${window.location.origin}/settings/connections/callback/`
// The catalogue the gateway ships (internal/connectors/catalog), so the mock shows the real entries and logos.
const connectorCatalog: CatalogEntry[] = (JSON.parse(catalogJSON) as { entries: Omit<CatalogEntry, 'oauth'>[] }).entries.map((e) => ({ oauth: {}, ...e }))
type MockConnector = Record<string, unknown> & { id: string; rev: string; slug: string; name: string; oauth: Record<string, unknown> }
let connectorRev = 10
/** What the memory service holds about the signed-in person, newest first. */
const memories = [
  { id: 'mem-1', text: 'Name is Ada, a data engineer on the forecasting team', createdAt: '2026-12-02T09:00:00Z', updatedAt: '2026-12-02T09:00:00Z' },
  { id: 'mem-2', text: 'Prefers Polars over pandas', createdAt: '2026-12-01T09:00:00Z', updatedAt: '2026-12-01T09:00:00Z' },
  { id: 'mem-3', text: 'Wants answers short, with the code first', createdAt: '2026-11-29T09:00:00Z', updatedAt: '2026-12-01T09:00:00Z' },
  { id: 'mem-4', text: 'Deploys go to the staging cluster before production', createdAt: '2026-11-27T09:00:00Z', updatedAt: '2026-11-27T09:00:00Z' },
  { id: 'mem-5', text: 'Uses Python 3.13 and uv for new projects', createdAt: '2026-11-25T09:00:00Z', updatedAt: '2026-11-25T09:00:00Z' },
  { id: 'mem-6', text: "Charts should use the team's blue and amber palette", createdAt: '2026-11-22T09:00:00Z', updatedAt: '2026-11-22T09:00:00Z' },
  { id: 'mem-7', text: 'Writes commit messages as conventional commits', createdAt: '2026-11-20T09:00:00Z', updatedAt: '2026-11-20T09:00:00Z' },
  { id: 'mem-8', text: 'Works in the US Eastern time zone', createdAt: '2026-11-18T09:00:00Z', updatedAt: '2026-11-18T09:00:00Z' },
  { id: 'mem-9', text: 'Reviews happen on Thursdays, so finish drafts by Wednesday', createdAt: '2026-11-15T09:00:00Z', updatedAt: '2026-11-15T09:00:00Z' },
]

/** The organization's Frames the signed-in person may read, as list_frames and get_frame answer. */
const mockFrames = [
  {
    name: 'brand-voice',
    version: '1.2.0',
    parents: [] as { ref: string; name: string; version: string }[],
    description: 'How we write: tone, words to use and avoid',
    markdown: '# Brand voice\n\nWrite plainly. Short sentences, active voice.\n\n## Words\n\n- Say **app**, not *application*.\n- Say **workflow**, not *pipeline*.\n\n## Avoid\n\n- Jargon a customer would not use.\n- Exclamation marks.',
  },
  {
    name: 'forecasting-team',
    version: '0.4.0',
    description: 'Goals, owners and the models the forecasting team runs',
    parents: [
      { ref: 'acme/brand-voice', name: 'brand-voice', version: '1.2.0' },
      { ref: 'acme/nebari-platform', name: 'nebari-platform', version: '0.3.1' },
    ],
    markdown: '# Forecasting team\n\n## Goals\n\nWeekly demand forecasts for every region, ready by Monday 9:00.\n\n## Rules\n\n1. Every model has an owner.\n2. A forecast that misses by more than 15% is reviewed on Thursday.',
  },
  {
    name: 'nebari-platform',
    version: '0.3.1',
    description: 'Terms: app, job, template, workflow',
    parents: [{ ref: 'nebari/glossary', name: 'glossary', version: '2.0.0' }],
    markdown: '# Nebari platform\n\n| Term | Meaning |\n| --- | --- |\n| App | Something that runs and has an address |\n| Job | Work that runs on a schedule and stops |\n| Template | What an app or job is made from |',
  },
]

const connectors: MockConnector[] = [
  {
    id: 'c-1', rev: 'r-1', catalogId: 'slack', slug: 'slack', name: 'Slack', url: 'https://mcp.example.org/slack', enabled: true,
    oauth: { clientId: 'client-1', secretStored: true, registration: 'static', authorizeUrl: '', tokenUrl: '', revokeUrl: '' },
    scopes: ['channels:read', 'chat:write'], allowedGroups: ['data-science', 'ops'], toolModes: { list_channels: 'read', search: 'read' },
    tools: [
      { name: 'list_channels', description: 'List the channels you can see', readOnlyHint: true },
      { name: 'search', description: 'Search messages', readOnlyHint: true },
      { name: 'read_thread', description: 'Read a thread', readOnlyHint: true },
      { name: 'post_message', description: 'Post a message to a channel', readOnlyHint: false },
    ],
    redirectUri: connectorRedirect + 'slack', updatedAt: at(-86400 * 3),
  },
  {
    id: 'c-2', rev: 'r-2', catalogId: '', slug: 'wiki', name: 'Company wiki', url: 'https://wiki.example.org/mcp', enabled: false,
    oauth: { clientId: '', secretStored: false, registration: '', authorizeUrl: '', tokenUrl: '', revokeUrl: '' },
    scopes: [], allowedGroups: ['*'], toolModes: {}, tools: [], redirectUri: connectorRedirect + 'wiki', updatedAt: at(-86400),
  },
  {
    id: 'c-3', rev: 'r-3', catalogId: 'github', slug: 'github', name: 'GitHub', url: 'https://mcp.example.org/github', enabled: true,
    oauth: { clientId: 'client-3', secretStored: true, registration: 'static', authorizeUrl: '', tokenUrl: '', revokeUrl: '' },
    scopes: ['repo'], allowedGroups: ['*'], toolModes: { list_issues: 'read' },
    tools: [
      { name: 'list_issues', description: 'List issues in a repository', readOnlyHint: true },
      { name: 'create_issue', description: 'Open an issue', readOnlyHint: false },
    ],
    redirectUri: connectorRedirect + 'github', updatedAt: at(-86400 * 5),
  },
  {
    id: 'c-4', rev: 'r-4', catalogId: 'notion', slug: 'notion', name: 'Notion', url: 'https://mcp.example.org/notion', enabled: true,
    oauth: { clientId: '', secretStored: false, registration: 'dynamic', authorizeUrl: '', tokenUrl: '', revokeUrl: '' },
    scopes: [], allowedGroups: ['*'], toolModes: { search: 'read' },
    tools: [{ name: 'search', description: 'Search pages', readOnlyHint: true }],
    redirectUri: connectorRedirect + 'notion', updatedAt: at(-86400 * 8),
  },
]
// An app shared with you that asks to call GitHub as you.
// ?appCalls=agreed starts allowed, ?appCalls=unavailable with one you allowed that cannot call now.
let appAsk: Ask = {
  app: { id: 'a-board', name: 'board', displayName: 'Team board', owner: 'bob-1f2e3d4c', ownerName: 'Bob' },
  plan: 'mock-plan-1',
  calls: [
    { tool: 'github__list_issues', connector: 'github', connectorName: 'GitHub', mode: 'read' },
    { tool: 'github__create_issue', connector: 'github', connectorName: 'GitHub', mode: 'write' },
    { tool: 'github__merge_pull_request', connector: 'github', connectorName: 'GitHub', mode: 'write' },
  ],
  rules: [{ tool: 'github__merge_pull_request', title: 'Limits on merge_pull_request', description: 'Only to repository "docs".' }],
  until: at(86400 * 30),
  agreed: ['agreed', 'unavailable'].includes(params.get('appCalls') ?? ''),
}
// Who connected what. A sign-in leaves the page for the vendor and comes back with a fresh
// mock, so this is kept in the tab's session storage. Keyed by connector id.
// ?connections=none starts with nothing connected.
type MockConnection = { connectedAt: string; status: 'active' | 'needs_reauth' }
const CONNECTIONS_KEY = 'javo.mock.connections'
const connectionsStart: Record<string, MockConnection> =
  params.get('connections') === 'none'
    ? {}
    : {
        'c-1': { connectedAt: at(-86400 * 6), status: 'active' },
        'c-3': { connectedAt: at(-86400 * 40), status: 'needs_reauth' },
        'c-4': { connectedAt: at(-86400 * 8), status: 'active' },
      }
function readConnections(): Record<string, MockConnection> {
  try {
    const raw = window.sessionStorage.getItem(CONNECTIONS_KEY)
    return raw ? (JSON.parse(raw) as Record<string, MockConnection>) : connectionsStart
  } catch {
    return connectionsStart
  }
}
const mockConnections = params.get('connections') === 'none' ? {} : readConnections()
function saveConnections() {
  try {
    window.sessionStorage.setItem(CONNECTIONS_KEY, JSON.stringify(mockConnections))
  } catch {
    // Nothing kept: the next page load starts over.
  }
}
// Each connector's shared accounts, by connector id (never a key), and the one the person chose
// instead of their own. ?shared=none starts with none.
type MockShared = { id: string; rev: string; name: string; account: string; confirmed: boolean; credential: 'oauth' | 'key'; header?: string; groups: string[]; connectedBy: string; connectedAt: string; state: string }
const mockShared: Record<string, MockShared[]> =
  params.get('shared') === 'none'
    ? {}
    : {
        'c-1': [
          { id: 's-1', rev: 'r-1', name: 'Alerts bot', account: '', confirmed: true, credential: 'key', header: 'X-Api-Key', groups: ['*'], connectedBy: 'alice', connectedAt: at(-86400 * 3), state: 'connected' },
          { id: 's-2', rev: 'r-1', name: 'Sales', account: 'sales@example.com', confirmed: true, credential: 'oauth', groups: ['sales'], connectedBy: 'alice', connectedAt: at(-86400 * 2), state: 'connected' },
          { id: 's-3', rev: 'r-1', name: 'Support', account: 'support@example.com', confirmed: false, credential: 'oauth', groups: ['support'], connectedBy: 'alice', connectedAt: at(-3600), state: 'connected' },
        ],
      }
const mockUsing: Record<string, string> = {}
const sharedOf = (c: MockConnector) => mockShared[c.id] ?? []
function addShared(c: MockConnector, s: Omit<MockShared, 'id' | 'rev' | 'confirmed' | 'connectedBy' | 'connectedAt' | 'state'>) {
  mockShared[c.id] = [...sharedOf(c), { ...s, id: `s-${hex(4)}`, rev: 'r-1', confirmed: false, connectedBy: me.id, connectedAt: new Date().toISOString(), state: 'connected' }]
}
// The admin view of c with how many people connected it, as the gateway answers it.
function withConnections(c: MockConnector): MockConnector {
  return { ...c, connections: mockConnections[c.id] ? 3 : 2, shared: sharedOf(c) }
}
// The member view of c, as GET /api/connectors answers it.
function myConnector(c: MockConnector) {
  const conn = mockConnections[c.id]
  const modes = (c.toolModes ?? {}) as Record<string, string>
  const tools = ((c.tools ?? []) as { name: string }[])
    .map((t) => ({ name: `${c.slug}__${t.name}`, mode: modes[t.name] ?? 'write' }))
    .filter((t) => t.mode !== 'off')
  return {
    id: c.id, catalogId: c.catalogId ?? '', slug: c.slug, name: c.name, connected: !!conn,
    state: !conn ? 'not_connected' : conn.status === 'needs_reauth' ? 'needs_reconnect' : 'connected',
    ...(conn ? { status: conn.status, connectedAt: conn.connectedAt, stateSince: conn.connectedAt } : {}),
    connectUrl: `${window.location.origin}/settings/connections`, tools,
    shared: sharedOf(c).filter((s) => s.confirmed).map(({ id, name, account, state }) => ({ id, name, account, state })),
    using: mockUsing[c.id] ?? '',
  }
}
// The vendor's sign-in, faked: it sends the browser straight back to the callback with a state and code.
// A state naming a connector the mock no longer has answers as an expired sign-in.
const mockAuthorize = (c: MockConnector) =>
  `${connectorRedirect}${c.slug}?state=mock-${c.id}&code=mock-code-${hex(4)}&iss=${encodeURIComponent('https://auth.example.org')}`
// The admin connector the mock answers for a request body, as the gateway would store it (the secret is never returned).
function connectorFrom(b: Record<string, unknown>, prev?: MockConnector): MockConnector {
  const entry = connectorCatalog.find((e) => e.id === (prev?.catalogId ?? b.catalogId))
  const o = (b.oauth ?? {}) as Record<string, string>
  const clientId = o.clientId ?? ''
  const secretStored = clientId !== '' && (!!o.clientSecret || (!!prev?.oauth.secretStored && prev.oauth.clientId === clientId))
  return {
    id: prev?.id ?? `c-${hex(4)}`,
    rev: `r-${++connectorRev}`,
    catalogId: prev?.catalogId ?? b.catalogId ?? '',
    slug: prev?.slug ?? String(b.slug ?? entry?.slug ?? ''),
    name: (b.name as string) || entry?.name || '',
    url: (b.url as string) || entry?.url || '',
    enabled: !!b.enabled,
    oauth: {
      clientId, secretStored, registration: clientId ? 'static' : '',
      authorizeUrl: o.authorizeUrl ?? '', tokenUrl: o.tokenUrl ?? '', revokeUrl: o.revokeUrl ?? '',
    },
    scopes: b.scopes ?? entry?.scopes ?? [],
    allowedGroups: b.allowedGroups ?? [],
    toolModes: b.toolModes ?? entry?.toolModes ?? {},
    tools: prev?.tools ?? [],
    redirectUri: connectorRedirect + (prev?.slug ?? String(b.slug ?? entry?.slug ?? '')),
    updatedAt: new Date().toISOString(),
  }
}

// The mock signs in a platform admin, so Settings shows the admin pages.
const admin = { ...me, roles: ['platform-admin', 'member'] }
const owners = [
  { name: 'alice-1a2b3c4d', displayName: 'Alice' },
  { name: 'bob-5e6f7a8b', displayName: 'Bob' },
  { name: 'carol-9c0d1e2f', displayName: 'Carol' },
]
// The All apps page also has a second Alice, told apart by username, and running apps ready for between
// seconds and days (from the real clock, as the page counts from it).
const adminOwners = [
  { ...owners[0], username: 'alice' },
  { ...owners[1], username: 'bob' },
  { ...owners[2], username: 'carol' },
  { name: 'alice-7f8e9d0c', displayName: 'Alice', username: 'alice.w' },
]
const readyMinutesAgo = [134, 4325, 12, 0.5, 61, 1500, 7, 300, 20000]
const readyAgo = (app: (typeof apps)[number], minutes: number) =>
  app.phase === 'Running' ? { ...app, steps: (app.steps ?? []).map((s) => (s.type === 'Ready' ? { ...s, since: new Date(Date.now() - minutes * 60000).toISOString() } : s)) } : app
const adminApps = apps.slice(0, 9).map((app, i) => ({
  id: `app-${i}`,
  owner: adminOwners[i % adminOwners.length],
  app: readyAgo(app, readyMinutesAgo[i]),
  createdAt: at(-86400 * (i + 1)),
  ...(app.phase === 'Running' ? { lastActiveAt: at(-600 * (i + 1)) } : {}),
}))
const backupName = (daysAgo: number) => `javo-${new Date(T0 - daysAgo * 86400000).toISOString().slice(0, 10).replaceAll('-', '')}T020000Z.db`
// ?backups=none: no schedule; otherwise healthy database backups.
const backupsOff = new URLSearchParams(window.location.search).get('backups') === 'none'
const databaseBackups = backupsOff
  ? {
      database: { engine: 'sqlite', schedule: '', keep: 7, canBackUpNow: false, items: [],
        status: { reason: 'DatabaseBackupsOff', title: 'Database not backed up', what: 'No backup schedule is set, so losing the database volume loses every app, template, job and setting.', todo: 'Set database.backup.schedule in the Helm values, for example 0 2 * * * for every night at 02:00.', problem: true } },
    }
  : {
      database: { engine: 'sqlite', schedule: '0 2 * * *', keep: 7, canBackUpNow: true, nextAt: at(50400),
        items: [0, 1, 2].map((d) => ({ name: backupName(d), takenAt: new Date(T0 - d * 86400000 - 36000000).toISOString(), size: 1835008 - d * 40960 })),
        status: { reason: 'DatabaseBackedUp', title: 'Database backed up', what: 'The database is copied on schedule and the newest copy is recent. A copy holds every app, template, job, person, token and setting; files in home folders are not in it.', todo: '', problem: false } },
    }
// ?backups=bucket: full backups to the S3-compatible bucket, run by the ordinary jobs "backup" and
// "restore": the newest run missed one home folder; two runs to pick from. ?backups=setup: a bucket but no backup
// job yet. The copy is the catalog's.
const backupsMode = new URLSearchParams(window.location.search).get('backups')
const bucketMode = backupsMode === 'bucket' || backupsMode === 'setup'
const homeOK = (ago: number) => ({ status: { reason: 'HomeBackedUp', title: 'Backed up', what: 'The newest backup of this home folder worked.', todo: 'Nothing to do.', problem: false }, lastAt: at(ago), evidence: [] })
const backupRun = (daysAgo: number, outcome: string, extra: Record<string, unknown> = {}) => ({
  run: `backup-29${daysAgo}1`, runId: `run-b${daysAgo}`, trigger: 'schedule', startedAt: at(-32400 - daysAgo * 86400), finishedAt: at(-32100 - daysAgo * 86400), outcome,
  status: outcome === 'Succeeded'
    ? { reason: 'FullBackupDone', title: 'Everything is backed up', what: 'The newest full backup copied the database, every home folder and every shared folder to the bucket.', todo: 'Nothing to do.', problem: false }
    : { reason: 'FullBackupProblems', title: 'The newest backup missed something', what: 'The newest full backup ran, but some parts were not copied, so their newest changes are in no backup.', todo: 'Open the details below or the job run\'s log to read why, fix the cause and back up now.', problem: true },
  homes: 3, homesFailed: 0, volumes: 1, volumesFailed: 0, folders: 1, foldersFailed: 0, ...extra,
})
const bucketState = {
  target: { endpoint: 's3.us-east-1.amazonaws.com', bucket: 'javo-backups', prefix: 'javo' },
  jobs: backupsMode === 'setup' ? {} : {
    backup: { id: 'j-backup', name: 'backup', owner: 'alice-1a2b3c4d', schedule: '0 1 * * *', timeZone: 'Europe/London', paused: false },
    restore: { id: 'j-restore', name: 'restore', owner: 'alice-1a2b3c4d', paused: false },
  },
  status: backupsMode === 'setup'
    ? { reason: 'BackupsNotSetUp', title: 'Backups not set up', what: 'There is no backup job yet, so nothing is backed up to the bucket.', todo: 'Press Set up backups: it makes the backup job, which runs every night, and the restore job.', problem: true }
    : backupRun(0, 'Failed').status,
  ...(backupsMode === 'setup' ? {} : {
    lastRun: backupRun(0, 'Failed', { database: backupName(0), homesFailed: 1 }),
    lastRestore: { ...backupRun(3, 'Succeeded'), run: 'restore-x1', runId: 'run-r1', trigger: 'manual', homes: 1, folders: 0 },
  }),
  runs: backupsMode === 'setup' ? [] : [backupRun(0, 'Failed', { homesFailed: 1 }), backupRun(1, 'Succeeded'), backupRun(2, 'Succeeded')],
  keepDaily: 7, keepWeekly: 4, keepMonthly: 6,
  homes: [
    { id: 'h-bob', owner: 'bob-5e6f7a8b', person: 'Bob Example (bob, SSO)', account: true, claim: 'home-bob-5e6f7a8b', namespace: 'javo-apps', lastAt: at(-32400 - 86400), evidence: ['Fatal: unable to open repository at s3:https://s3.us-east-1.amazonaws.com/javo-backups/javo/homes/javo-apps/bob-5e6f7a8b: Access Denied.'],
      status: { reason: 'BackupDenied', title: 'Backup bucket refused the key', what: 'The bucket refused the access key, so nothing was copied.', todo: 'Check the access key in the Secret named by backupTarget.existingSecret and that it may read and write the bucket.', problem: true } },
    { id: 'h-alice', owner: 'alice-1a2b3c4d', person: 'Alice Example (alice, SSO)', account: true, claim: 'home-alice-1a2b3c4d', namespace: 'javo-apps', ...homeOK(-32400) },
    { id: 'h-alice2', owner: 'alice-97e08fe0', person: 'alice (local)', account: true, claim: 'home-alice-97e08fe0', namespace: 'javo-apps', ...homeOK(-32390) },
    { id: 'h-carol', owner: 'carol-9c0d1e2f', person: 'Carol Example (carol, SSO)', account: true, claim: 'home-carol-9c0d1e2f', namespace: 'javo-apps', ...homeOK(-32380) },
    { id: 'h-old', owner: 'local-alice-6f5951a4', person: 'Home volume with no account', account: false, claim: 'home-local-alice-6f5951a4', namespace: 'javo-apps', ...homeOK(-32370) },
  ],
  folders: [{ id: 'f-data', owner: 'data-science', person: '/data-science', account: true, claim: 'folder-data-science', namespace: 'javo-apps', ...homeOK(-32300) }],
}
// Without a bucket home folders are in no backup (the catalog's copy).
const noBucketHomes = { reason: 'NoBackupTool', title: 'Home folders not backed up', what: 'Files in home folders are in no backup. The database backups above do not hold them.', todo: 'Turn on backups to an S3-compatible bucket: set backupTarget in the Helm values (works on any disk). The Backups page of the admin guide shows how.', problem: true }
const backups = { ...databaseBackups, ...(bucketMode ? { bucket: bucketState } : { homeFolders: noBucketHomes }) }
const restores = backupsOff || bucketMode ? [] : [{ name: backupName(1), held: 12, scheduled: 0, wasRunning: 7 }]
const previewRows = [
  { name: 'old-report', displayName: 'Old report', template: 'quarto', owner: 'bob-5e6f7a8b', outcome: 'TemplateMissing', message: 'Its template quarto does not exist here. Add the template first.', wasRunning: false },
  { name: 'plots', displayName: 'Plot explorer', template: 'bokeh', owner: 'alice-1a2b3c4d', outcome: 'Exists', message: 'An app with this name and owner exists now. It is left as it is.', wasRunning: true },
  { name: 'forecast', displayName: 'Sales forecast', template: 'panel', owner: 'bob-5e6f7a8b', outcome: 'Create', message: 'Will come back and wait for you to start the restored apps.', wasRunning: true },
  { name: 'kpis', displayName: 'Team KPIs', template: 'dash', owner: 'carol-9c0d1e2f', outcome: 'Create', message: 'Will come back and wait for you to start the restored apps.', wasRunning: false },
]
const importRows = [
  { name: 'churn', displayName: 'Churn dashboard', template: 'streamlit', outcome: 'Exists', message: 'You already have an app called Churn dashboard.', wasRunning: true },
  { name: 'forecast', displayName: 'Sales forecast', template: 'panel', outcome: 'Create', message: 'Will be added, stopped.', wasRunning: true },
]

const minutesAgo = (m: number) => new Date(Date.now() - m * 60_000).toISOString()
// The text files of the static site Claude proposes (plan a6), read one at a time by its card.
const launchFiles: Record<string, string> = {
  'index.html': '<!doctype html>\n<html lang="en">\n<head>\n  <meta charset="utf-8">\n  <title>Launch</title>\n  <link rel="stylesheet" href="style.css">\n</head>\n<body>\n  <img src="logo.png" alt="">\n  <h1>We launch on Monday</h1>\n  <p>Everything you need to know, on one page.</p>\n</body>\n</html>\n',
  'style.css': 'body { font-family: system-ui; margin: 4rem auto; max-width: 40rem; }\nh1 { font-size: 2.5rem; }\n',
}
// Pi, inside an app of its own, asks for a secret; Claude Code, with an API
// token, asks to restart one app and delete another.
const pendingPlans = [
  plan({
    id: 'a1', source: 'mcp:pi', requestedBy: { app: 'pi-agent', appName: 'Sales agent', appKind: 'pi' }, createdAt: minutesAgo(2),
    planned: { action: 'attach-secret', target: 'plots', targetName: 'Plot explorer', params: { secret: 'STRIPE_KEY', env: 'STRIPE_API_KEY' }, destructive: false,
      summary: 'Give Plot explorer your secret STRIPE_KEY as STRIPE_API_KEY (it restarts)', changes: [{ field: 'STRIPE_API_KEY', from: '', to: 'secret STRIPE_KEY' }] },
  }),
  plan({
    id: 'a3', source: 'mcp:claude-code', requestedBy: { token: 'laptop-cli' }, createdAt: minutesAgo(5),
    planned: { action: 'restart', target: 'report', targetName: 'Weekly report', destructive: false,
      summary: 'Restart Weekly report', changes: [{ field: 'state', from: 'Running', to: 'Restarted' }] },
  }),
  plan({
    id: 'a2', source: 'mcp:claude-code', requestedBy: { token: 'laptop-cli' }, createdAt: minutesAgo(9),
    planned: { action: 'delete', target: 'research-lab', targetName: 'Research lab', destructive: true,
      summary: 'Delete Research lab. Its home folder is kept.', changes: [{ field: 'app', from: 'Research lab', to: 'deleted' }] },
  }),
  // Pi, in the chat, asks to create a GitHub issue: a title, short values and a long Markdown body (openteams-ai/powershift#25).
  plan({
    id: 'a4', source: 'mcp:pi', requestedBy: { app: 'pi-chat', appName: 'Chat', appKind: 'chat' }, createdAt: minutesAgo(1),
    planned: { action: 'connector-call', target: 'github__create_issue', targetName: 'GitHub', params: { arguments: '{}' }, destructive: false,
      summary: 'GitHub: create_issue', changes: [
        { field: 'owner', from: '', to: 'example-org' },
        { field: 'repo', from: '', to: 'example-app' },
        { field: 'title', from: '', to: 'Add a copy button for the draft' },
        { field: 'body', from: '', to: '## Problem\n\nThe draft a chat writes has **no copy button**, so people select the text by hand.\n\n## Proposed solution\n\n- A copy button on every draft\n- It says "Copied" for a moment\n\nSee `ui/src/features/chat` for where drafts render.' },
        { field: 'labels › #1', from: '', to: 'enhancement' },
        { field: 'labels › #2', from: '', to: 'ui' },
      ] },
  }),
  // Pi asks to post a Slack message; with the GitHub issue above it makes two routine requests to approve together.
  plan({
    id: 'a5', source: 'mcp:pi', requestedBy: { app: 'pi-chat', appName: 'Chat', appKind: 'chat' }, createdAt: minutesAgo(3),
    planned: { action: 'connector-call', target: 'slack__post_message', targetName: 'Slack', params: { arguments: '{}' }, destructive: false,
      summary: 'Slack: post_message', changes: [
        { field: 'channel', from: '', to: '#parser' },
        { field: 'text', from: '', to: 'The parser PR is open for review.' },
      ] },
  }),
  // An app Bob made, which you use, asks to open an issue as you.
  plan({
    id: 'a8', source: 'app', requestedBy: { app: 'board', appName: 'Team board', appOwner: 'bob-1f2e3d4c', appOwnerName: 'Bob Ruiz' }, createdAt: minutesAgo(4),
    planned: { action: 'connector-call', target: 'github__create_issue', targetName: 'GitHub', params: { arguments: '{}' }, destructive: false,
      summary: 'GitHub: create_issue', changes: [{ field: 'repo', from: '', to: 'docs' }, { field: 'title', from: '', to: 'Fix the broken link' }] },
  }),
  // Pi asks to create a job with the connector calls it may make. ?jobplans=off: the install has such plans off, so approving it is refused.
  // Its approval ends on a date, and a general limit keeps its posts to one channel.
  {
    ...jobConnectorsPlan,
    createdAt: minutesAgo(1),
    planned: {
      ...jobConnectorsPlan.planned,
      job: {
        ...jobConnectorsPlan.planned.job,
        until: '2027-01-31T18:00:00Z',
        rules: [
          ...jobConnectorsPlan.planned.job.rules,
          {
            template: 'argument-limits',
            tool: 'fake__post',
            title: 'Limits on fake__post',
            description:
              'Only to channel "C0123456789" (channel). Values are compared exactly, letter case included. A call that leaves out a limited argument, gives it another type, or passes an argument the tool did not take when this was approved is refused.',
          },
        ],
        examples: [
          ...jobConnectorsPlan.planned.job.examples,
          { title: 'A call of fake__post inside its limits', tool: 'fake__post', arguments: { channel: 'C0123456789' }, expect: 'allowed' },
          { title: 'A call with channel outside its limit', tool: 'fake__post', arguments: { channel: 'someone-else' }, expect: 'denied' },
        ],
      },
    },
  },
  // Claude on the web, which cannot write to the home, proposes a static site together with its files.
  plan({
    id: 'a6', source: 'mcp:claude-ai', requestedBy: { token: 'claude' }, createdAt: minutesAgo(1),
    planned: { action: 'create-app', target: 'launch-page', targetName: 'Launch page', destructive: false,
      params: {
        template: 'static-site', name: 'Launch page', file: 'deploys/launch-page/index.html', folder: 'deploys/launch-page', filesDigest: 'ab'.repeat(32),
        fileList: JSON.stringify(Object.entries(launchFiles).map(([path, text]) => ({ path, size: new TextEncoder().encode(text).length, text: true }))
          .concat({ path: 'logo.png', size: 70, text: false })),
      },
      summary: 'Create the app Launch page from Static site', changes: [
        { field: 'app', from: '', to: 'Launch page' },
        { field: 'template', from: '', to: 'Static site' },
        { field: 'folder', from: '', to: 'deploys/launch-page' },
        { field: 'files', from: '', to: 'index.html (277 bytes), logo.png (70 bytes), style.css (84 bytes)' },
        { field: 'file', from: '', to: 'deploys/launch-page/index.html' },
      ] },
  }),
]
// Jobs with approved connector calls: one whose approval holds, and one changed since, whose calls are refused. Removing the access drops it.
// The weekly-mailer copy's event address: ?events=none starts with none, ?events=waiting with one an API token made, ?events=old with two old secrets.
const mailerHook = { id: 'h-1', url: 'https://hub.example.com/hooks/events/h-1', approved: true, createdAt: '2026-12-30T09:00:00Z' }
let mailerAddress: (typeof mailerHook & { oldSecretsUntil?: string[] }) | null = tokenParams.get('events') === 'none' ? null : { ...mailerHook, approved: tokenParams.get('events') !== 'waiting', ...(tokenParams.get('events') === 'old' ? { oldSecretsUntil: ['2026-12-31T09:00:00Z', '2026-12-30T17:00:00Z'] } : {}) }
const eventRun = {
  id: 'r-ev', trigger: 'event', outcome: 'Succeeded', outputs: [], startTime: '2026-12-30T09:01:00Z', finishTime: '2026-12-30T09:02:10Z',
  event: { source: 'address', id: 'disk-alert-7f3a9c', at: '2026-12-30T09:00:58Z' }, parameters: { title: 'Disk almost full' },
}

const grantJobs: Record<string, Record<string, unknown>> = {
  nightly: { ...grantJobDetail, displayName: 'Nightly mail' },
  'nightly-changed': { ...voidGrantJobDetail, name: 'nightly-changed', displayName: 'Nightly issue search' },
  // An approval with an end date ahead, and one whose end date has passed.
  'nightly-until': { ...grantJobDetail, name: 'nightly-until', displayName: 'Nightly mail until January', connectors: { ...grantJobDetail.connectors, until: '2027-01-31T18:00:00Z' } },
  'nightly-ended': {
    ...voidGrantJobDetail,
    name: 'nightly-ended',
    displayName: 'Nightly search that ended',
    connectors: { ...voidGrantJobDetail.connectors, voidReason: 'approval-ended', until: '2026-12-01T18:00:00Z' },
  },
}
const decidedPlans = new Set<string>()
// Approvals decided before the page opened, for Activity.
const earlierDecided = [
  plan({
    id: 'd1', source: 'mcp:pi', requestedBy: { app: 'pi-agent', appName: 'Sales agent', appKind: 'pi' }, createdAt: minutesAgo(1620), state: 'applied', decidedAt: minutesAgo(1560),
    planned: { action: 'restart', target: 'sales-app', targetName: 'Sales dashboard', summary: 'Restart Sales dashboard', destructive: false, changes: [{ field: 'state', from: 'Failed', to: 'Restarted' }] },
  }),
  plan({
    id: 'd2', source: 'editor', requestedBy: { person: 'bob', personName: 'Bob Ruiz' }, createdAt: minutesAgo(4500), state: 'rejected', decidedAt: minutesAgo(4440),
    planned: { action: 'delete', target: 'old-report', targetName: 'Old report', summary: 'Delete Old report', destructive: true, changes: [] },
  }),
]

// Two requests from the app Purchases wait for Alice: Carol's laptop, which
// Bob approved and the finance group decides now, and Bob's trip, which
// Alice decides alone. ?requests=off answers 404, as with the server's switch off.
const daysAhead = (d: number) => new Date(Date.now() + d * 86_400_000).toISOString()
const purchases = { name: 'purchases', displayName: 'Purchases', owner: 'u-9', ownerName: 'Dave' }
const appRequests: ApprovalRequest[] = [
  {
    id: 'r-laptop', state: 'pending', step: 1, title: 'Laptop for Carol, £1,200', app: purchases,
    details: "A 14 inch laptop with 32 GB of memory.\nCarol's current one is five years old and no longer gets updates.\n\nSupplier: Example Computers Ltd.",
    requestedBy: { id: 'u-3', displayName: 'Carol' },
    steps: [
      { approvers: [{ person: 'u-2', displayName: 'Bob' }], decision: { decision: 'approve', by: 'u-2', byName: 'Bob', comment: 'Fine by me.', at: minutesAgo(40) } },
      { approvers: [{ group: 'finance' }] },
    ],
    createdAt: minutesAgo(90), expiresAt: daysAhead(6),
  },
  {
    id: 'r-trip', state: 'pending', step: 0, title: 'Conference trip for Bob, £800', app: purchases,
    details: 'Two nights and the train, for a talk Bob gives.',
    requestedBy: { id: 'u-2', displayName: 'Bob' },
    steps: [{ approvers: [{ person: 'u-1', displayName: 'Alice' }] }],
    createdAt: minutesAgo(20), expiresAt: daysAhead(2),
  },
]

// The change pi asked for in the saved conversation: a Notion page, held for the person to approve in the chat.
const chatPlan = () =>
  plan({
    id: 'chat1', source: 'mcp:pi', requestedBy: { app: 'pi-chat', appName: 'Chat', appKind: 'chat' }, createdAt: minutesAgo(1),
    state: decidedPlans.has('chat1') ? 'applied' : 'pending',
    planned: { action: 'connector-call', target: 'notion__notion-create-pages', targetName: 'Notion', params: { arguments: '{"title":"Sales by month"}' }, destructive: false,
      summary: 'Notion: notion-create-pages', changes: [{ field: 'title', from: '', to: 'Sales by month' }] },
  })

/** An ISO time this many hours ago. */
const hoursAgo = (h: number) => new Date(Date.now() - h * 3_600_000).toISOString()

// Report a gap: alice's reports, newest first. The first is filed as issue #12 and has two updates she has not seen.
type MockGapReport = { id: string; updates?: { kind: string; author?: string; text?: string; at: string; seen: boolean }[]; [k: string]: unknown }
const gapReports: MockGapReport[] = [
  {
    id: 'r2', kind: 'bug', title: 'The sales chart is empty after an upload', createdAt: hoursAgo(26),
    happened: 'I uploaded sales.csv and asked for a chart by month. The chart came out empty.',
    expected: 'A line chart of revenue by month.', steps: 'Upload sales.csv\nAsk the chat for a chart by month',
    issue: { number: 12, url: 'https://github.com/example-org/feedback/issues/12', state: 'open' },
    files: [{ id: 'f1', name: 'empty-chart.png', contentType: 'image/png', size: 48213 }],
    chats: [{ id: 'c1', title: 'Chart sales.csv by month', messages: 2 }],
    updates: [
      { kind: 'labels', text: 'bug, triaged', at: hoursAgo(20), seen: true },
      { kind: 'comment', author: 'bob', text: 'Thanks, I can see it with the file you sent. A fix is on its way.', at: hoursAgo(3), seen: false },
    ],
  },
  {
    id: 'r1', kind: 'feature', title: 'Share a chat with a colleague', createdAt: hoursAgo(24 * 9),
    problem: 'I want a colleague to see how I got to a result, without copying the messages by hand.', solution: 'A share button on a chat.',
    issue: { number: 9, url: 'https://github.com/example-org/feedback/issues/9', state: 'closed' },
    updates: [{ kind: 'closed', text: 'completed', at: hoursAgo(24 * 2), seen: true }],
  },
]
// What other people sent, for the admin's list of everyone's reports.
const othersGapReports: MockGapReport[] = [
  {
    id: 'r4', kind: 'bug', title: 'A scheduled workflow ran twice', createdAt: hoursAgo(5), reporter: { username: 'bob', displayName: 'Bob', email: 'bob@example.com' },
    happened: 'The nightly export ran at 02:00 and again at 02:01.', expected: 'One run a night.',
  },
  {
    id: 'r3', kind: 'feature', title: 'Export a table to CSV', createdAt: hoursAgo(24 * 4), reporter: { username: 'carol', displayName: 'Carol', email: 'carol@example.com' },
    problem: 'I copy tables out of the chat by hand.', solution: 'A download button on a table.',
    issue: { number: 11, url: 'https://github.com/example-org/feedback/issues/11', state: 'open' },
  },
]
const everyonesGapReports = (): MockGapReport[] => {
  const mine: MockGapReport[] = gapReports.map((r) => ({ ...r, reporter: { username: 'alice', displayName: 'Alice', email: 'alice@example.com' } }))
  return [...mine, ...othersGapReports].sort((a, b) => String(b.createdAt).localeCompare(String(a.createdAt)))
}
const gapUnseen = () =>
  gapReports.flatMap((r) => {
    const n = (r.updates ?? []).filter((u) => !u.seen).length
    return n ? [{ id: r.id, title: r.title, updates: n }] : []
  })
// The Audit page (Admin > Audit). ?audit=1 turns it on, with every application's events; other values show one
// notice each: pending (events waiting and set aside), not_auditor, sign_in_again, route_timeout and
// route_unavailable (an admin's fallback to Tapas's own), 403, 504 and 502 (a failed read), empty (a search that
// has found nothing yet), and conflict (two versions of one event). ?access= is what the audit route says about a
// person who is not an admin (?admin=0): admitted (the default), not_admitted, sign_in_again or route_unavailable.
const auditView = params.get('audit')
const auditAccess = params.get('access') ?? 'admitted'
const AUDIT_EVENTS = [
  { id: 'ev-41', at: hoursAgo(0.2), app: 'tapas', action: 'app.create', result: 'allowed', actor: { kind: 'person', name: 'alice', subject: 'sub-alice' }, via: { kind: 'session' }, object: { kind: 'app', id: 'app-1', name: 'stock-explorer', ownerName: 'alice' } },
  { id: 'kc-9f2', at: hoursAgo(0.3), app: 'keycloak', action: 'session.create', result: 'allowed', actor: { kind: 'person', name: 'alice', subject: 'sub-alice' }, via: {}, object: { kind: 'account', id: 'sub-alice' }, sourceIp: '10.0.4.17' },
  { id: 'ev-40', at: hoursAgo(1.5), app: 'tapas', action: 'connector.call', result: 'allowed', actor: { kind: 'app', name: 'sales-agent' }, via: { kind: 'trusted' }, object: { kind: 'connector', id: 'notion', name: 'notion' }, operation: 'notion-search', outcome: 'ok', count: 12, bytes: 18432 },
  { id: 'ev-39', at: hoursAgo(3), app: 'tapas', action: 'secret.delete', result: 'allowed', actor: { kind: 'person', name: 'bob', subject: 'sub-bob' }, via: { kind: 'token', tokenId: 'tok-77' }, object: { kind: 'secret', id: 'sec-9' } },
  { id: 'ev-38', at: hoursAgo(5), app: 'tapas', action: 'job.run', result: 'allowed', actor: { kind: 'system', component: 'scheduler' }, via: { kind: 'system' }, object: { kind: 'job', id: 'job-3', name: 'daily-brief' } },
]
function auditPage(): [number, unknown] {
  const problem = (status: number, detail: string) => [status, { status, title: 'x', detail }] as [number, unknown]
  switch (auditView) {
    case '403':
      return problem(403, 'You need to sign in again before the audit log can be read for you. Sign out, sign in, and open Admin > Audit again.')
    case '504':
      return problem(504, 'The audit log did not answer in time. Try again, or choose a shorter time range.')
    case '502':
      return problem(502, 'The audit log cannot be read right now. Try again in a few minutes. If it keeps failing, tell the person who runs this platform.')
    case 'not_auditor':
    case 'sign_in_again':
    case 'route_timeout':
    case 'route_unavailable':
      return [200, { items: AUDIT_EVENTS.filter((e) => e.app === 'tapas'), source: 'tapas', notice: auditView }]
    case 'empty':
      return [200, { items: [], source: 'platform', next: 'c1', searchedTo: hoursAgo(24 * 30) }]
    case 'conflict': {
      const changed = { ...AUDIT_EVENTS[0], actor: { kind: 'person', name: 'mallory', subject: 'sub-mallory' }, conflict: true }
      return [200, { items: [{ ...AUDIT_EVENTS[0], conflict: true }, changed, ...AUDIT_EVENTS.slice(1)], source: 'platform' }]
    }
    case 'pending':
      return [200, { items: AUDIT_EVENTS, source: 'platform', pending: 3, oldestPending: hoursAgo(0.1), setAside: 2 }]
    default:
      return [200, { items: AUDIT_EVENTS, source: 'platform' }]
  }
}

function reply(status: number, body: unknown, headers: Record<string, string> = {}): Response {
  return new Response(status === 204 ? null : JSON.stringify(body), {
    status,
    headers: { 'Content-Type': status >= 400 ? 'application/problem+json' : 'application/json', ...headers },
  })
}

// The chat's canned reply: reasoning, a file read, more reasoning, two files
// written a piece at a time, then markdown with a code block and a table,
// streamed like a real one.
const CHAT_MARKDOWN = `The CSV has \`month\` and \`revenue\` columns, so one line chart fits.

\`\`\`python
import pandas as pd
import streamlit as st

df = pd.read_csv("sales.csv")
st.line_chart(df, x="month", y="revenue")
\`\`\`

| File | Lines |
| --- | --- |
| app.py | 5 |
| pixi.toml | 2 |

A wider table, as a reply often has: short columns beside long ones.

| Month | Region | Revenue | Notes |
| --- | --- | --- | --- |
| 2026-01 | north-america-east | $120,400 | First month after the price change on the annual plan, so renewals dipped before recovering |
| 2026-02 | europe-west | $135,950 | Two large customers moved from monthly to annual billing |
| 2026-03 | asia-pacific-southeast | $98,200 | Holiday week |
`

// Reasoning as pi writes it: several paragraphs, a list, a long path and a code block.
const CHAT_REASONING = `The user wants a chart of sales.csv by month. Look at the columns first, then pick a chart that fits.

- The file sits at /home/jovyan/projects/quarterly-reporting/data/exports/2026/sales-by-region-and-month.csv
- A line chart works if there is one value per month; a bar chart if months repeat across regions.

\`\`\`python
df = pd.read_csv("/home/jovyan/projects/quarterly-reporting/data/exports/2026/sales-by-region-and-month.csv", parse_dates=["month"])
df.groupby("month")["revenue"].sum().plot()
\`\`\`

Then write app.py and a pixi.toml so it runs as a Streamlit app.`

// The file pi writes in the canned reply, long enough to scroll in the file viewer.
const CHAT_FILE = `import pandas as pd
import streamlit as st

st.set_page_config(page_title="Sales by month", layout="wide")


@st.cache_data
def load(path: str) -> pd.DataFrame:
    df = pd.read_csv(path, parse_dates=["month"])
    return df.sort_values("month")


df = load("sales.csv")
regions = sorted(df["region"].unique())
picked = st.multiselect("Regions", regions, default=regions)
shown = df[df["region"].isin(picked)]

st.title("Sales by month")
st.caption(f"{len(shown)} rows from sales.csv")

monthly = shown.groupby("month", as_index=False)["revenue"].sum()
st.line_chart(monthly, x="month", y="revenue")

left, right = st.columns(2)
left.metric("Revenue", f"{monthly['revenue'].sum():,.0f}")
right.metric("Best month", monthly.loc[monthly["revenue"].idxmax(), "month"].strftime("%B %Y"))

with st.expander("Rows"):
    st.dataframe(shown, use_container_width=True)
`

const CHAT_PIXI = `[project]
name = "sales-by-month"
channels = ["conda-forge"]
platforms = ["linux-64"]

[dependencies]
python = "3.12.*"
pandas = "*"
streamlit = "*"
`

const CHAT_README = `# Sales by month

A Streamlit app that charts \`sales.csv\` by month.

Run it with \`pixi run streamlit run app.py\`.
`

const CHAT_CSV = 'month,region,revenue,units,average_order_value,returning_customer_share,notes\n2026-01,north-america-east,120,48,2.50,0.41,first month after the price change on the annual plan\n2026-02,north-america-east,135,52,2.60,0.44,'

// The models the admin allows, the default first (?models=one: only the default, and nothing to pick).
const CHAT_MODELS = ['anthropic/claude-sonnet-5.5', 'anthropic/claude-opus-5.5', 'moonshotai/kimi-k3', 'openai/gpt-6.1-sol', 'google/gemini-4-argon']

const chatHistory = [
  { id: 'u1', role: 'user', parts: [{ type: 'text', text: 'Chart sales.csv by month' }] },
  {
    id: 'a1',
    role: 'assistant',
    parts: [
      { type: 'step-start' },
      { type: 'reasoning', text: CHAT_REASONING, state: 'done' },
      { type: 'dynamic-tool', toolName: 'read', toolCallId: 'c1', state: 'output-available', input: { path: 'sales.csv' }, output: { content: [{ type: 'text', text: CHAT_CSV }] } },
      { type: 'step-start' },
      { type: 'text', text: "It has `month` and `revenue`, so I'll write a line chart with a filter by region.", state: 'done' },
      { type: 'dynamic-tool', toolName: 'write', toolCallId: 'c2', state: 'output-available', input: { path: '/home/jovyan/app.py', content: CHAT_FILE }, output: { content: [{ type: 'text', text: 'Wrote app.py' }] } },
      { type: 'dynamic-tool', toolName: 'write', toolCallId: 'c2b', state: 'output-available', input: { path: '/home/jovyan/pixi.toml', content: CHAT_PIXI }, output: { content: [{ type: 'text', text: 'Wrote pixi.toml' }] } },
      { type: 'dynamic-tool', toolName: 'write', toolCallId: 'c2c', state: 'output-available', input: { path: '/home/jovyan/README.md', content: CHAT_README }, output: { content: [{ type: 'text', text: 'Wrote README.md' }] } },
      { type: 'dynamic-tool', toolName: 'bash', toolCallId: 'c3', state: 'output-error', input: { command: 'pixi run streamlit run app.py --server.headless true' }, errorText: 'pixi: no task named streamlit' },
      // A change pi may not make on its own: held, with the card to decide it in the reply.
      {
        type: 'dynamic-tool', toolName: 'mcp__tapas__notion__notion-create-pages', toolCallId: 'c4', state: 'output-available', input: { title: 'Sales by month' },
        output: { content: [{ type: 'text', text: 'Held for approval.' }] }, toolMetadata: { tapas: { kind: 'approval', planId: 'chat1' } },
      },
      { type: 'text', text: CHAT_MARKDOWN, state: 'done' },
    ],
    metadata: { model: CHAT_MODELS[0] },
  },
  // A reply that deployed an app: its answer ends with the link, which is drawn as a card with Open under the answer.
  { id: 'u2', role: 'user', parts: [{ type: 'text', text: 'Deploy it as Plot explorer' }] },
  {
    id: 'a2',
    role: 'assistant',
    parts: [
      { type: 'step-start' },
      { type: 'dynamic-tool', toolName: 'bash', toolCallId: 'c5', state: 'output-available', input: { command: `javo-api POST /api/workspaces '{"displayName":"Plot explorer","template":"bokeh","file":"agents/plots/app.py"}'` }, output: { content: [{ type: 'text', text: '{"name":"plots","phase":"Pending"}' }] } },
      { type: 'text', text: 'Plot explorer is running. It stops after 60 minutes without use and starts again when you open it.\n\n[Plot explorer](/u/alice/plots/)', state: 'done' },
    ],
    metadata: { model: CHAT_MODELS[0] },
  },
  // A workflow that calls a connector, proposed with Tapas's propose_plan: its card is in the chat, and the same plan waits on Activity.
  { id: 'u3', role: 'user', parts: [{ type: 'text', text: 'Every morning at 6, sync my Fake records and post a summary' }] },
  {
    id: 'a3',
    role: 'assistant',
    parts: [
      { type: 'step-start' },
      {
        type: 'dynamic-tool', toolName: 'mcp__tapas__propose_plan', toolCallId: 'c6', state: 'output-available',
        input: { action: 'job-connectors', target: jobConnectorsPlan.planned.target, params: { job: '{"job":{"displayName":"nightly-sync"},"calls":["fake__echo","fake__post"]}', words: 'Syncs your Fake records every morning and posts a summary.' } },
        output: { content: [{ type: 'text', text: JSON.stringify({ planId: jobConnectorsPlan.id, state: 'awaiting_approval' }) }] },
        toolMetadata: { tapas: { kind: 'approval', planId: jobConnectorsPlan.id } },
      },
      { type: 'text', text: 'The workflow waits for your approval below. Once you approve it, it runs every morning at 6.', state: 'done' },
    ],
    metadata: { model: CHAT_MODELS[0] },
  },
]

/** What the chat app streams for a command with no reply, as the bridge does for /compact and /name. */
function commandReply(note: string): Response {
  const chunks = [{ type: 'start', messageId: `c${Date.now()}` }, { type: 'data-command', data: { note } }, { type: 'finish', finishReason: 'stop' }]
  const body = chunks.map((c) => `data: ${JSON.stringify(c)}\n\n`).join('') + 'data: [DONE]\n\n'
  return new Response(body, { headers: { 'Content-Type': 'text/event-stream', 'X-Vercel-Ai-Ui-Message-Stream': 'v1' } })
}

function chatReply(model?: string): Response {
  const id = `m${Date.now()}`
  const words = CHAT_MARKDOWN.split(/(?<=\s)/)
  const chunks: object[] = [
    { type: 'start', messageId: id },
    { type: 'start-step' },
    // As the chat app does: the reply names the model that answers.
    ...(model ? [{ type: 'message-metadata', messageMetadata: { model } }] : []),
    { type: 'reasoning-start', id: 'r1' },
    ...CHAT_REASONING.split(/(?<=\s)/).map((w) => ({ type: 'reasoning-delta', id: 'r1', delta: w })),
    { type: 'reasoning-end', id: 'r1' },
    // What pi says to the person between steps: it shows among the steps, where pi said it.
    { type: 'text-start', id: 'n1' },
    ..."I'll start by reading the CSV to see its columns.".split(/(?<=\s)/).map((w) => ({ type: 'text-delta', id: 'n1', delta: w })),
    { type: 'text-end', id: 'n1' },
    { type: 'tool-input-available', toolCallId: `${id}-c1`, toolName: 'read', input: { path: 'sales.csv' }, dynamic: true },
    { type: 'tool-output-available', toolCallId: `${id}-c1`, output: { content: [{ type: 'text', text: CHAT_CSV }] }, dynamic: true },
    { type: 'finish-step' },
    { type: 'start-step' },
    { type: 'reasoning-start', id: 'r2' },
    ...'**Writing the app**\n\nOne value per month, so a line chart. Cache the read, and let the person pick regions.'.split(/(?<=\s)/).map((w) => ({ type: 'reasoning-delta', id: 'r2', delta: w })),
    { type: 'reasoning-end', id: 'r2' },
    // What pi says to the person between steps: it shows among the steps, where pi said it.
    { type: 'text-start', id: 'n2' },
    ..."It has `month` and `revenue`, so I'll write a line chart with a filter by region.".split(/(?<=\s)/).map((w) => ({ type: 'text-delta', id: 'n2', delta: w })),
    { type: 'text-end', id: 'n2' },
    // The file comes in a piece at a time, as the model writes the call's input.
    { type: 'tool-input-start', toolCallId: `${id}-c2`, toolName: 'write', dynamic: true },
    ...JSON.stringify({ path: '/home/jovyan/app.py', content: CHAT_FILE }).match(/.{1,12}/gs)!.map((d) => ({ type: 'tool-input-delta', toolCallId: `${id}-c2`, inputTextDelta: d })),
    { type: 'tool-input-available', toolCallId: `${id}-c2`, toolName: 'write', input: { path: '/home/jovyan/app.py', content: CHAT_FILE }, dynamic: true },
    { type: 'tool-output-available', toolCallId: `${id}-c2`, output: { content: [{ type: 'text', text: 'Wrote app.py' }] }, dynamic: true },
    // A second file right after: the two writes show as one group.
    { type: 'tool-input-start', toolCallId: `${id}-c3`, toolName: 'write', dynamic: true },
    ...JSON.stringify({ path: '/home/jovyan/pixi.toml', content: CHAT_PIXI }).match(/.{1,6}/gs)!.map((d) => ({ type: 'tool-input-delta', toolCallId: `${id}-c3`, inputTextDelta: d })),
    { type: 'tool-input-available', toolCallId: `${id}-c3`, toolName: 'write', input: { path: '/home/jovyan/pixi.toml', content: CHAT_PIXI }, dynamic: true },
    { type: 'tool-output-available', toolCallId: `${id}-c3`, output: { content: [{ type: 'text', text: 'Wrote pixi.toml' }] }, dynamic: true },
    { type: 'finish-step' },
    { type: 'start-step' },
    { type: 'text-start', id: 't1' },
    ...words.map((w) => ({ type: 'text-delta', id: 't1', delta: w })),
    { type: 'text-end', id: 't1' },
    { type: 'finish-step' },
    { type: 'finish', finishReason: 'stop' },
  ]
  const enc = new TextEncoder()
  let i = 0
  const body = new ReadableStream<Uint8Array>({
    async pull(c) {
      await new Promise((r) => setTimeout(r, 40))
      if (i < chunks.length) c.enqueue(enc.encode(`data: ${JSON.stringify(chunks[i++])}\n\n`))
      else {
        c.enqueue(enc.encode('data: [DONE]\n\n'))
        c.close()
      }
    },
  })
  return new Response(body, { headers: { 'Content-Type': 'text/event-stream', 'X-Vercel-Ai-Ui-Message-Stream': 'v1' } })
}

// The composer uploads with XMLHttpRequest, for its progress: send it through the fetch below.
FakeXHR.install()

const realFetch = window.fetch.bind(window)
window.fetch = async (input: RequestInfo | URL, init?: RequestInit) => {
  const req = input instanceof Request ? input : new Request(new URL(String(input), window.location.origin), init)
  const url = new URL(req.url)
  if (!url.pathname.startsWith('/api/')) return realFetch(input, init)
  const key = `${req.method} ${url.pathname}`
  const detail = url.pathname.match(/^\/api\/workspaces\/([^/]+)$/)
  if (key === 'POST /api/auth/local/login') return reply(200, me)
  if (key === 'POST /api/auth/logout') return reply(204, null)
  // AI is on in the mock unless ?ai=off.
  if (key === 'GET /api/ai/status') return reply(200, aiParams.get('ai') === 'off' ? aiOff : aiOn)
  // The coding agent has the platform's model unless ?model=off (Describe it then says how to add one); ?agent=off has no agent at all. Its first model takes images unless ?images=off.
  if (key === 'GET /api/ai/agent')
    return reply(200, { available: aiParams.get('agent') !== 'off', mode: aiParams.get('model') === 'off' ? 'login' : 'platform', ...(aiParams.get('model') === 'off' ? {} : { model: CHAT_MODELS[0], models: aiParams.get('models') === 'one' ? [CHAT_MODELS[0]] : CHAT_MODELS, ...(aiParams.get('images') === 'off' ? {} : { imageModels: [CHAT_MODELS[0]] }) }), template: 'pi', templateName: 'pi coding agent' })
  // Told everything until she switches it off.
  if (key === 'GET /api/notices/settings') return reply(200, noticeSettings)
  if (key === 'PUT /api/notices/settings') {
    noticeSettings = (await req.json()) as typeof noticeSettings
    return reply(200, noticeSettings)
  }
  // Agents act for alice in other services, since a month ago, unless ?access=off.
  if (key === 'GET /api/auth/agent-access')
    return reply(200, aiParams.get('access') === 'off' ? { enabled: false, active: false, blocked: false } : { enabled: true, active: true, blocked: false, since: hoursAgo(24 * 30) })
  // The person's spending limit: off in shared mode; ?limit=over is a person over theirs.
  if (key === 'GET /api/ai/limit') {
    if (params.get('limit') === 'over') return reply(200, { enabled: true, over: true, spent: '25.3187', limit: '25', source: 'default', resetsAt: nextMonth() })
    return reply(200, personMode ? { enabled: true, over: false, spent: '3.42', limit: '25', source: 'default', resetsAt: nextMonth() } : { enabled: false })
  }
  // The chat is on unless ?chat=off; it chats, or with ?model=off says how to add a model.
  if (key === 'GET /api/chat/status')
    return reply(200, aiParams.get('chat') === 'off' ? { enabled: false } : { enabled: true, template: 'chat', app: { name: 'pi-chat', phase: 'Running' } })
  // Past conversations, newest first.
  if (key === 'GET /api/chat/conversations')
    return reply(200, {
      items: [
        { id: '11111111-2222-4333-8444-555555555555', title: 'Chart sales.csv by month', createdAt: hoursAgo(2), updatedAt: hoursAgo(1) },
        { id: '22222222-2222-4333-8444-555555555555', title: 'Why does my Streamlit app not start?', createdAt: hoursAgo(30), updatedAt: hoursAgo(29) },
        { id: '33333333-2222-4333-8444-555555555555', title: 'Write a FastAPI service for orders', createdAt: hoursAgo(80), updatedAt: hoursAgo(76) },
      ],
    })
  // pi's commands in the chat app: the Frames prompt templates, one of the person's own, and a skill.
  if (key === 'GET /api/chat/commands')
    return reply(200, {
      items: [
        { name: 'frames', description: 'List the Frames you may read', source: 'prompt' },
        { name: 'frame', description: 'Read a Frame into this conversation', source: 'prompt' },
        { name: 'fix-tests', description: 'Run the tests and fix what fails', source: 'prompt' },
        { name: 'skill:review', description: 'Review the staged changes for correctness and security', source: 'skill' },
      ],
    })
  // An upload from the composer is saved under the name it was sent with; ?upload=slow takes 5 seconds, ?upload=fail is too large.
  // A PDF, DOCX or XLSX has its text read beside it; ?text=fail says it could not be.
  const upload = url.pathname.match(/^\/api\/chat\/conversations\/([^/]+)\/uploads$/)
  if (upload && req.method === 'PUT') {
    const name = url.searchParams.get('name') || 'file'
    if (aiParams.get('upload') === 'slow') await new Promise((r) => setTimeout(r, 5000))
    if (aiParams.get('upload') === 'fail') return reply(413, { title: 'This file is larger than 25 MiB, the most one file may be. Upload a smaller copy, or put it in your home folder in Files and add it from there.' })
    const path = `chat-uploads/${upload[1]}/${name}`
    const size = (await req.arrayBuffer()).byteLength
    if (!/\.(pdf|docx|xlsx)$/i.test(name)) return reply(201, { path, name, size })
    if (aiParams.get('text') === 'fail') return reply(201, { path, name, size, textError: 'No text was found: the file may be scanned, or hold only pictures.' })
    return reply(201, { path, name, size, text: `${path}.md` })
  }
  const conv = url.pathname.match(/^\/api\/chat\/conversations\/([^/]+)(\/messages|\/stop|\/stream)?$/)
  // No reply is streaming to follow after a reload.
  if (conv?.[2] === '/stream') return reply(204, null)
  if (conv && req.method === 'GET') return reply(200, { id: conv[1], messages: chatHistory })
  if (conv?.[2] === '/stop') return reply(204, null)
  if (conv?.[2] === '/messages') {
    // As the gateway does: a "remember: ..." message is stored as written, a little after the reply. ?memory=fail stores nothing.
    const sent = (await req.json()) as { text?: string; model?: string }
    // The chat app runs /compact and /name itself.
    if (/^\/compact(\s|$)/.test(String(sent.text))) return commandReply('Compacted the conversation from about 48,210 tokens to about 6,940.')
    const title = /^\/name\s+(.+)/.exec(String(sent.text))?.[1]
    if (title) return commandReply(`Renamed this conversation \u201c${title.trim()}\u201d.`)
    const said = /^\s*(?:remember:|please\s+remember\s+that)\s+(.+)$/is.exec(String(sent.text ?? ''))?.[1].trim()
    if (said && params.get('memory') !== 'fail') {
      const now = new Date().toISOString()
      setTimeout(() => memories.unshift({ id: `mem-${Date.now()}`, text: said, createdAt: now, updatedAt: now }), 4000)
    }
    // Over the limit the model gateway refuses the call, and pi's reply ends with its error.
    if (params.get('limit') === 'over')
      return new Response(`data: ${JSON.stringify({ type: 'start', messageId: `m${Date.now()}` })}\n\ndata: ${JSON.stringify({ type: 'error', errorText: '429 You have reached your spending limit for this month.' })}\n\n`, {
        headers: { 'Content-Type': 'text/event-stream' },
      })
    // The provider's own limit: its JSON reaches the reply's error as it came.
    if (params.get('limit') === 'provider') {
      const url = `https://openrouter.ai/workspaces/acme/keys/${'0123456789abcdef'.repeat(4)}`
      const body = { message: `Prompt tokens limit exceeded: 79393 > 72382. To increase, visit ${url} and adjust the key's monthly limit`, code: 402, metadata: { limit_source: 'openrouter_key_limit', manage_url: url } }
      return new Response(`data: ${JSON.stringify({ type: 'start', messageId: `m${Date.now()}` })}\n\ndata: ${JSON.stringify({ type: 'error', errorText: `402: ${JSON.stringify(body)}` })}\n\n`, {
        headers: { 'Content-Type': 'text/event-stream' },
      })
    }
    return chatReply(sent.model ?? CHAT_MODELS[0])
  }
  // Every app is shared with the people added, and a change is kept while the page is open.
  const sharing = url.pathname.match(/^\/api\/workspaces\/([^/]+)\/sharing$/)
  if (sharing) {
    if (req.method === 'PUT') sharingView = { ...sharingView, access: (await req.json()).access }
    return reply(200, sharingView)
  }
  const diag = url.pathname.match(/^\/api\/workspaces\/([^/]+)\/diagnosis(\/explain)?$/)
  if (diag && req.method === 'GET') {
    if (diag[1] === 'churn') return reply(200, diagnosis({ proposals: [{ action: 'restart', target: 'churn', summary: 'Restart Churn dashboard' }] }))
    if (diag[1] === 'model') return reply(200, diagnosis({ rule: 'from-condition', code: 'ImagePullFailed', known: false, ...REASONS.ImagePullFailed, proposals: [] }))
    return reply(200, diagnosis({ rule: 'from-condition', code: 'Unknown', known: false, proposals: [] }))
  }
  if (diag && req.method === 'POST') {
    const preview = (await req.json()).preview
    return reply(200, {
      ...(preview ? {} : { explanation: { summary: 'The dashboard imports plotly, which is not installed in its environment, so it stops at start.', cause: 'plotly is missing from the environment.', confidence: 'high', evidence: ['log/app/prev/41'], fix: 'Add plotly to the environment, then restart.', actions: [{ action: 'restart', target: diag[1] }] }, model: 'claude-opus-5-5' }),
      bundle: { text: '<untrusted ref="condition/Started" kind="condition">container app terminated: Error, exit code 1</untrusted>', refs: ['condition/Started'], hidden: 0, withheld: 2, notes: [AI_TEXT.withheld] },
      dropped: { refs: 0, actions: 0 },
      proposals: preview ? [] : [{ action: 'restart', target: diag[1], summary: 'Restart Churn dashboard' }],
    })
  }
  const dev = url.pathname.match(/^\/api\/auth\/device\/([^/]+)(\/approve|\/deny)?$/)
  if (dev) {
    if (dev[1] === 'XXXX-EXPD') return reply(410, { title: 'Gone', detail: 'expired' })
    if (dev[1] !== 'WDJB-MJHT') return reply(404, { title: 'Not Found' })
    if (req.method === 'POST' && dev[2]) return reply(204, null)
    return reply(200, { userCode: 'WDJB-MJHT', createdAt: new Date().toISOString(), expiresAt: new Date(Date.now() + 600_000).toISOString(), tokenHours: 8, state: 'pending', askedFrom: '203.0.113.7', clientName: 'coding agent on Linux', fromAnotherAddress: true })
  }
  if (url.pathname.startsWith('/api/approval-requests') && aiParams.get('requests') === 'off') return reply(404, { title: 'Not Found' })
  if (key === 'GET /api/approval-requests') return reply(200, appRequests.filter((r) => r.state === 'pending'))
  const appRequest = url.pathname.match(/^\/api\/approval-requests\/([^/]+)(\/decide)?$/)
  const asked = appRequest && appRequests.find((r) => r.id === appRequest[1])
  if (appRequest && !asked) return reply(404, { title: 'No such request.' })
  if (asked && req.method === 'GET' && !appRequest[2]) return reply(200, asked)
  if (asked && req.method === 'POST' && appRequest[2]) {
    const b = (await req.clone().json()) as { decision: 'approve' | 'decline'; comment?: string }
    const steps = asked.steps ?? []
    steps[asked.step] = { ...steps[asked.step], decision: { decision: b.decision, by: 'u-1', byName: 'Alice', comment: b.comment || undefined, at: new Date().toISOString() } }
    if (b.decision === 'decline') asked.state = 'declined'
    else if (asked.step === steps.length - 1) asked.state = 'approved'
    else asked.step++
    return reply(200, structuredClone(asked))
  }
  if (key === 'POST /api/plans') return reply(201, plan())
  // Three changes wait for approval (?approvals=none: nothing waits); a decided one leaves the list.
  // ?state=decided: what was decided here, then a few decided days ago, the newest decision first.
  if (key === 'GET /api/plans' && url.searchParams.get('state') === 'decided') {
    const now = new Date().toISOString()
    const here = pendingPlans.filter((p) => decidedPlans.has(p.id)).map((p) => ({ ...p, state: 'applied', decidedAt: now }))
    return reply(200, [...here, ...earlierDecided])
  }
  if (key === 'GET /api/plans') return reply(200, aiParams.get('approvals') === 'none' ? [] : pendingPlans.filter((p) => !decidedPlans.has(p.id)))
  const pendingOne = pendingPlans.find((p) => url.pathname === `/api/plans/${p.id}`)
  if (pendingOne && req.method === 'GET') return reply(200, decidedPlans.has(pendingOne.id) ? { ...pendingOne, state: 'applied' } : pendingOne)
  if (key === 'GET /api/plans/a6/file') {
    const text = launchFiles[url.searchParams.get('path') ?? '']
    return text === undefined ? reply(404, { title: 'No such file.', status: 404 }) : new Response(text, { headers: { 'Content-Type': 'text/plain; charset=utf-8' } })
  }
  if (key === 'GET /api/plans/chat1') return reply(200, chatPlan())
  // A report the chat drafted, at /approvals/report1.
  if (key === 'GET /api/plans/report1')
    return reply(200, plan({ id: 'report1', source: 'mcp:pi', requestedBy: { app: 'pi-chat', appName: 'Chat', appKind: 'chat' }, createdAt: minutesAgo(1),
      planned: { action: 'report-gap', target: 'report', params: { kind: 'bug', title: 'The sales chart is empty after an upload' }, destructive: false,
        summary: 'Report a bug: The sales chart is empty after an upload', changes: [
          { field: 'Title', from: '', to: 'The sales chart is empty after an upload' },
          { field: 'What happened', from: '', to: 'I uploaded sales.csv and asked for a chart by month. The chart came out empty.' },
          { field: 'What you expected', from: '', to: 'A line chart of revenue by month.' },
          { field: 'Steps', from: '', to: '1. Upload sales.csv\n2. Ask the chat for a chart by month' },
          { field: 'Attached chat', from: '', to: 'Chart sales.csv by month' },
        ] } }))
  if (key === 'GET /api/plans/p1') return reply(200, plan({ source: 'mcp:claude-code', planned: { action: 'stop', target: 'plots', summary: 'Stop Plot explorer', destructive: false, changes: [{ field: 'state', from: 'Running', to: 'Stopped' }] } }))
  const decided = url.pathname.match(/^\/api\/plans\/([^/]+)\/(approve|reject)$/)
  if (decided && decided[1] === jobConnectorsPlan.id && decided[2] === 'approve' && params.get('jobplans') === 'off') return reply(409, { title: JOB_PLANS_OFF, status: 409 })
  if (decided) {
    decidedPlans.add(decided[1])
    return reply(200, plan({ id: decided[1], state: decided[2] === 'approve' ? 'applied' : 'rejected' }))
  }
  if (key === 'POST /api/ai/feedback') return reply(204, null)
  if (key === 'POST /api/ai/command' && /\b(create|new)\b/i.test((await req.clone().json()).text))
    return reply(200, {
      reply: 'Here is a new Streamlit app to review before it is created.',
      plans: [],
      draft: { draft: { displayName: 'Sales dashboard', template: 'streamlit', file: 'sales/app.py' }, setBy: ['displayName', 'template', 'file'], errors: [], model: 'claude-opus-5-5' },
      dropped: { refs: 0, actions: 0 },
    })
  if (key === 'POST /api/ai/command')
    return reply(200, {
      reply: 'Plot explorer and Research lab have not been used for over an hour. I can stop both.',
      plans: [
        plan({ id: 'p1', source: 'palette', planned: { action: 'stop', target: 'plots', summary: 'Stop Plot explorer', destructive: false, changes: [{ field: 'state', from: 'Running', to: 'Stopped' }] } }),
        plan({ id: 'p2', source: 'palette', planned: { action: 'stop', target: 'research-lab', summary: 'Stop Research lab', destructive: false, changes: [{ field: 'state', from: 'Running', to: 'Stopped' }] } }),
      ],
      dropped: { refs: 0, actions: 0 },
    })
  if (key === 'POST /api/ai/draft')
    return reply(200, { draft: { displayName: 'Sales', template: 'streamlit', file: 'sales/app.py' }, setBy: ['displayName', 'template', 'file'], errors: [], model: 'claude-opus-5-5' })
  if (key === 'GET /api/admin/report')
    return reply(200, { rows: [
      { ref: 'failures/AppCrashed', title: 'Apps held by: App crashed on start', value: 1, unit: 'apps', objects: ['javo-apps/churn'] },
      { ref: 'failures/NoCapacity', title: 'Apps held by: No machine has room', value: 1, unit: 'apps', objects: ['javo-apps/report'] },
      { ref: 'phase/Running', title: 'Apps Running', value: 7, unit: 'apps', objects: [] },
    ] })
  if (key === 'POST /api/admin/ai/ask')
    return reply(200, { answer: 'One app crashed on start and one waits for a machine with room.', refs: ['failures/AppCrashed', 'failures/NoCapacity'], dropped: { refs: 0, actions: 0 } })
  // Report a gap: on unless ?gaps=off; alice sent two reports, the first filed as an issue that has news.
  // An admin (all but ?admin=0) also reads everyone's. ?gaps=empty: nobody sent one.
  if (key === 'GET /api/gaps/status') return reply(200, params.get('gaps') === 'off' ? { enabled: false } : { enabled: true, repository: 'example-org/feedback', reviewer: params.get('admin') !== '0' || params.get('reviewer') === '1' })
  if (key === 'GET /api/gaps' && params.get('gaps') === 'off') return reply(404, { title: 'Not Found', detail: 'Report a gap is not turned on. A platform admin turns it on with gapReports.enabled.' })
  if (key === 'GET /api/gaps' && params.get('gaps') === 'empty') return reply(200, [])
  if (key === 'GET /api/gaps') return reply(200, url.searchParams.get('all') === 'true' ? everyonesGapReports() : gapReports)
  if (key === 'POST /api/gaps') {
    const sent = { ...(await req.json()), id: `r${gapReports.length + 1}`, createdAt: new Date().toISOString() }
    gapReports.unshift(sent)
    return reply(201, sent)
  }
  if (key === 'GET /api/gaps/unseen') return reply(200, gapUnseen())
  if (key === 'PUT /api/gaps/files') return reply(201, { id: `f${Date.now()}`, name: url.searchParams.get('name') ?? 'screenshot.png', contentType: 'image/png', size: 48213 })
  const gapPath = url.pathname.match(/^\/api\/gaps\/([^/]+)(?:\/(seen|files|chats)(?:\/([^/]+))?)?$/)
  if (gapPath) {
    const r = everyonesGapReports().find((g) => g.id === gapPath[1])
    if (!r) return reply(404, { title: 'No such report.' })
    if (gapPath[2] === 'seen') {
      for (const u of r.updates ?? []) u.seen = true
      return reply(204, null)
    }
    if (gapPath[2] === 'files') return realFetch('/favicon.png')
    if (gapPath[2] === 'chats')
      return reply(200, { id: gapPath[3], title: 'Chart sales.csv by month', messages: [{ id: 'm1', role: 'user', parts: [{ type: 'text', text: 'Chart sales.csv by month.' }] }, { id: 'm2', role: 'assistant', parts: [{ type: 'text', text: 'The chart came out empty: the month column did not parse.' }] }] })
    if (key.startsWith('GET ')) return reply(200, r)
  }
  // ?admin=0 is a member who is not a platform admin, such as an auditor (with ?audit=1).
  if (key === 'GET /api/me') return reply(200, params.get('admin') === '0' ? me : admin)
  // The AI page as on a cluster whose chart points at a model gateway, with nothing saved here. ?identity=person answers further down.
  if (key === 'GET /api/admin/ai' && !personMode) {
    const config = { provider: 'openai', baseURL: 'https://llm.example.com/v1', model: CHAT_MODELS[0], key: true }
    return reply(200, {
      enabled: true, overridden: false, ...config, keyStored: false, keyFrom: 'config', config,
      agent: {
        models: CHAT_MODELS,
        imageModels: aiParams.get('images') === 'off' ? [] : [CHAT_MODELS[0]],
        overridden: false,
        config: { models: CHAT_MODELS, imageModels: [CHAT_MODELS[0]] },
      },
    })
  }
  // The provider's models: ?models=fail says it did not list them.
  if (key === 'GET /api/admin/ai/models') {
    if (aiParams.get('models') === 'fail') return reply(200, { models: [], error: 'The provider did not list its models. Type a model id instead.' })
    return reply(200, { models: [...CHAT_MODELS.map((id, i) => ({ id, images: i === 0 })), { id: 'local/coder' }, { id: 'vendor/vision', images: true }] })
  }
  if (key === 'GET /api/admin/apps') return reply(200, { items: adminApps })
  if (key === 'GET /api/admin/usage') {
    const group = url.searchParams.get('by') === 'group'
    return reply(200, {
      since: at(-7 * 86400),
      totals: { hours: 131.5, people: 3, runningNow: 4 },
      items: group
        ? [
            { key: 'data-science', displayName: 'data-science', hours: 96.5, apps: 6, people: 2, runningNow: 3 },
            { key: 'ops', displayName: 'ops', hours: 35, apps: 2, people: 1, runningNow: 1 },
          ]
        : [
            { key: 'alice-1a2b3c4d', displayName: 'Alice', hours: 74.5, apps: 4, people: 1, runningNow: 2 },
            { key: 'bob-5e6f7a8b', displayName: 'Bob', hours: 35, apps: 2, people: 1, runningNow: 1 },
            { key: 'carol-9c0d1e2f', displayName: 'Carol', hours: 22, apps: 2, people: 1, runningNow: 1 },
          ],
    })
  }
  if (key === 'GET /api/admin/backups') return reply(200, backups)
  if (key === 'POST /api/admin/backups') return reply(201, backups.database.items[0] ?? {})
  if (key === 'GET /api/admin/restores') return reply(200, { items: restores })
  if (key === 'POST /api/admin/backups/now') return reply(201, { job: 'backup', owner: 'alice-1a2b3c4d', runId: 'run-b9' })
  if (key === 'POST /api/admin/backups/restore') return reply(201, { job: 'restore', owner: 'alice-1a2b3c4d', runId: 'run-r9' })
  if (/^POST \/api\/admin\/backups\/[^/]+\/preview$/.test(key)) return reply(200, { rows: previewRows })
  if (/^POST \/api\/admin\/backups\/[^/]+\/restore$/.test(key))
    return reply(200, { rows: previewRows.map((r) => (r.outcome === 'Create' ? { ...r, outcome: 'Created', message: 'Back, waiting for you to start the restored apps.' } : r)) })
  if (/^POST \/api\/admin\/restores\/[^/]+\/release$/.test(key)) {
    restores.splice(0)
    return reply(200, { released: 12 })
  }
  if (key === 'POST /api/workspaces/import/preview') return reply(200, { rows: importRows })
  if (key === 'POST /api/workspaces/import')
    return reply(200, { rows: importRows.map((r) => (r.outcome === 'Create' ? { ...r, outcome: 'Created', message: 'Added, stopped. Start it when you need it.' } : { ...r, outcome: 'Skipped', message: 'Skipped: you already have an app with this name.' })) })
  const verb = url.pathname.match(/^\/api\/workspaces\/([^/]+)\/(stop|start)$/)
  if (req.method === 'POST' && verb) {
    const w = apps.find((a) => a.name === verb[1])
    if (!w) return reply(404, { title: 'No app with that name.' })
    const answer = { ...w, phase: verb[2] === 'stop' ? 'Stopping' : 'Starting' }
    // A started app is up by the next look, so its page shows the ready card.
    if (verb[2] === 'start') Object.assign(w, { phase: 'Running', steps: allReady() })
    return reply(200, answer)
  }
  if (key === 'GET /api/templates') return reply(200, { items: allTemplates, categories: templateCategories })
  if (key === 'GET /api/workspaces') {
    // Created a day apart, newest first, as the API orders them. Some were
    // used since, at spread-out times, so Home's recent apps say today,
    // yesterday and earlier. The idle notebook was used two hours ago, so
    // Home shows an app the platform stopped for being idle.
    const used = [-1800, -86400 * 1.2, undefined, -86400 * 4, -86400 * 9]
    const usedAt = (w: (typeof listed)[number], i: number) => (w.name === 'notebook' ? -7200 : used[i])
    const dated = (items: typeof listed) =>
      items.map((w, i) => {
        const u = usedAt(w, i)
        return { ...w, createdAt: at(-86400 * (i + 1)), ...(u !== undefined ? { lastActiveAt: at(u) } : {}) }
      })
    return reply(200, { items: dated(url.searchParams.get('previews') === 'true' ? [...listed, ...previewApps] : listed) })
  }
  const previews = url.pathname.match(/^\/api\/workspaces\/([^/]+)\/previews$/)
  if (previews && previewSettings[previews[1]]) {
    if (req.method === 'PUT') {
      const b = await req.json()
      previewSettings[previews[1]] = { enabled: b.enabled, max: b.max, forks: !!b.forks }
    }
    return reply(200, previewsView(previews[1]))
  }
  if (key === 'GET /api/previews') return reply(200, { available: true, max: 3, maxAllowed: 5, forksWarning: FORKS_WARNING })
  if (key === 'POST /api/previews/webhook') {
    const id = hex(16)
    return reply(200, { id, url: `${window.location.origin}/hooks/github/${id}`, secret: hex(32), notice: 'Copy the secret now. It is shown once and cannot be shown again.' })
  }
  if (key === 'POST /api/workspaces/site/previews/webhook') {
    return reply(200, {
      url: `${window.location.origin}/hooks/github/${hex(16)}`,
      secret: hex(32),
      notice: 'Copy the secret now. It is shown once and cannot be shown again.',
    })
  }
  const source = url.pathname.match(/^\/api\/workspaces\/([^/]+)\/(redeploy|source\/token)$/)
  if (source) {
    const w = [...apps, ...previewApps].find((a) => a.name === source[1])
    if (!w) return reply(404, { title: 'No app with that name.' })
    if (source[2] === 'redeploy') return reply(200, { ...w, phase: 'Starting', steps: stepsAt(2, 'Starting') })
    if (w.source) w.source = { ...w.source, hasToken: req.method === 'PUT' }
    return reply(204, null)
  }
  if (key === 'GET /api/sizes') return reply(200, { items: singleNodeSizes, custom: allowance })
  if (key === 'GET /api/idle-stop') return reply(200, idlePolicy)
  // Home's layout, kept for the tab. ?embed=1 is a gateway that serves every app on an address of its own,
  // so an app block frames its app; the running apps then answer from mock/public/sample-app.html.
  if (url.pathname === '/api/home') {
    const HOME_KEY = 'mock-home'
    const stored = window.sessionStorage.getItem(HOME_KEY)
    const view = (raw: string | null) => {
      const kept = raw ? (JSON.parse(raw) as { rev: number; layout: unknown }) : undefined
      return { custom: !!kept, rev: kept?.rev ?? 0, layout: kept?.layout, updatedAt: kept ? new Date().toISOString() : undefined, embedApps: embedApps }
    }
    if (req.method === 'GET') return aiParams.get('home') === 'down' ? reply(500, { title: 'The server failed.' }) : reply(200, view(stored))
    if (req.method === 'DELETE') {
      window.sessionStorage.removeItem(HOME_KEY)
      return reply(204, null)
    }
    if (req.method === 'PUT') {
      const next = JSON.stringify({ rev: (stored ? (JSON.parse(stored) as { rev: number }).rev : 0) + 1, layout: await req.json() })
      window.sessionStorage.setItem(HOME_KEY, next)
      return reply(200, view(next))
    }
  }
  if (key === 'GET /api/shared')
    return reply(200, {
      empty: 'Nothing has been shared with you yet.',
      items: [
        { name: 'forecast', displayName: 'Sales forecast', template: 'panel', kind: 'panel', phase: 'Running', url: 'https://apps.example.com/u/bob/forecast/', owner: { id: 'bob-bbbbbbbb', displayName: 'Bob' }, via: 'user', createdAt: at(-86400 * 2.5) },
        { name: 'pricing', displayName: 'Pricing simulator', template: 'claude-code', kind: 'claude-code', phase: 'Running', url: 'https://apps.example.com/u/bob/pricing/', owner: { id: 'bob-bbbbbbbb', displayName: 'Bob' }, via: 'user', createdAt: at(-86400 * 3.5), agentPrompt: 'Make a pricing simulator where I can drag a price slider and see projected revenue and churn.' },
        { name: 'kpis', displayName: 'Team KPIs', template: 'dash', kind: 'dash', phase: 'Stopped', url: 'https://apps.example.com/u/carol/kpis/', owner: { id: 'carol-cccccccc', displayName: 'Carol' }, via: 'group', createdAt: at(-86400 * 6.5) },
      ],
    })
  if (key === 'GET /api/storage') return reply(200, storage)
  if (key === 'GET /api/storage/placement') {
    const fits = url.searchParams.get('size') !== 'large'
    const text = `You have 2 apps on machine cpu-standard-3 with 5 CPUs free. ${fits ? 'This app fits.' : 'This app will wait until you stop something.'}`
    const placement = notice(fits ? 'PlacementFits' : 'PlacementWaits', fits ? 'info' : 'warn', 'Will run next to your other apps', text, fits ? 'Nothing to do.' : 'Stop an app to make room, or ask an admin to enable shared storage.')
    return reply(200, { coLocated: noshared, fits, freeCPU: 5, freeMemory: 8 * 2 ** 30, node: 'cpu-standard-3', runningApps: ['Sales app', 'Research lab'], ...(noshared ? { notice: placement } : {}) })
  }
  if (url.pathname === '/api/admin/agents' && me.roles.includes('platform-admin')) {
    if (req.method === 'PUT') agentSettings = { ...agentSettings, allowTrusted: (await req.json()).allowTrusted }
    return reply(200, agentSettings)
  }
  if (url.pathname.startsWith('/api/admin/connector-policies') && me.roles.includes('platform-admin')) {
    if (connectorsOff) return reply(409, { status: 409, title: 'Connectors are off on this platform (connectors.enabled in the platform config).' })
    if (key === 'GET /api/admin/connector-policies') return reply(200, policySet)
    if (key === 'POST /api/admin/connector-policies/evaluate') return reply(200, tryPolicy(await req.json()))
  }
  // Memory is on in the mock unless ?memory=off; ?memory=none has nothing remembered.
  if (url.pathname.startsWith('/api/memories')) {
    if (params.get('memory') === 'off') return reply(404, { status: 404, title: 'Memory is off on this platform.' })
    if (key === 'GET /api/memories') return reply(200, params.get('memory') === 'none' ? [] : memories)
    if (req.method === 'DELETE') {
      const i = memories.findIndex((m) => `/api/memories/${m.id}` === url.pathname)
      if (i < 0) return reply(404, { status: 404, title: 'No such memory.' })
      memories.splice(i, 1)
      return reply(204, null)
    }
  }
  // Frames is on in the mock unless ?frames=off; ?frames=signin has no token for the person, ?frames=none no Frames.
  if (url.pathname.startsWith('/api/frames')) {
    const frames = params.get('frames')
    const name = decodeURIComponent(url.pathname.slice('/api/frames/'.length))
    const state = frames === 'off' ? 'off' : frames === 'signin' ? 'not_connected' : 'ok'
    const message =
      state === 'off' ? 'Frames is not set up on this platform.' : state === 'not_connected' ? "Sign out and sign in again to read your organization's Frames." : undefined
    if (key === 'GET /api/frames') {
      // ?parents=true reads what each inherits from, as the gateway does with one get_frame per Frame.
      const withParents = url.searchParams.get('parents') === 'true'
      const list =
        state === 'ok' && frames !== 'none'
          ? mockFrames.map(({ name, version, description, parents }) => ({ name, version, description, ...(withParents && parents.length ? { parents } : {}) }))
          : []
      return reply(200, { state, message, frames: list })
    }
    if (req.method === 'GET' && name) {
      if (state !== 'ok') return reply(200, { state, message, name, markdown: '' })
      const f = mockFrames.find((x) => x.name === name)
      if (!f) return reply(404, { status: 404, title: `There is no Frame named ${name} that you can read.` })
      return reply(200, { state, name, markdown: f.markdown })
    }
  }
  if (url.pathname.startsWith('/api/app-calls/')) {
    // An app another person made, asking to call as you (open /settings/connections?app=a-board).
    const m = url.pathname.match(/^\/api\/app-calls\/apps\/([^/]+)(\/consent)?$/)
    if (key === 'GET /api/app-calls/consents') {
      const gone = params.get('appCalls') === 'unavailable' ? { calls: [], rules: [], agreedAt: at(-86400 * 9), unavailable: true } : {}
      return reply(200, appAsk.agreed ? [{ ...appAsk, ...gone }] : [])
    }
    if (!m || m[1] !== appAsk.app.id) return reply(404, { status: 404, title: 'App not found.' })
    if (req.method === 'GET' && !m[2]) return reply(200, appAsk)
    if (req.method === 'PUT' && m[2]) {
      appAsk = { ...appAsk, agreed: true, agreedAt: new Date().toISOString() }
      return reply(200, appAsk)
    }
    if (req.method === 'DELETE' && m[2]) {
      appAsk = { ...appAsk, agreed: false, agreedAt: undefined }
      return new Response(null, { status: 204 })
    }
  }
  if (url.pathname.startsWith('/api/connectors')) {
    if (connectorsOff) return reply(409, { status: 409, title: 'Connectors are off on this platform (connectors.enabled in the platform config).' })
    if (key === 'GET /api/connectors') return reply(200, { items: connectors.filter((c) => c.enabled).map(myConnector) })
    if (key === 'POST /api/connectors/oauth/complete') {
      const b = await req.json()
      // As the gateway does, the answer must come back on the page of the connector it was started for.
      const shared = connectors.find((x) => `mock-shared-${x.id}` === b.state && x.slug === b.slug)
      if (shared && b.code) {
        const what = JSON.parse(window.sessionStorage.getItem(`javo.mock.shared.${shared.id}`) ?? '{}') as { name?: string; groups?: string[]; connection?: string }
        if (!what.connection) addShared(shared, { name: what.name ?? 'Shared', account: 'team@example.com', credential: 'oauth', groups: what.groups ?? [] })
        return reply(200, { connector: myConnector(shared), shared: true })
      }
      const c = connectors.find((x) => `mock-${x.id}` === b.state && x.slug === b.slug)
      if (!c || !b.code) return reply(400, { status: 400, title: 'This sign-in expired or was already used. Connect again from Connected accounts.' })
      mockConnections[c.id] = { connectedAt: new Date().toISOString(), status: 'active' }
      saveConnections()
      return reply(200, { connector: myConnector(c) })
    }
    const m = url.pathname.match(/^\/api\/connectors\/([^/]+)\/(connect|connection|check|use)$/)
    const c = m ? connectors.find((x) => x.id === m[1] && x.enabled) : undefined
    if (!c) return reply(404, { status: 404, title: 'No such connector, or you may not use it.' })
    if (req.method === 'POST' && m?.[2] === 'connect') return reply(200, { authorizeUrl: mockAuthorize(c) })
    if (req.method === 'PUT' && m?.[2] === 'use') {
      const id = (await req.json()).shared as string
      if (id && !sharedOf(c).some((s) => s.id === id && s.confirmed)) return reply(404, { status: 404, title: 'No such shared account, or it is not open to you.' })
      mockUsing[c.id] = id
      return reply(200, { connector: myConnector(c) })
    }
    if (req.method === 'POST' && m?.[2] === 'check') {
      if (!mockConnections[c.id]) return reply(404, { status: 404, title: 'You have not connected this connector.' })
      return reply(200, { connector: myConnector(c) })
    }
    if (req.method === 'DELETE' && m?.[2] === 'connection') {
      delete mockConnections[c.id]
      saveConnections()
      return reply(200, { revoke: 'kept', accessUrl: 'https://accounts.example.com/access' })
    }
  }
  if (url.pathname.startsWith('/api/admin/connectors')) {
    if (connectorsOff) return reply(409, { status: 409, title: 'Connectors are off on this platform (connectors.enabled in the platform config).' })
    if (key === 'GET /api/admin/connectors/catalog') return reply(200, { items: connectorCatalog, redirectUriPrefix: connectorRedirect })
    if (key === 'GET /api/admin/connectors') return reply(200, { items: connectors.map(withConnections) })
    const act = url.pathname.match(/^\/api\/admin\/connectors\/([^/]+)\/tools\/refresh$/)
    if (act) {
      const j = connectors.findIndex((c) => c.id === act[1])
      if (j < 0) return reply(404, { status: 404, title: 'No such connector, or you may not use it.' })
      const c = connectors[j]
      // The server lists one tool more each time, so a refresh shows a change.
      const tools = (c.tools ?? []) as { name: string }[]
      const extra = { name: `new_tool_${tools.length + 1}`, description: 'A tool the server added since the last snapshot', readOnlyHint: false }
      connectors[j] = { ...c, tools: [...tools, extra], rev: `r-${++connectorRev}`, updatedAt: new Date().toISOString() }
      return reply(200, withConnections(connectors[j]))
    }
    const sh = url.pathname.match(/^\/api\/admin\/connectors\/([^/]+)\/shared(?:\/([^/]+))?(?:\/(confirm|key))?$/)
    if (sh) {
      const c = connectors.find((x) => x.id === sh[1])
      if (!c) return reply(404, { status: 404, title: 'No such connector, or you may not use it.' })
      const b = req.method === 'DELETE' || sh[3] === 'confirm' ? {} : await req.json()
      if (b.name && sharedOf(c).some((s) => s.name.toLowerCase() === b.name.toLowerCase()))
        return reply(409, { status: 409, title: 'This connector already has a shared account with that name. Pick another name.' })
      if (sh[2] === 'connect') {
        window.sessionStorage.setItem(`javo.mock.shared.${c.id}`, JSON.stringify(b))
        return reply(200, { authorizeUrl: mockAuthorize(c).replace(`state=mock-${c.id}`, `state=mock-shared-${c.id}`) })
      }
      if (!sh[2]) {
        if (b.header && /^(authorization|host|cookie|connection)$/i.test(b.header))
          return reply(422, { status: 422, title: 'Unprocessable Entity', errors: [{ location: 'body.header', message: 'Name a header of up to 64 letters, digits and dashes, such as X-Api-Key, or leave it empty to send the key as a bearer token.' }] })
        addShared(c, { name: b.name, account: '', credential: 'key', header: b.header, groups: b.groups ?? [] })
        return reply(200, withConnections(c))
      }
      const s = sharedOf(c).find((x) => x.id === sh[2])
      if (!s) return reply(404, { status: 404, title: 'No such shared account, or it is not open to you.' })
      if (req.method === 'DELETE') {
        mockShared[c.id] = sharedOf(c).filter((x) => x !== s)
        return reply(200, s.credential === 'key' ? { revoke: 'skipped' } : { revoke: 'kept', accessUrl: 'https://accounts.example.com/access' })
      }
      if (sh[3]) s.confirmed = sh[3] === 'confirm'
      else if (!sh[3]) s.groups = b.groups ?? []
      return reply(200, withConnections(c))
    }
    if (key === 'POST /api/admin/connectors') {
      const b = await req.json()
      const slug = b.slug || connectorCatalog.find((e) => e.id === b.catalogId)?.slug
      if (!/^[a-z][a-z0-9]{1,30}$/.test(slug ?? ''))
        return reply(422, { status: 422, title: 'Something in this form is not valid. Check it and try again.', errors: [{ location: 'body.slug', message: 'Use 2 to 31 lowercase letters and digits, starting with a letter, such as slack.' }] })
      if (connectors.some((c) => c.slug === slug)) return reply(409, { status: 409, title: `A connector called ${slug} already exists. Pick another short name.` })
      const c = connectorFrom({ ...b, slug })
      connectors.push(c)
      connectors.sort((x, y) => x.slug.localeCompare(y.slug))
      return reply(201, c)
    }
    const one = url.pathname.match(/^\/api\/admin\/connectors\/([^/]+)$/)
    const i = one ? connectors.findIndex((c) => c.id === one[1]) : -1
    if (i < 0) return reply(404, { status: 404, title: 'No such connector, or you may not use it.' })
    if (req.method === 'GET') return reply(200, withConnections(connectors[i]))
    if (req.method === 'DELETE') {
      connectors.splice(i, 1)
      return reply(204, null)
    }
    if (req.method === 'PUT') {
      const b = await req.json()
      if (b.rev !== connectors[i].rev) return reply(409, { status: 409, title: 'Someone else saved this connector in the meantime. Reload it and make your change again.' })
      connectors[i] = connectorFrom(b, connectors[i])
      return reply(200, withConnections(connectors[i]))
    }
  }
  if (url.pathname.startsWith('/api/admin/ai/limits') && me.roles.includes('platform-admin')) {
    if (params.get('limits') === 'denied') return reply(403, { status: 403, title: 'Forbidden', detail: 'Only members of llm-usage-admins may manage spending limits.' })
    const kind = url.pathname.slice('/api/admin/ai/limits'.length)
    if (req.method === 'GET') return reply(200, limitSet)
    const b = req.method === 'PUT' ? ((await req.json()) as { limit: string | null; group?: string; subject?: string; name?: string }) : undefined
    if (b && b.limit !== null && !/^\d+(\.\d+)?$/.test(String(b.limit))) return reply(400, { status: 400, title: 'Bad Request', detail: 'The limit is not an amount.' })
    if (kind === '/default') limitSet.default = b ? { limit: b.limit } : null
    if (kind === '/groups') {
      const group = b?.group ?? url.searchParams.get('group') ?? ''
      limitSet.groups = limitSet.groups.filter((g) => g.group !== group)
      if (b) limitSet.groups.push({ group, limit: b.limit })
    }
    if (kind === '/people') {
      const subject = b?.subject ?? url.searchParams.get('subject') ?? ''
      const was = limitSet.people.find((x) => x.subject === subject)
      limitSet.people = limitSet.people.filter((x) => x.subject !== subject)
      if (b) limitSet.people.push({ subject, limit: b.limit, ...(was?.username || b.name ? { username: was?.username ?? b.name } : {}) })
    }
    return b ? reply(200, b) : reply(204, null)
  }
  if (url.pathname === '/api/admin/ai' && me.roles.includes('platform-admin')) {
    if (req.method === 'PUT') {
      const b = await req.json()
      const key = b.apiKey ? String(b.apiKey) : ''
      const keyStored = key ? true : b.removeKey ? false : aiSettings.keyStored
      aiSettings = {
        ...aiSettings,
        overridden: true,
        provider: 'openai',
        baseURL: b.baseURL ?? '',
        model: b.model,
        keyStored,
        keyLast4: key ? key.slice(-4) : keyStored ? aiSettings.keyLast4 : '',
        keyFrom: keyStored ? 'settings' : 'none',
        updatedAt: new Date().toISOString(),
      }
      return reply(200, aiSettings)
    }
    if (req.method === 'DELETE') {
      aiSettings = { ...aiSettingsFromConfig }
      return reply(204, null)
    }
    return reply(200, aiSettings)
  }
  if (key === 'GET /api/admin/storage') {
    return me.roles.includes('platform-admin')
      ? reply(200, adminStorage)
      : reply(404, { status: 404, title: 'Not found' })
  }
  const resize = url.pathname.match(/^\/api\/workspaces\/([^/]+)\/size$/)
  if (req.method === 'PUT' && resize) {
    const w = apps.find((a) => a.name === resize[1])
    if (!w) return reply(404, { title: 'No app with that name.' })
    const b = await req.json()
    w.size = b.size ?? ''
    w.resources = b.resources
    return reply(200, w)
  }
  const access = url.pathname.match(/^\/api\/workspaces\/([^/]+)\/api-access$/)
  if (req.method === 'PUT' && access) {
    const w = apps.find((a) => a.name === access[1])
    if (!w) return reply(404, { title: 'No app with that name.' })
    w.apiAccess = (await req.json()).apiAccess
    return reply(200, w)
  }
  const modelAccessPath = url.pathname.match(/^\/api\/workspaces\/([^/]+)\/model-access$/)
  if (req.method === 'PUT' && modelAccessPath) {
    const w = apps.find((a) => a.name === modelAccessPath[1])
    if (!w) return reply(404, { title: 'No app with that name.' })
    Object.assign(w, modelAccessOf((await req.json()).modelAccess))
    return reply(200, w)
  }
  const opens = url.pathname.match(/^\/api\/workspaces\/([^/]+)\/folders$/)
  if (req.method === 'PUT' && opens) {
    const w = apps.find((a) => a.name === opens[1])
    if (!w?.folders) return reply(404, { title: 'No app with that name.' })
    const grants: Grant[] = (await req.json()).folders ?? []
    const problem = grantProblem(w.folders.project, grants)
    if (problem) return reply(422, { title: 'Unprocessable Entity', errors: [{ location: 'body.folders', message: problem }] })
    w.folders = { ...w.folders, grants }
    return reply(200, w)
  }
  const trust = url.pathname.match(/^\/api\/workspaces\/([^/]+)\/trust$/)
  if (req.method === 'PUT' && trust) {
    const w = apps.find((a) => a.name === trust[1])
    if (!w?.trust) return reply(404, { title: 'No app with that name.' })
    const b = await req.json()
    w.trust = b.trusted ? { allowed: true, until: new Date(Date.now() + (b.hours ?? 8) * 3600_000).toISOString() } : { allowed: true }
    return reply(200, w)
  }
  const idle = url.pathname.match(/^\/api\/workspaces\/([^/]+)\/idle-stop$/)
  if (req.method === 'PUT' && idle) {
    const w = apps.find((a) => a.name === idle[1])
    if (!w) return reply(404, { title: 'No app with that name.' })
    w.idleStopMinutes = (await req.json()).idleStopMinutes
    return reply(200, w)
  }
  const relaunch = url.pathname.match(/^\/api\/workspaces\/([^/]+)\/launch$/)
  if (req.method === 'PUT' && relaunch) {
    const w = apps.find((a) => a.name === relaunch[1])
    if (!w) return reply(404, { title: 'No app with that name.' })
    const b = await req.json()
    if (w.image && !String(b.image ?? '').includes('/')) {
      return reply(422, { title: 'Invalid', errors: [{ location: 'body.image', message: 'Images from docker.io are not allowed here. Use an image from ghcr.io/example.' }] })
    }
    Object.assign(w, { command: b.command ?? '', image: b.image ?? '', port: b.port ?? 0 })
    return reply(200, w)
  }
  const sub = url.pathname.match(/^\/api\/workspaces\/([^/]+)\/(events|logs)$/)
  if (req.method === 'GET' && sub) {
    if (sub[2] === 'events') return reply(200, { items: events[sub[1]] ?? [] })
    const previous = url.searchParams.get('previous') === 'true'
    if (url.searchParams.get('step') === 'Built') return reply(200, { lines: buildLines(sub[1]), restarts: 2 })
    const restarts = sub[1] === 'churn' ? 6 : sub[1] === 'orders-api' ? 1 : 0
    return reply(200, { lines: previous ? lines(sub[1], true) : lines(sub[1]).slice(-Number(url.searchParams.get('tail') ?? 200)), restarts })
  }
  if (req.method === 'GET' && detail) {
    const w = [...apps, ...previewApps].find((a) => a.name === detail[1])
    return w ? reply(200, w) : reply(404, { title: 'Not Found', detail: 'No app with that name.' })
  }
  if (key === 'POST /api/workspaces') {
    const b = await req.json()
    if (b.displayName === 'Sales app') {
      return reply(422, { title: 'Unprocessable Entity', errors: [{ location: 'body.displayName', message: 'You already have an app called "Sales app".' }] })
    }
    const t = allTemplates.find((x) => x.name === b.template)
    const project = lockProject(b)
    const problem = project && b.folders ? grantProblem(project, b.folders) : undefined
    if (problem) return reply(422, { title: 'Unprocessable Entity', errors: [{ location: 'body.folders', message: problem }] })
    const made = ws('new-app', b.displayName, 'Pending', stepsAt(0, 'Starting'), {
      ...(t ? { template: t.name, kind: t.kind } : {}),
      file: b.file ?? '',
      ...(project ? { folders: lockView(project, b.folders ?? []) } : {}),
    })
    // The page it opens on shows what was asked for.
    apps.splice(0, apps.length, ...apps.filter((a) => a.name !== made.name), made)
    return reply(201, made)
  }
  if (key === 'GET /api/workspace-folders') {
    const q = url.searchParams
    const displayName = q.get('displayName') ?? ''
    if (!/[a-z]/i.test(displayName)) {
      return reply(422, { title: 'Unprocessable Entity', errors: [{ location: 'query.displayName', message: 'The name needs at least one letter.' }] })
    }
    const project = lockProject({ template: q.get('template') ?? '', displayName, file: q.get('file') ?? '', sample: q.get('sample') === 'true' })
    return reply(200, project ? { folders: lockView(project) } : {})
  }
  if (key === 'GET /api/files') {
    if (filesMode === 'starting') return reply(503, { status: 503, reason: 'HomeStarting', ...REASONS.HomeStarting }, { 'Retry-After': '2' })
    if (url.searchParams.get('place') === 'group:data-science') {
      const entries = [{ name: 'shared-notes.md', kind: 'file', size: 1024, modified: '2026-10-20T10:00:00Z' }]
      return reply(200, { path: '', entries, count: 1, truncated: false })
    }
    if (filesMode === 'busy') return reply(409, { status: 409, reason: 'HomeBusy', ...REASONS.HomeBusy })
    const p = url.searchParams.get('path') ?? ''
    const entries = folders[p]
    if (!entries) return reply(404, { status: 404, title: 'That folder does not exist' })
    const stale = filesMode === 'stale'
    return reply(200, { path: p, entries, count: entries.length, truncated: false, stale, ageSeconds: stale ? 40 : 0 })
  }
  if (key === 'POST /api/files/warm') return reply(204, null)
  if (key === 'GET /api/files/raw' && url.searchParams.get('path') === 'plots/app.py') {
    const text = 'from bokeh.plotting import curdoc, figure\n\np = figure(title="Plots")\np.line([1, 2, 3], [4, 6, 5])\ncurdoc().add_root(p)\n'
    return new Response(text, { status: 200, headers: { 'Content-Type': 'text/plain', ETag: '"92-1"', 'Content-Length': String(text.length) } })
  }
  if (key === 'DELETE /api/files/folder') {
    const p = url.searchParams.get('path') ?? ''
    const dir = folders[p.slice(0, Math.max(p.lastIndexOf('/'), 0))]
    const at = dir?.findIndex((e) => e.kind === 'folder' && e.name === p.slice(p.lastIndexOf('/') + 1)) ?? -1
    if (!p.includes('/')) return reply(422, { status: 422, title: 'Folders at the top of your home folder cannot be deleted here, because apps and workflows keep their files in them. Delete what is inside instead.' })
    if (at < 0) return reply(404, { status: 404, title: 'That folder does not exist' })
    dir.splice(at, 1)
    for (const f of Object.keys(folders)) if (f === p || f.startsWith(`${p}/`)) delete folders[f]
    return reply(204, null)
  }
  if (key === 'DELETE /api/files/raw') {
    const p = url.searchParams.get('path') ?? ''
    const dir = folders[p.slice(0, Math.max(p.lastIndexOf('/'), 0))]
    const at = dir?.findIndex((e) => e.kind === 'file' && e.name === p.slice(p.lastIndexOf('/') + 1)) ?? -1
    if (at < 0) return reply(404, { status: 404, title: 'That file does not exist' })
    dir.splice(at, 1)
    return reply(204, null)
  }
  if (key === 'GET /api/info') return reply(200, { apiDocs: tokenParams.get('docs') !== '0', tokenMaxDays: 90, audit: !!auditView })
  if (key === 'GET /api/audit/access') return reply(200, { show: auditAccess === 'admitted', reason: auditAccess })
  if (key === 'GET /api/audit/events') return reply(...auditPage())
  if (key === 'GET /api/tokens') return reply(200, tokens)
  if (key === 'POST /api/tokens') {
    const b = await req.json()
    if (tokens.some((t) => t.name === b.name)) {
      return reply(422, { title: 'Unprocessable Entity', errors: [{ location: 'body.name', message: `You already have a token called "${b.name}".` }] })
    }
    const prefix = `javo_${hex(4)}_`
    const now = new Date().toISOString()
    const t = { id: `tok-${hex(4)}`, name: b.name, scope: b.scope, prefix, createdAt: now, ...(b.expiresInDays ? { expiresAt: new Date(Date.now() + b.expiresInDays * 86400000).toISOString() } : {}) }
    tokens.unshift(t)
    return reply(201, { ...t, token: prefix + hex(24) })
  }
  if (key === 'GET /api/secrets') return reply(200, secrets)
  if (key === 'POST /api/secrets') {
    const b = await req.json()
    if (secrets.some((s) => s.name === b.name)) {
      return reply(422, { title: 'Unprocessable Entity', errors: [{ location: 'body.name', message: 'You already have a secret with this name. Pick another name, or change that secret\'s value.' }] })
    }
    const now = new Date().toISOString()
    const s = { name: b.name, note: b.note ?? '', createdAt: now, updatedAt: now, apps: [], jobs: [] }
    secrets.push(s)
    return reply(201, s)
  }
  const sec = url.pathname.match(/^\/api\/secrets\/([^/]+)$/)
  if (sec) {
    const i = secrets.findIndex((s) => s.name === sec[1])
    if (i < 0) return reply(404, { title: 'No secret with that name.' })
    if (req.method === 'PUT') {
      const b = await req.json()
      Object.assign(secrets[i], { ...(b.note !== undefined ? { note: b.note } : {}), updatedAt: new Date().toISOString() })
      return reply(200, secrets[i])
    }
    if (req.method === 'DELETE') {
      const users = [...secrets[i].apps, ...secrets[i].jobs]
      if (users.length) {
        return reply(409, { status: 409, title: `In use by ${users.map((a) => a.displayName).join(', ')}. Take the secret off them first.` })
      }
      secrets.splice(i, 1)
      return reply(204, null)
    }
  }
  const srcToken = url.pathname.match(/^\/api\/workspaces\/([^/]+)\/source\/token$/)
  if (srcToken && (req.method === 'PUT' || req.method === 'DELETE')) {
    const w = apps.find((a) => a.name === srcToken[1])
    if (!w?.source) return reply(404, { title: 'No app with that name.' })
    const secret = req.method === 'PUT' ? (await req.json()).secret : ''
    w.source = { ...w.source, tokenSecret: secret, hasToken: !!secret }
    return reply(204, null)
  }
  const appEnv = url.pathname.match(/^\/api\/workspaces\/([^/]+)\/env$/)
  if (req.method === 'PUT' && appEnv) {
    const w = apps.find((a) => a.name === appEnv[1])
    if (!w) return reply(404, { title: 'No app with that name.' })
    w.env = (await req.json()).env
    return reply(200, w)
  }
  const tok = url.pathname.match(/^\/api\/tokens\/([^/]+)$/)
  if (req.method === 'DELETE' && tok) {
    const i = tokens.findIndex((t) => t.id === tok[1])
    if (i < 0) return reply(404, { title: 'Not Found', detail: 'No token with that id.' })
    tokens.splice(i, 1)
    return reply(204, null)
  }
  if (key === 'GET /api/engines') return reply(200, { items: engines })
  // ?calendar=none: no Google Calendar connected; ?calendar=off: none to read; ?calendar=slow: answers after 3 seconds, for Today's skeleton.
  if (key === 'GET /api/calendar/events') {
    const cal = aiParams.get('calendar')
    if (cal === 'slow') await new Promise((r) => setTimeout(r, 3000))
    const empty = { events: [], incomplete: false, withheld: [], unasked: [] }
    if (cal === 'none') return reply(200, { ...empty, state: 'not_connected', connector: 'Google Calendar', connectUrl: `${url.origin}/settings/connections`, message: 'Connect Google Calendar to read it.' })
    if (cal === 'off') return reply(200, { ...empty, state: 'off', message: 'There is no calendar to read.' })
    // Today has its own meetings; another day of the week has a few of its own, so picking it shows them.
    const from = new Date(url.searchParams.get('from') ?? Date.now())
    const events = from.toDateString() === new Date(new Date().setHours(0, 0, 0, 0)).toDateString() ? todayMeetings() : otherDayMeetings(from)
    return reply(200, { ...empty, state: 'ok', connector: 'Google Calendar', events })
  }
  // Another day's runs for Home: each of today's workflows ran at its hour on a day gone by (one failed on odd days) and runs then on a day to come.
  if (key === 'GET /api/job-runs') {
    const from = new Date(url.searchParams.get('from') ?? Date.now())
    // Every day in the range: those gone by ran, the rest are still to run.
    const to = new Date(url.searchParams.get('to') ?? from.getTime() + 86_400_000)
    const today = new Date().setHours(0, 0, 0, 0)
    const days: Date[] = []
    for (let d = new Date(from.getFullYear(), from.getMonth(), from.getDate()); d < to; d = new Date(d.getFullYear(), d.getMonth(), d.getDate() + 1)) days.push(d)
    const items = todayJobs().map((j, i) => {
      const at = (d: Date) => new Date(d.getFullYear(), d.getMonth(), d.getDate(), 7 + 3 * i).toISOString()
      const outcome = (d: Date) => (i === 1 && d.getDate() % 2 ? 'Failed' : 'Succeeded')
      return {
        job: j.name,
        runs: days.filter((d) => d.getTime() < today).reverse().map((d) => ({ id: `${j.name}-${d.getMonth() + 1}-${d.getDate()}`, trigger: 'schedule', outcome: outcome(d), title: outcome(d) === 'Failed' ? 'The script exited with an error' : undefined, scheduledTime: at(d), startTime: at(d), finishTime: at(d), outputs: [] })),
        scheduled: days.filter((d) => d.getTime() >= today).map(at),
        moreScheduled: false,
      }
    })
    return reply(200, { items })
  }
  // Shared workflows (nebari-dev/tapas#319); ?sharing=off answers as an install with sharing off.
  if (url.pathname === '/api/workflows' || url.pathname.startsWith('/api/workflows/') || /^\/api\/jobs\/[^/]+\/(publish|publish-preview|workflow-version)$/.test(url.pathname)) {
    if (aiParams.get('sharing') === 'off') return reply(404, { title: 'Sharing workflows is not turned on on this install.' })
    if (key === 'GET /api/workflows') return reply(200, { items: [wf.workflow] })
    if (key === 'GET /api/workflows/w-1') return reply(200, wf.mailer)
    // It asks people and uses a model, so the review page shows both.
    if (key === 'GET /api/workflows/w-1/versions/2') return reply(200, { ...wf.mailerV2, workflow: { ...wf.mailerV2.workflow, model: true, access: { ...wf.mailerV2.workflow.access, askPeople: true } } })
    if (key === 'GET /api/workflows/w-1/versions/1') return reply(200, { ...wf.mailerV2, ...wf.versions[1] })
    if (key === 'GET /api/workflows/w-1/versions/2/changes') return reply(200, wf.changes)
    if (key === 'POST /api/workflows/w-1/install') return reply(201, { job: wf.installedJob })
    if (key === 'DELETE /api/workflows/w-1') return reply(204, null)
    // A command job's folder holds only its script: Tapas writes the workflow files from the job. ?folder= reads another; ?script=none finds no script.
    if (key.endsWith('/publish-preview')) {
      // ?preview=slow: a folder too big to read in time, as the server answers it after its limit.
      if (aiParams.get('preview') === 'slow') {
        await new Promise((r) => setTimeout(r, 4000))
        return reply(422, { title: 'Reading the folder took longer than 20 seconds, so it was stopped. A folder with many files is slow to read: leave large folders out with .gitignore or [tool.nebi.bundle] exclude in pixi.toml, or choose a smaller folder.' })
      }
      const folder = url.searchParams.get('folder') ?? (aiParams.get('script') === 'none' ? '' : 'samples/chat/pr-summary')
      if (!folder) return reply(422, { title: 'No script of this job was found in a folder of your home. Choose the folder to publish.' })
      const made = (path: string, text?: string) => ({ path, size: text?.length ?? 9000, digest: `sha256:${path}`, generated: true, ...(text ? { text } : {}) })
      return reply(200, { name: 'morning-pr-summary', description: "Sums up yesterday's pull requests.", tag: 'sha-0123456789ab', plan: 'plan-1', latest: 0, agentMade: true, jobVersion: 3, folder, script: 'samples/chat/pr-summary/run.py', left: [],
        files: [{ path: 'README.md', size: 34, digest: 'sha256:1' }, made('SKILL.md', "---\ndescription: Sums up yesterday's pull requests.\nname: morning-pr-summary\n---\n"), { path: 'pixi.lock', size: 9000, digest: 'sha256:3' },
          made('pixi.toml', '[workspace]\nname = "pr-summary"\nchannels = ["conda-forge"]\nplatforms = ["linux-64"]\n\n[dependencies]\npython = "==3.13.18"\n\n[tasks.run]\ncmd = "python run.py"\n'), { path: 'run.py', size: 40, digest: 'sha256:5' },
          made('workflow.yaml', 'task: run\ntriggers:\n- cron: 0 8 * * 1-5\n  kind: schedule\n  timeZone: Europe/London\n')] })
    }
    if (req.method === 'POST' && key === 'POST /api/jobs/morning-pr-summary/publish') return reply(201, { workflow: { ...wf.workflow, name: 'morning-pr-summary', latest: 1 }, version: { ...wf.versions[1], version: 1 } })
    if (req.method === 'POST' && key.endsWith('/publish')) return reply(201, { workflow: { ...wf.workflow, latest: 3 }, version: { ...wf.versions[0], version: 3 } })
    if (req.method === 'PUT' && key.endsWith('/workflow-version')) return reply(200, wf.installedJob)
  }
  // The owner's command job on PowerShift, which a coding agent made: /jobs/morning-pr-summary.
  if (key === 'GET /api/jobs/morning-pr-summary') return reply(200, { ...printTimeDetail, name: 'morning-pr-summary', displayName: 'Morning PR summary', command: 'python samples/chat/pr-summary/run.py', agentMade: true, nextRuns: ['2026-12-21T08:00:00Z'], schedule: { cron: '0 8 * * 1-5', timeZone: 'Europe/London', paused: false, concurrency: 'Forbid' } })
  if (key === 'GET /api/jobs/weekly-mailer') return reply(200, { ...wf.installedJob, installed: { workflow: 'w-1', version: 1, events: true }, runs: [eventRun], lastRun: eventRun })
  if (key === 'GET /api/jobs/weekly-mailer/event-address') return reply(200, { address: mailerAddress })
  if (key === 'POST /api/jobs/weekly-mailer/event-address') {
    mailerAddress = mailerAddress?.approved
      ? { ...mailerAddress, oldSecretsUntil: ['2026-12-31T09:00:00Z', ...(mailerAddress.oldSecretsUntil ?? [])] }
      : { ...mailerHook, id: 'h-2', url: 'https://hub.example.com/hooks/events/h-2', createdAt: new Date().toISOString() }
    return reply(200, { ...mailerAddress, secret: 'whsec_Zm9yLXRoZS1tb2NrLW9ubHktbm90LWEtcmVhbC1zZWNyZXQ=', notice: 'Copy the secret now. It is shown once and cannot be shown again.' })
  }
  if (key === 'POST /api/jobs/weekly-mailer/event-address/approve' && mailerAddress) {
    mailerAddress = { ...mailerAddress, approved: true }
    return reply(200, { address: mailerAddress })
  }
  if (key === 'DELETE /api/jobs/weekly-mailer/event-address/old-secrets' && mailerAddress) {
    mailerAddress = { ...mailerAddress, oldSecretsUntil: undefined }
    return reply(204, null)
  }
  if (key === 'DELETE /api/jobs/weekly-mailer/event-address') {
    mailerAddress = null
    return reply(204, null)
  }
  if (key === 'POST /api/jobs') return reply(201, printTimeDetail)
  // ?jobs=none: no workflows, for Home's empty "Today".
  if (key === 'GET /api/jobs') return reply(200, { items: aiParams.get('jobs') === 'none' ? [] : [weeklyView, printTimeDetail, ...Object.values(grantJobs), ...todayJobs()] })
  const grantJob = url.pathname.match(/^\/api\/jobs\/([^/]+)(\/connectors)?$/)
  if (grantJob && grantJobs[grantJob[1]]) {
    if (req.method === 'GET' && !grantJob[2]) return reply(200, grantJobs[grantJob[1]])
    if (req.method === 'DELETE' && grantJob[2]) {
      grantJobs[grantJob[1]] = { ...grantJobs[grantJob[1]], connectors: undefined }
      return reply(204, null)
    }
  }
  if (key === 'GET /api/jobs/weekly-report') return reply(200, weekly)
  if (key === 'PUT /api/jobs/weekly-report/env') {
    weekly.env = (await req.json()).env
    return reply(200, weekly)
  }
  if (key === 'PUT /api/jobs/weekly-report/size') {
    const body = await req.json()
    Object.assign(weekly, { size: body.size ?? '', resources: body.resources })
    return reply(200, weekly)
  }
  // The Morning PR summary: its run as the chat shows a reply (/jobs/morning-pr-summary/runs/r-7), and ?run=going for one still going.
  if (key === `GET /api/jobs/${morning.MORNING_JOB}`) return reply(200, morning.morningJob)
  if (key === `GET /api/jobs/${morning.MORNING_JOB}/runs/${morning.MORNING_RUN}/activity`) return reply(200, aiParams.get('run') === 'going' ? morning.morningGoing : morning.morningActivity)
  if (key === `GET /api/jobs/${morning.MORNING_JOB}/runs/${morning.MORNING_RUN}/agent`) return reply(200, { messages: [] })
  if (key === `GET /api/jobs/${morning.MORNING_JOB}/runs/${morning.MORNING_RUN}/log`) return new Response(aiParams.get('run') === 'going' ? 'review requests: 39\n' : morning.MORNING_LOG, { headers: { 'Content-Type': 'text/plain', 'X-Log-Source': aiParams.get('run') === 'going' ? 'live' : 'saved' } })
  if (key === 'GET /api/jobs/print-the-time') return reply(200, printTimeDetail)
  if (key === 'POST /api/jobs/print-the-time/run') return reply(201, { ...weeklyDetail.runs[1], id: 'run-1', outcome: 'Running' })
  if (key === 'POST /api/jobs/weekly-report/run') return reply(201, { ...weeklyDetail.runs[1], id: 'run-4', outcome: 'Running' })
  if (key === 'GET /api/jobs/weekly-report/runs/run-3/log') {
    return new Response(papermillLog, { headers: { 'Content-Type': 'text/plain', 'X-Log-Source': 'live' } })
  }
  // run-2 finished long ago and its pod is gone: the log saved in its run folder.
  if (key === 'GET /api/jobs/weekly-report/runs/run-2/log') {
    return new Response(papermillDone, { headers: { 'Content-Type': 'text/plain', 'X-Log-Source': 'saved' } })
  }
  if (key === 'POST /api/schedule/preview') {
    const b = await req.json()
    if (!/^\S+( \S+){4}$/.test(b.cron.trim())) {
      return reply(422, { title: 'Unprocessable Entity', errors: [{ location: 'body.cron', message: 'A schedule has five fields: minute hour day month weekday.' }] })
    }
    // A run in the small hours away from UTC meets the clock changes (the real check is the server's).
    const [mi, h] = b.cron.trim().split(/\s+/)
    const dst = b.timeZone !== 'UTC' && /^\d+$/.test(mi) && /^[12]$/.test(h)
    const time = `${h.padStart(2, '0')}:${mi.padStart(2, '0')}`
    const warnings = dst
      ? [
          { code: 'DSTSkipped', date: '2027-03-28', time, until: time, runs: 1, text: `Daylight saving on Sun 28 Mar 2027 skips the ${time} run.` },
          { code: 'DSTRepeated', date: '2027-10-31', time, until: time, runs: 1, text: `Daylight saving on Sun 31 Oct 2027 repeats the ${time} run.` },
        ]
      : []
    return reply(200, { next: ['2026-11-02T05:00:00Z', '2026-11-09T05:00:00Z', '2026-11-16T05:00:00Z'], warnings })
  }
  return reply(500, { title: `mock has no answer for ${key}` })
}

await import('../src/main')
