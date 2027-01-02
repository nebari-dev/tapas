import { CircleAlert, CircleCheck, EyeOff, FolderOpen, KeyRound, ListChecks, Lock, Power, RotateCw, Send, Trash2, Undo2, User, type LucideIcon } from 'lucide-react'
import type { ReactNode } from 'react'
import { Link } from 'react-router'
import type { Plan } from '../../api'
import { actionName } from '../../lib/actionName'
import { ago } from '../../lib/ago'
import { visibleText } from '../../lib/visibleText'
import { brand, shortName } from '../../lib/brand'
import { YOUR_FEEDBACK } from '../gaps/BackLink'
import { CreateAppFiles, planFiles } from './CreateAppFiles'
import { AppConnectorsPlan, connectorLabel, JobConnectorsPlan } from './JobConnectorsPlan'
import { fieldsOf, type Field } from './values'

/** How a consequence weighs on the person: safe or reversible, interrupts an app, cannot be undone. */
export type Tone = 'ok' | 'warn' | 'err'

/** One consequence: a chip of a few words, and the sentence the single-request page adds under it. */
export interface Consequence {
  tone: Tone
  icon: LucideIcon
  text: string
  detail: string
}

/** A request in words, all built from the plan's own data. */
export interface Request {
  /** The yes or no question, such as "Restart Report builder?". */
  question: ReactNode
  /** The same question, plain text, for accessible names. */
  questionText: string
  /** The question on the app's own page, where the app is "this app". */
  banner: ReactNode
  bannerText: string
  /** One line on what happens. */
  say: ReactNode
  chips: Consequence[]
  /** The main button names the action; danger for one that cannot be undone. */
  primary: string
  danger: boolean
  /** Asked before a change that cannot be undone. */
  confirm?: { title: string; body: string; yes: string; no: string }
  /** What happened: in the card, with the app linked; and in the toast, as plain words. */
  applied: ReactNode
  toast: string
  /** "give access", for "Couldn't give access: ...". */
  verb: string
  /** Said after the reason a request failed; "Nothing changed." when absent. Empty when the reason says it all (a connector may have acted). */
  afterFailure?: string
  /** "You gave access.", for a request decided earlier. */
  past: string
  /** The rows under Details. */
  details: { label: string; value: ReactNode }[]
  /** What a connector call or a report sends, shown on the card itself: short values beside their names, long text formatted. The raw values are under Details. */
  values?: Field[]
  /** The connector a call goes to, by its short name, for its logo. */
  connector?: string
  /** More of what is asked, shown on the card itself: a job with the connector calls it may make. */
  body?: ReactNode
}

/** The agent that asked, as the person knows it. */
export interface Agent {
  name: string
  /** The template kind whose logo to show; empty for a generic agent icon. */
  kind: string
  /** "in Sales agent", "with your API token laptop"; empty for the person's own session. */
  where: string
  /** "made by Bob Ruiz", for an app that is not the person's own. */
  made?: string
}

// Agents whose names and logos Tapas knows, by template kind and by the name
// they give themselves over MCP.
const AGENTS: Record<string, string> = { pi: 'Pi', 'claude-code': 'Claude Code' }

const SOURCES: Record<string, string> = { rules: 'Failure check', 'ai-diagnosis': 'AI explanation', palette: 'Search', editor: 'Someone who can edit' }

const key = (s: string) => s.trim().toLowerCase().replace(/\s+/g, '-')

/** The person who asked, by name; an older request kept no name, and an id means nothing to anyone. */
export function askerName(by: NonNullable<Plan['requestedBy']>): string {
  return by.personName || 'someone who can edit the app'
}

/** An app that asks as the person uses it, never an agent: its name, and whose it is when not theirs. */
function askingApp(by: NonNullable<Plan['requestedBy']>): Agent {
  const app = visibleText(by.appName || by.app || '')
  if (!by.appOwner) return { name: `Your app ${app}`, kind: '', where: `asked by your app ${app}` }
  const made = `made by ${visibleText(by.appOwnerName || by.appOwner)}`
  return { name: `The app ${app}`, kind: '', where: `asked by the app ${app}, ${made}`, made }
}

/** Who asked for plan: the agent's name and logo, and where it asked from. */
export function agentOf(plan: Plan): Agent {
  const by = plan.requestedBy ?? {}
  if (plan.source === 'app') return askingApp(by)
  const self = plan.source.startsWith('mcp:') ? plan.source.slice(4) : ''
  const kind = by.appKind || (AGENTS[key(self)] ? key(self) : '')
  // The chat app's agent goes by the install's name, as the sidebar shows it.
  const name = kind === 'chat' ? shortName(brand().name) : (AGENTS[kind] ?? (self || SOURCES[plan.source] || 'An agent'))
  let where = ''
  if (by.person) where = `asked by ${askerName(by)}`
  else if (by.app) where = `in ${by.appName || by.app}`
  else if (by.token) where = `with your API token ${by.token}`
  else if (by.job) where = 'from one of your jobs'
  return { name, kind, where }
}

/** "in Sales agent, 2 minutes ago". */
export function askedLine(plan: Plan, now = Date.now()): string {
  return [agentOf(plan).where, ago(plan.createdAt, now)].filter(Boolean).join(', ')
}

/** "Asked in Sales agent", "Asked by Bob Ruiz": what (askedLine, or an Agent's where) as a sentence of its own. */
export const askedSentence = (what: string): string => (what.startsWith('asked ') ? cap(what) : `Asked ${what}`)

/** The credential the gateway saw, in words, for Details. */
function credential(plan: Plan): string {
  const by = plan.requestedBy ?? {}
  if (plan.source === 'app') {
    const a = askingApp(by)
    return a.made ? `${a.name}, ${a.made} (${visibleText(by.appOwner ?? '')}), while you used it` : `${a.name}, while you used it`
  }
  if (by.app) return `The token of your app ${by.appName || by.app}`
  if (by.token) return `Your API token ${by.token}`
  if (by.job) return 'The token of one of your jobs'
  return 'You, signed in here'
}

const cap = (s: string) => s.charAt(0).toUpperCase() + s.slice(1)

/** "a", "a and b", "a, b and c". */
const andList = (xs: string[]) => (xs.length < 2 ? (xs[0] ?? '') : `${xs.slice(0, -1).join(', ')} and ${xs[xs.length - 1]}`)

const restarts = (app: string): Consequence => ({ tone: 'warn', icon: RotateCw, text: `${app} restarts`, detail: 'It is offline for a moment while the change is made.' })
const kept: Consequence = { tone: 'ok', icon: CircleCheck, text: 'Files and settings kept', detail: 'Nothing in its home folder or settings changes.' }

/** The app a request acts on, by name, linked to its page so it reads as an app and is one click away. */
function AppRef({ name, to }: { name: string; to: string }) {
  return (
    <Link className="app-ref" to={`/apps/${encodeURIComponent(to)}`}>
      {name}
    </Link>
  )
}

/** plan as a question the person answers, with what each answer does. */
export function describe(plan: Plan): Request {
  const p = plan.planned
  const app = p.targetName || p.target
  const ref = <AppRef name={app} to={p.target} />
  const agent = agentOf(plan).name
  const secret = p.params?.secret ?? ''
  const env = p.params?.env || secret
  const base = { danger: false, details: [] as Request['details'] }
  const appRow = { label: 'App', value: app }
  const tail: Request['details'] = [
    { label: 'Asked with', value: credential(plan) },
    ...(plan.source.startsWith('mcp:') ? [{ label: 'Agent calls itself', value: plan.source.slice(4) }] : []),
    { label: 'Request', value: <code>{plan.id}</code> },
  ]
  const r = ((): Omit<Request, 'details'> & { details: Request['details'] } => {
    switch (p.action) {
      case 'attach-secret':
        return {
          ...base,
          question: <>Let the {ref} app use your secret <code>{secret}</code>?</>,
          questionText: `Let the ${app} app use your secret ${secret}?`,
          banner: <>{agent} asks: let this app use your secret <code>{secret}</code>?</>,
          bannerText: `${agent} asks: let this app use your secret ${secret}?`,
          say: <>The {ref} app will be redeployed with this secret. {agent} will not see it.</>,
          chips: [
            { ...restarts(app), detail: 'It is offline for a moment while the secret is added.' },
            { tone: 'ok', icon: EyeOff, text: `Hidden from ${agent}`, detail: `Only ${app} can read the secret. ${agent} never sees it.` },
            { tone: 'ok', icon: Undo2, text: 'You can remove it later', detail: `From ${app}'s settings, at any time.` },
          ],
          primary: 'Give access',
          applied: <>Access given. The {ref} app is restarting with the secret.</>,
          toast: `Access given. The ${app} app is restarting with the secret.`,
          verb: 'give access',
          past: 'You gave access.',
          details: [{ label: 'Secret', value: <code>{secret}</code> }, { label: 'Name inside the app', value: <code>{env}</code> }, appRow],
        }
      case 'detach-secret': {
        const from = p.changes?.[0]?.from.replace(/^secret /, '') || env
        return {
          ...base,
          question: <>Take your secret <code>{from}</code> away from the {ref} app?</>,
          questionText: `Take your secret ${from} away from the ${app} app?`,
          banner: <>{agent} asks: take your secret <code>{from}</code> away from this app?</>,
          bannerText: `${agent} asks: take your secret ${from} away from this app?`,
          say: <>The {ref} app will be redeployed without this secret. The secret itself is kept.</>,
          chips: [
            { ...restarts(app), detail: 'It is offline for a moment while the secret is removed.' },
            { tone: 'ok', icon: CircleCheck, text: 'Your secret is kept', detail: 'Only this app loses it. Your other apps keep theirs.' },
          ],
          primary: 'Remove access',
          applied: <>Access removed. The {ref} app is restarting without the secret.</>,
          toast: `Access removed. The ${app} app is restarting without the secret.`,
          verb: 'remove access',
          past: 'You removed access.',
          details: [{ label: 'Secret', value: <code>{from}</code> }, { label: 'Name inside the app', value: <code>{env}</code> }, appRow],
        }
      }
      case 'restart':
        return {
          ...base,
          question: <>Restart the {ref} app?</>,
          questionText: `Restart the ${app} app?`,
          banner: `${agent} asks: restart this app?`,
          bannerText: `${agent} asks: restart this app?`,
          say: <>The {ref} app will stop and start again. Anyone using it will need to reload the page.</>,
          chips: [{ tone: 'warn', icon: Power, text: 'Offline for a moment', detail: 'Anyone using it will need to reload the page.' }, kept],
          primary: 'Restart',
          applied: <>Restarted. The {ref} app is starting again.</>,
          toast: `${app} is restarting.`,
          verb: `restart ${app}`,
          past: `You restarted ${app}.`,
          details: [appRow],
        }
      case 'stop':
        return {
          ...base,
          question: <>Stop the {ref} app?</>,
          questionText: `Stop the ${app} app?`,
          banner: `${agent} asks: stop this app?`,
          bannerText: `${agent} asks: stop this app?`,
          say: <>The {ref} app will stop. Its link does not work until it is started again.</>,
          chips: [
            { tone: 'warn', icon: Power, text: `${app} goes offline`, detail: 'Its link does not work while it is stopped.' },
            kept,
            { tone: 'ok', icon: Undo2, text: 'You can start it again', detail: `From ${app}'s page, at any time.` },
          ],
          primary: 'Stop',
          applied: <>Stopped. The {ref} app is shutting down.</>,
          toast: `${app} is stopping.`,
          verb: `stop ${app}`,
          past: `You stopped ${app}.`,
          details: [appRow],
        }
      case 'start':
        return {
          ...base,
          question: <>Start the {ref} app?</>,
          questionText: `Start the ${app} app?`,
          banner: `${agent} asks: start this app?`,
          bannerText: `${agent} asks: start this app?`,
          say: <>The {ref} app will start. Its link works again once it is running.</>,
          chips: [kept, { tone: 'ok', icon: Undo2, text: 'You can stop it again', detail: `From ${app}'s page, at any time.` }],
          primary: 'Start',
          applied: <>Started. The {ref} app is starting.</>,
          toast: `${app} is starting.`,
          verb: `start ${app}`,
          past: `You started ${app}.`,
          details: [appRow],
        }
      case 'resize': {
        const size = p.changes?.[0]?.to ?? ''
        return {
          ...base,
          question: <>Make the {ref} app {cap(size)}?</>,
          questionText: `Make the ${app} app ${cap(size)}?`,
          banner: `${agent} asks: make this app ${cap(size)}?`,
          bannerText: `${agent} asks: make this app ${cap(size)}?`,
          say: <>The {ref} app will restart at the new size. Anyone using it will need to reload the page.</>,
          chips: [restarts(app), kept, { tone: 'ok', icon: Undo2, text: 'You can change it back', detail: `From ${app}'s page, at any time.` }],
          primary: 'Resize',
          applied: <>Resized. The {ref} app is restarting at the new size.</>,
          toast: `${app} is restarting at the new size.`,
          verb: `resize ${app}`,
          past: `You resized ${app}.`,
          details: [appRow, { label: 'Size', value: `${p.changes?.[0]?.from || 'default'} to ${size}` }],
        }
      }
      case 'connector-call': {
        // target is "<slug>__<tool>"; the tool is everything after the first separator.
        const slug = p.target.slice(0, p.target.indexOf('__'))
        const tool = p.target.slice(p.target.indexOf('__') + 2)
        const service = p.targetName || slug
        // The tool in words: create_issue in GitHub is "Create issue".
        const act = actionName(tool, slug)
        // A shared account is not the reader's: the question names it, wherever it is asked.
        const shared = p.account ? `the shared account ${visibleText(p.account)}` : ''
        const ask = `${act} in ${service}${shared && ` with ${shared}`}?`
        return {
          ...base,
          danger: p.destructive,
          question: ask,
          questionText: ask,
          banner: `${agent} asks: ${ask.charAt(0).toLowerCase()}${ask.slice(1)}`,
          bannerText: `${agent} asks: ${ask.charAt(0).toLowerCase()}${ask.slice(1)}`,
          say: `${agent} asks to do this once in ${service}, with exactly these values.`,
          chips: [
            { tone: 'warn', icon: Send, text: `Acts in ${service}`, detail: `${service} sees it as done by ${shared || 'the account connected to it'}.` },
            ...(p.destructive ? [{ tone: 'err' as const, icon: CircleAlert, text: "Can't be undone", detail: `${service} says this tool's changes cannot be reversed.` }] : []),
          ],
          primary: act,
          confirm: p.destructive ? { title: ask, body: `${service} says this cannot be undone.`, yes: act, no: 'Cancel' } : undefined,
          applied: `Done. ${service} took the call.`,
          toast: `Done. ${service} took the call.`,
          verb: `${act.charAt(0).toLowerCase()}${act.slice(1)} in ${service}`,
          // The service may have acted before a call failed: the server's reason says whether to check it first.
          afterFailure: '',
          past: 'You approved it.',
          values: fieldsOf(p.changes),
          connector: slug,
          details: [{ label: 'Connector', value: service }, ...(shared ? [{ label: 'Shared account', value: visibleText(p.account ?? '') }] : []), { label: 'Tool', value: <code>{tool}</code> }],
        }
      }
      case 'job-connectors': {
        const j = p.job
        // Without the job there is nothing to show: the server's own summary.
        if (!j) break
        const services = andList([...new Set((j.calls ?? []).map((c) => connectorLabel(c) || c.connector))]) || 'connectors'
        const shared = (j.calls ?? []).some((c) => c.account) ? ', or by the shared account named with it' : ''
        const to = `/jobs/${encodeURIComponent(p.target)}`
        // A job the plan creates has no page yet.
        const job = j.creates ? <b>{app}</b> : <Link className="app-ref" to={to}>{app}</Link>
        const ask = j.creates ? `Create the job ${app} and let it call ${services}?` : `Let the job ${app} call ${services}?`
        const done = j.creates ? 'Created.' : 'Done.'
        return {
          ...base,
          question: j.creates ? <>Create the job {job} and let it call {services}?</> : <>Let the job {job} call {services}?</>,
          questionText: ask,
          banner: `${agent} asks: ${ask.charAt(0).toLowerCase()}${ask.slice(1)}`,
          bannerText: `${agent} asks: ${ask.charAt(0).toLowerCase()}${ask.slice(1)}`,
          say: 'Its runs make the calls below without asking again. Any other call is refused.',
          chips: [
            { tone: 'warn', icon: User, text: 'Runs as you', detail: `${services} sees each call as made by the account you connected${shared}.` },
            { tone: 'ok', icon: ListChecks, text: 'Only the calls listed', detail: 'A call that is not listed, or that a rule denies, is refused and fails the run.' },
            { tone: 'ok', icon: Undo2, text: 'You can remove access later', detail: "From the job's page, at any time." },
          ],
          primary: j.creates ? 'Create job' : 'Allow calls',
          applied: <>{done} The job <Link className="app-ref" to={to}>{app}</Link> may make these calls.</>,
          toast: `${done} The job ${app} may make these calls.`,
          verb: j.creates ? `create ${app}` : `let ${app} make these calls`,
          past: j.creates ? `You created ${app}.` : 'You allowed the calls.',
          body: <JobConnectorsPlan job={j} words={p.params?.words} />,
          details: [{ label: 'Job', value: app }, { label: 'Template', value: j.template }, { label: 'Runs as', value: <code>{j.runsAs}</code> }],
        }
      }
      case 'app-connectors': {
        const a = p.app
        if (!a) break
        const services = andList([...new Set((a.calls ?? []).map((c) => c.connectorName || c.connector))]) || 'connectors'
        const ask = `let the app ${app} call ${services} as the people using it?`
        return {
          ...base,
          question: (
            <>
              Let the app <AppRef name={app} to={p.target} /> call {services} as the people using it?
            </>
          ),
          questionText: cap(ask),
          banner: `${agent} asks: ${ask}`,
          bannerText: `${agent} asks: ${ask}`,
          say: 'Each person who opens the app is asked first. Their calls use their own account, never yours.',
          chips: [
            { tone: 'ok', icon: User, text: 'Runs as each person', detail: `${services} sees each call as made by the person using the app, with the account they connected.` },
            { tone: 'ok', icon: ListChecks, text: 'Only the calls listed', detail: 'A call that is not listed, or that a rule denies, is refused.' },
            { tone: 'ok', icon: Undo2, text: 'Ends when the app changes', detail: 'A change to what the app runs, its owner or a listed tool needs a new approval.' },
          ],
          primary: 'Allow calls',
          applied: (
            <>
              Done. <AppRef name={app} to={p.target} /> may ask people for these calls.
            </>
          ),
          toast: `Done. ${app} may ask people for these calls.`,
          verb: `let ${app} make these calls`,
          past: 'You allowed the calls.',
          body: <AppConnectorsPlan app={a} />,
          details: [{ label: 'App', value: app }],
        }
      }
      case 'import-workflow': {
        const q = p.params ?? {}
        const from = q.url ? `${q.url}${q.path ? ` (${q.path})` : ''}` : (q.oci ?? '')
        // The review page reads the same commit (or digest) the plan pinned, and shows every file.
        const review = new URLSearchParams(q.url ? { git: q.url, ...(q.ref ? { ref: q.ref } : {}), ...(q.path ? { path: q.path } : {}), ...(q.task ? { task: q.task } : {}) } : { oci: q.oci ?? '' })
        const ask = `Import the workflow ${app} from ${from}?`
        return {
          ...base,
          question: (
            <>
              Import the workflow <b>{app}</b> from <code>{from}</code>?
            </>
          ),
          questionText: ask,
          banner: `${agent} asks: ${ask.charAt(0).toLowerCase()}${ask.slice(1)}`,
          bannerText: `${agent} asks: ${ask.charAt(0).toLowerCase()}${ask.slice(1)}`,
          say: (
            <>
              It is added to Shared workflows, pinned to the {q.url ? 'commit' : 'digest'} below, so you and your colleagues can install a copy.{' '}
              <Link to={`/workflows/import?${review}`}>Read every file first</Link>
            </>
          ),
          chips: [
            { tone: 'ok', icon: CircleCheck, text: 'Nothing runs', detail: 'Importing only adds it to Shared workflows.' },
            { tone: 'ok', icon: ListChecks, text: 'Read again on install', detail: 'Whoever installs it reads every file first, and their copy runs as them.' },
            { tone: 'ok', icon: Undo2, text: 'You can withdraw it', detail: 'From Shared workflows, at any time.' },
          ],
          primary: 'Import',
          applied: (
            <>
              Imported. <Link className="app-ref" to="/workflows/shared">{app}</Link> is in Shared workflows.
            </>
          ),
          toast: `Imported ${app}.`,
          verb: `import ${app}`,
          past: `You imported ${app}.`,
          details: (p.changes ?? []).map((c) => ({ label: cap(c.field), value: c.field === 'commit' || c.field === 'digest' ? <code>{c.to}</code> : c.to })),
        }
      }
      case 'create-app': {
        const to = (field: string) => p.changes?.find((c) => c.field === field)?.to ?? ''
        const tpl = to('template') || (p.params?.template ?? '')
        const ask = `Create the app ${app} from ${tpl}?`
        // Hidden characters show as escapes, as the file list writes them.
        const shown = (field: string, label: string, code: boolean) => {
          const v = visibleText(to(field))
          return v ? [{ label, value: code ? <code>{v}</code> : v }] : []
        }
        // The files Tapas pinned, written to a new folder before the app is made.
        const files = planFiles(p.params)
        const folder = p.params?.folder ?? ''
        return {
          ...base,
          question: (
            <>
              Create the app <b>{app}</b> from {tpl}?
            </>
          ),
          questionText: ask,
          banner: `${agent} asks: ${ask.charAt(0).toLowerCase()}${ask.slice(1)}`,
          bannerText: `${agent} asks: ${ask.charAt(0).toLowerCase()}${ask.slice(1)}`,
          say: 'It is made as yours, as New app would make it, with what is listed below.',
          chips: [
            { tone: 'warn', icon: Power, text: 'Starts at once', detail: 'It starts as soon as it is made and counts toward your apps.' },
            ...(files.length > 0
              ? [{ tone: 'ok' as const, icon: FolderOpen, text: `Writes ${files.length === 1 ? '1 file' : `${files.length} files`}`, detail: `Into ${folder}, a new folder of your home. Nothing there is replaced.` }]
              : []),
            // Tapas names what the app gets that acts as the person (an API token, their Nebi token, a model key).
            ...(to('credentials') ? [{ tone: 'warn' as const, icon: KeyRound, text: 'Acts as you', detail: `${to('credentials')}.` }] : []),
            // Tapas pins the coding agent that proposed it: the app gets no more than that agent does.
            ...(p.params?.agent
              ? [{ tone: 'ok' as const, icon: Lock, text: `Within ${agent}'s limits`, detail: `It gets no SSH keys, and opens only what ${agent} can open, until you change what it runs.` }]
              : []),
            { tone: 'ok', icon: Undo2, text: 'You can delete it later', detail: "From the app's page, at any time." },
          ],
          primary: 'Create app',
          applied: <>Created. The {ref} app is starting.</>,
          toast: `Created ${app}. It is starting.`,
          verb: `create ${app}`,
          past: `You created ${app}.`,
          details: [
            appRow,
            { label: 'Template', value: tpl },
            ...shown('folder', 'Folder', true),
            ...shown('file', 'File', true),
            ...shown('command', 'Command', true),
            ...shown('size', 'Size', false),
            ...shown('credentials', 'Gets', false),
          ],
          body: files.length > 0 ? <CreateAppFiles plan={plan.id} folder={folder} files={files} /> : undefined,
        }
      }
      case 'report-gap': {
        const what = p.params?.kind === 'feature' ? 'feature request' : 'bug report'
        const ask = `Send this ${what} to the team?`
        return {
          ...base,
          question: ask,
          questionText: ask,
          banner: `${agent} asks: send this ${what} to the team?`,
          bannerText: `${agent} asks: send this ${what} to the team?`,
          say: 'The team that works on reports reads this, any chat attached to it, and your name and email.',
          chips: [],
          primary: 'Send report',
          applied: (
            <>
              Sent to the team. Follow it in <Link to={YOUR_FEEDBACK}>Your feedback</Link>.
            </>
          ),
          toast: 'Sent to the team.',
          verb: 'send the report',
          afterFailure: 'It was not sent.',
          past: 'You sent it.',
          // One at a time, in the report's order. Two chats have one name.
          values: (p.changes ?? []).flatMap((c, i) => fieldsOf([c]).map((f) => ({ ...f, key: `${c.field} ${i}` }))),
        }
      }
      case 'delete':
        return {
          ...base,
          danger: true,
          question: <>Delete the {ref} app?</>,
          questionText: `Delete the ${app} app?`,
          banner: `${agent} asks: delete this app?`,
          bannerText: `${agent} asks: delete this app?`,
          say: <>The {ref} app and its link will be removed. Files in its home folder stay.</>,
          chips: [
            { tone: 'err', icon: Trash2, text: 'App and link removed', detail: 'Anyone with the link loses it.' },
            { tone: 'ok', icon: FolderOpen, text: 'Home folder kept', detail: 'Files in its home folder stay where they are.' },
            { tone: 'err', icon: CircleAlert, text: "Can't be undone", detail: 'A deleted app cannot be brought back.' },
          ],
          primary: `Delete ${app}`,
          confirm: {
            title: `Delete ${app} for good?`,
            body: 'The app and its link are removed. Files in its home folder are kept. This cannot be undone.',
            yes: `Delete ${app}`,
            no: `Keep ${app}`,
          },
          applied: 'Deleted. Files in its home folder are kept.',
          toast: `Deleted ${app}. Its home folder is kept.`,
          verb: `delete ${app}`,
          past: `You deleted ${app}.`,
          details: [appRow],
        }
    }
    // An action this page has no words for: the server's own summary.
    return {
      ...base,
      danger: p.destructive,
      question: p.summary,
      questionText: p.summary,
      banner: `${agent} asks: ${p.summary}`,
      bannerText: `${agent} asks: ${p.summary}`,
      say: '',
      chips: p.destructive ? [{ tone: 'err', icon: CircleAlert, text: "Can't be undone", detail: 'This change cannot be reversed.' }] : [],
      primary: 'Approve',
      confirm: p.destructive ? { title: `${p.summary}?`, body: 'This cannot be undone.', yes: 'Approve', no: 'Cancel' } : undefined,
      applied: 'Done.',
      toast: 'Done.',
      verb: 'make the change',
      past: 'You approved it.',
      details: [appRow],
    }
  })()
  return { ...r, details: [...r.details, ...tail] }
}

/** What became of a decided plan, as the card shows it: the app linked when the change was just made. */
export function outcome(plan: Plan, r: Request, earlier = false): ReactNode {
  return !earlier && (plan.state === 'applied' || plan.state === 'applying') ? r.applied : outcomeText(plan, r, earlier)
}

/** What became of a decided plan, in plain words, for a toast or an error: the result of deciding it now, or of an earlier decision. */
export function outcomeText(plan: Plan, r: Request, earlier = false): string {
  switch (plan.state) {
    case 'applied':
    case 'applying':
      if (plan.planned.atOnce) return 'Done at once: this change did not need your approval.'
      return earlier ? `Already decided. ${r.past}` : r.toast
    case 'rejected':
      return earlier ? 'Already decided. You declined it. Nothing changed.' : 'Declined. Nothing changed.'
    case 'failed':
      return failed(r, plan.error || 'it did not work')
  }
  return ''
}

/** "Couldn't give access: {reason}. Nothing changed." */
export function failed(r: Request, reason: string): string {
  const after = r.afterFailure ?? 'Nothing changed.'
  return `Couldn't ${r.verb}: ${reason.replace(/\.$/, '')}.${after ? ` ${after}` : ''}`
}
