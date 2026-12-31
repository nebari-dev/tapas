// What each of Home's blocks draws. The block's type says which, and its
// settings how (blockTypes.ts). Every block is the web UI's own and is drawn
// here, in the page; only the app block shows something from elsewhere, an
// app in a frame.
import { ArrowUpRight, ExternalLink, File, Folder, FolderOpen, MessageSquare, Play, Plus, RotateCw, ShieldCheck, Terminal, Workflow, type LucideIcon } from 'lucide-react'
import { type CSSProperties, type FormEvent, type ReactNode, useEffect, useState } from 'react'
import { Link, useNavigate } from 'react-router'
import { useQuery } from '@tanstack/react-query'
import { getStorage, type Plan, type SharedApp, type Workspace } from '../../api'
import { Button } from '../../components/Button'
import { KindLogo } from '../../components/KindLogo'
import { StatusIcon } from '../../components/Pill'
import { fileViewUrl, formatSize, isHtmlPage, openFileUrl, rawFileUrl } from '../../lib/files'
import { problemText } from '../../lib/http'
import { useHomeFolder, useShared, useStartStop, useWorkspaces } from '../../lib/queries'
import { askedLine } from '../approvals/copy'
import { Actions, Result, useDecision } from '../approvals/parts'
import { useInbox } from '../approvals/useInbox'
import { usePicture } from '../apps/CardThumb'
import { heldStep, openLink, pillStatus, stopNote } from '../apps/status'
import { useChatConversations, useChatStatus, useNewAppPath } from '../chat/queries'
import { chatWithPrompt } from '../chat/shell'
import { fileKind } from '../files/fileKind'
import { isRunning, useJobs } from '../jobs/queries'
import { jobSchedule } from '../jobs/WorkflowCard'
import { blockType, settingsOf, type Settings } from './blockTypes'
import { Hero, type HeroGraphic } from './Hero'
import type { HomeBlock } from './layout'
import { recentApps, usedLabel } from './recent'
import { Today, type TodayContent, type TodayLayout } from './Today'
import { Updates } from './Updates'
import { brand, shortName } from '../../lib/brand'

/** What a block is drawn with besides its settings. */
export interface BlockContext {
  now: Date
  /** Whether an app block may show its app in a frame (HomeView.embedApps). */
  embed: boolean
  /** Whether Home is being arranged: blocks draw, but nothing in them is live. */
  editing: boolean
}

/** The app's picture when it has one that loads, framed like a screen; else its kind's logo. */
function AppPicture({ app }: { app: Pick<Workspace, 'thumbnail' | 'kind'> }) {
  const [url, fail] = usePicture(app.thumbnail)
  return (
    <div className={url ? 'home-tile-pic shot' : 'home-tile-pic'} aria-hidden="true">
      {url ? <img className="home-tile-shot" src={url} alt="" loading="lazy" decoding="async" onError={fail} /> : <KindLogo kind={app.kind} big />}
    </div>
  )
}

/**
 * One recent app. A running app opens in a new tab. Any other app goes to its
 * page, where its state is explained and a stopped app can be started: a
 * click never starts one, since that takes a machine, and a refused start
 * shows its reason there. The tile shows the app's state, as its card on
 * Apps does, and why the platform stopped it.
 */
function RecentApp({ app }: { app: Workspace }) {
  const page = `/apps/${encodeURIComponent(app.name)}`
  const name = app.displayName || app.name
  const stopped = stopNote(app) ?? heldStep(app)?.title
  const body: ReactNode = (
    <>
      <AppPicture app={app} />
      <span className="home-tile-body">
        <span className="home-tile-head">
          <span className="home-tile-name">{name}</span>
          <StatusIcon status={pillStatus(app.phase)} />
        </span>
        <span className="home-tile-meta">{usedLabel(app.lastActiveAt)}</span>
        {stopped && <span className="home-tile-note">{stopped}</span>}
      </span>
    </>
  )
  const open = openLink(app)
  if (open) {
    return (
      <a className="home-tile" href={open} target="_blank" rel="noopener" aria-label={`Open ${name} in a new tab`}>
        {body}
      </a>
    )
  }
  return (
    <Link className="home-tile" to={page} aria-label={app.phase === 'Stopped' ? `${name}, stopped` : undefined}>
      {body}
    </Link>
  )
}

/** An app someone shared, as a tile: it opens in a new tab, and says whose it is. */
function SharedTile({ app }: { app: SharedApp }) {
  const name = app.displayName || app.name
  const body = (
    <>
      <AppPicture app={app} />
      <span className="home-tile-body">
        <span className="home-tile-head">
          <span className="home-tile-name">{name}</span>
          <StatusIcon status={pillStatus(app.phase)} />
        </span>
        <span className="home-tile-meta">Shared by {app.owner.displayName || app.owner.id}</span>
      </span>
    </>
  )
  return app.phase === 'Running' && app.url ? (
    <a className="home-tile" href={app.url} target="_blank" rel="noopener" aria-label={`Open ${name} in a new tab`}>
      {body}
    </a>
  ) : (
    <Link className="home-tile" to="/apps">
      {body}
    </Link>
  )
}

function RecentApps({ title, showTitle, show, shared, pinned, perRow, rows }: { title: string; showTitle: boolean; show: string; shared: boolean; pinned: string; perRow: number; rows: number }) {
  const apps = useWorkspaces().data
  const others = useShared().data?.items
  const newApp = useNewAppPath()
  const cols = { '--recent-cols': perRow } as CSSProperties
  let body: ReactNode
  if (!apps) body = <div className="home-recent-grid" aria-busy="true" style={cols} />
  else {
    const count = perRow * rows
    const pins = pinned.split(',').filter(Boolean)
    // The pinned apps first, as the person ticked them, then the rest by use.
    const first = apps.filter((a) => pins.includes(a.name))
    const rest = recentApps((show === 'running' ? apps.filter((a) => a.phase === 'Running') : apps).filter((a) => !pins.includes(a.name)), count)
    const recent = [...first, ...rest].slice(0, count)
    const theirs = shared ? (others ?? []).filter((a) => show !== 'running' || a.phase === 'Running').slice(0, count - recent.length) : []
    body =
      recent.length + theirs.length === 0 ? (
        <p className="home-empty">
          {show === 'running' && apps.length > 0 ? (
            'No app is running.'
          ) : (
            <>
              No apps yet. <Link to={newApp}>Make your first app</Link>.
            </>
          )}
        </p>
      ) : (
        <ul className="home-recent-grid" style={cols}>
          {recent.map((app) => (
            <li key={app.name}>
              <RecentApp app={app} />
            </li>
          ))}
          {theirs.map((app) => (
            <li key={`${app.owner.id}/${app.name}`}>
              <SharedTile app={app} />
            </li>
          ))}
        </ul>
      )
  }
  return (
    <section className="home-apps home-sec" aria-labelledby="home-recent-h">
      <div className={showTitle ? 'home-sec-head' : 'sr-only'}>
        <h2 id="home-recent-h" className="home-sec-h">
          {title || 'Recent apps'}
        </h2>
        {showTitle && (
          <Link className="home-all" to="/apps">
            View all
          </Link>
        )}
      </div>
      {body}
    </section>
  )
}

/** A block with a title of its own over what it holds. */
function Titled({ title, show = true, action, children, label }: { title: string; show?: boolean; action?: ReactNode; children: ReactNode; label?: string }) {
  return (
    <section className="home-sec home-block-sec" aria-label={label ?? title}>
      {show && (
        <div className="home-sec-head">
          <h2 className="home-sec-h">{title}</h2>
          {action}
        </div>
      )}
      {children}
    </section>
  )
}

/** The app a block names: one of the person's own, or one shared with them. */
function useBlockApp(name: string) {
  const mine = useWorkspaces()
  const shared = useShared()
  const own = mine.data?.find((a) => a.name === name)
  const other = own ? undefined : shared.data?.items?.find((a) => `${a.owner.id}/${a.name}` === name)
  return { own, other, loading: mine.isPending || (!own && shared.isPending) }
}

/** What an app block says in place of the app, with one thing to do about it. */
function AppNotice({ app, children, action }: { app?: Pick<Workspace, 'thumbnail' | 'kind'>; children: ReactNode; action?: ReactNode }) {
  return (
    <div className="home-app-notice">
      {app && <AppPicture app={app} />}
      <p>{children}</p>
      {action}
    </div>
  )
}

/** What a framed app may do: your own, and one someone else shared. Neither may move this page or open a modal dialog. */
const OWN_SANDBOX = 'allow-scripts allow-same-origin allow-forms allow-popups allow-popups-to-escape-sandbox allow-downloads'
const SHARED_SANDBOX = 'allow-scripts allow-same-origin allow-forms'

/** The app's address at one of its pages: path under the app's own address, never another site's. */
function appPage(url: string, path: string): string {
  const to = path.trim().replace(/^\/+/, '')
  if (!to || /^[a-z][a-z0-9+.-]*:/i.test(to)) return url
  return url.replace(/\/?$/, '/') + to
}

/**
 * An app inside Home. The app runs in a frame on its own address, where the
 * gateway serves each app on one (embed): a page of the app then shares no
 * origin with the web UI or with another app, and the frame cannot move this
 * page elsewhere. Where apps share an address the block links to the app
 * instead. An app that is not running says so, and the person's own can be
 * started here; nothing starts by itself.
 */
function AppBlock({ settings, embed, editing }: { settings: Settings; embed: boolean; editing: boolean }) {
  const name = String(settings.app)
  const { own, other, loading } = useBlockApp(name)
  const app = own ?? other
  const act = useStartStop(own?.name ?? '')
  const [loads, setLoads] = useState(0)
  // An app someone else shared runs their code as it loads, so it loads when the person asks, each time Home opens.
  const [shown, setShown] = useState<string>()
  const title = String(settings.title).trim() || app?.displayName || app?.name || 'App'
  const running = app?.phase === 'Running' && !!app.url
  // An app that shows figures and does not update itself is loaded again on the minutes the person set.
  const minutes = Number(settings.refresh) || 0
  const framed = running && embed && !editing && (!other || shown === name)
  useEffect(() => {
    if (!framed || minutes <= 0) return
    const timer = window.setInterval(() => document.visibilityState === 'visible' && setLoads((n) => n + 1), minutes * 60_000)
    return () => window.clearInterval(timer)
  }, [framed, minutes])
  let body: ReactNode
  if (!name) body = <AppNotice>Choose an app in this block's settings.</AppNotice>
  else if (loading) body = <div className="home-app-frame" aria-busy="true" />
  else if (!app) body = <AppNotice>This app is gone, or is no longer shared with you. Choose another in this block's settings.</AppNotice>
  else if (!running) {
    body = (
      <AppNotice
        app={app}
        action={
          own?.phase === 'Stopped' ? (
            <Button size="sm" variant="primary" icon={Play} disabled={act.isPending || editing} onClick={() => act.mutate('start')}>
              Start
            </Button>
          ) : own ? (
            <Link className="btn sm" to={`/apps/${encodeURIComponent(own.name)}`}>
              View app
            </Link>
          ) : undefined
        }
      >
        {app.phase === 'Stopped' ? `${title} is stopped.` : app.phase === 'Failed' ? `${title} did not start.` : `${title} is starting…`}
        {act.isError && <span className="errmsg"> {problemText(act.error)}</span>}
      </AppNotice>
    )
  } else if (!embed) {
    body = (
      <AppNotice
        app={app}
        action={
          <a className="btn sm primary" href={app.url} target="_blank" rel="noopener">
            <ExternalLink size={16} aria-hidden="true" />
            Open
          </a>
        }
      >
        {title} opens in its own tab. Apps show inside Home where each app has an address of its own, which an administrator sets.
      </AppNotice>
    )
  } else if (other && shown !== name && !editing) {
    body = (
      <AppNotice
        app={app}
        action={
          <Button size="sm" variant="primary" icon={Play} onClick={() => setShown(name)}>
            Show app
          </Button>
        }
      >
        {title} is shared with you by {other.owner.displayName || other.owner.id}. It runs here when you show it.
      </AppNotice>
    )
  } else if (editing) body = <AppNotice app={app}>{title} shows here when you are done arranging.</AppNotice>
  else {
    const zoom = (Number(settings.zoom) || 100) / 100
    // A smaller app is drawn larger than its space and scaled into it, so it fills the block.
    const scaled: CSSProperties | undefined = zoom === 1 ? undefined : { width: `${100 / zoom}%`, height: `${100 / zoom}%`, flex: 'none', transform: `scale(${zoom})`, transformOrigin: '0 0' }
    body = (
      <iframe
        key={loads}
        className="home-app-frame"
        style={scaled}
        title={title}
        src={appPage(app.url, String(settings.path))}
        loading="lazy"
        // The app's own origin, with its scripts, forms and downloads, and no way to move this page.
        // No modal dialogs either: an alert from an app would stop Home until it is answered.
        // An app someone else shared gets less: it opens no window, saves no file and writes nothing to the clipboard.
        sandbox={other ? SHARED_SANDBOX : OWN_SANDBOX}
        // The gateway lets the web UI frame an app by this page's origin; the web UI sends no Referer to other origins unless asked.
        referrerPolicy="origin"
        allow={other ? undefined : 'clipboard-write'}
      />
    )
  }
  // Someone else's app could draw anything, a sign-in included, so its bar always shows and says whose it is.
  const bar = settings.showTitle === true || !!other
  return (
    <section className={`home-app${bar ? '' : ' bare'}${Number(settings.zoom) !== 100 ? ' zoomed' : ''}`} aria-label={title}>
      {bar && (
        <header className="home-app-bar">
          {app && <KindLogo kind={app.kind} inline />}
          <h2 className="home-app-name">{title}</h2>
          {other && <span className="home-app-owner">Shared by {other.owner.displayName || other.owner.id}</span>}
          {framed && (
            <button type="button" className="icon-btn sm" aria-label={`Reload ${title}`} title="Reload" onClick={() => setLoads((n) => n + 1)}>
              <RotateCw size={14} aria-hidden="true" />
            </button>
          )}
          {running && (
            <a className="icon-btn sm" href={appPage(app.url, String(settings.path))} target="_blank" rel="noopener" aria-label={`Open ${title} in a new tab`} title="Open in a new tab">
              <ArrowUpRight size={14} aria-hidden="true" />
            </a>
          )}
        </header>
      )}
      {body}
    </section>
  )
}

function WorkflowsBlock({ settings }: { settings: Settings }) {
  const jobs = useJobs().data
  const shown = (jobs ?? [])
    .filter((j) => (settings.show === 'failed' ? !!j.problem : settings.show === 'scheduled' ? !!j.schedule : true))
    // What needs a look first, then what runs now.
    .sort((a, b) => Number(!!b.problem) - Number(!!a.problem) || Number(isRunning(b.lastRun)) - Number(isRunning(a.lastRun)))
    .slice(0, Number(settings.count))
  return (
    <Titled
      title={String(settings.title) || 'Workflows'}
      show={settings.showTitle === true}
      action={
        <Link className="home-all" to="/jobs">
          View all
        </Link>
      }
    >
      {!jobs ? (
        <div className="home-list" aria-busy="true" />
      ) : shown.length === 0 ? (
        <p className="home-empty">{settings.show === 'failed' ? 'No workflow needs a look.' : 'No workflows yet.'}</p>
      ) : (
        <ul className="home-list">
          {shown.map((j) => (
            <li key={j.name}>
              <Link className="home-row" to={`/jobs/${encodeURIComponent(j.name)}`}>
                <span className="home-row-name">{j.displayName || j.name}</span>
                <span className="home-row-meta">{jobSchedule(j)}</span>
                {j.problem ? <span className="today-row-pill">Failed</span> : isRunning(j.lastRun) ? <span className="today-row-status">Running</span> : null}
              </Link>
            </li>
          ))}
        </ul>
      )}
    </Titled>
  )
}

const SHORTCUTS: { key: string; label: string; to: string; icon: LucideIcon; chat?: boolean }[] = [
  { key: 'newApp', label: 'New app', to: '/apps/new', icon: Plus },
  { key: 'newWorkflow', label: 'New workflow', to: '/jobs/new', icon: Workflow },
  { key: 'chat', label: 'New chat', to: '/chat', icon: MessageSquare, chat: true },
  { key: 'files', label: 'Files', to: '/files', icon: FolderOpen },
  { key: 'approvals', label: 'Approvals', to: '/approvals', icon: ShieldCheck },
  { key: 'terminal', label: 'Terminal', to: '/terminal', icon: Terminal },
]

function ShortcutsBlock({ settings }: { settings: Settings }) {
  const chat = useChatStatus().data?.enabled === true
  const newApp = useNewAppPath()
  const shown = SHORTCUTS.filter((s) => settings[s.key] && (!s.chat || chat))
  return (
    <Titled title={String(settings.title) || 'Shortcuts'} show={settings.showTitle === true}>
      {shown.length === 0 ? (
        <p className="home-empty">Turn shortcuts on in this block's settings.</p>
      ) : (
        <ul className="home-shortcuts">
          {shown.map(({ key, label, to, icon: Icon }) => (
            <li key={key}>
              <Link className="home-shortcut" to={key === 'newApp' ? newApp : to}>
                <Icon size={18} aria-hidden="true" />
                {label}
              </Link>
            </li>
          ))}
        </ul>
      )}
    </Titled>
  )
}

/** A box that takes a first message to the chat, where it is sent. */
function AskBlock({ settings }: { settings: Settings }) {
  const chat = useChatStatus().data
  const navigate = useNavigate()
  const [text, setText] = useState('')
  const title = String(settings.title) || 'Ask pi'
  const submit = (e: FormEvent) => {
    e.preventDefault()
    void navigate(text.trim() ? chatWithPrompt(text.trim()) : '/chat')
  }
  return (
    <Titled title={title} show={settings.showTitle === true}>
      {chat && !chat.enabled ? (
        <p className="home-empty">The chat is not turned on here.</p>
      ) : (
        <form className="home-ask" onSubmit={submit}>
          <textarea
            className="input home-ask-box"
            aria-label={title}
            placeholder={String(settings.placeholder)}
            value={text}
            onChange={(e) => setText(e.target.value)}
            onKeyDown={(e) => {
              if (e.key === 'Enter' && !e.shiftKey && !e.nativeEvent.isComposing) submit(e)
            }}
          />
          <Button type="submit" size="sm" variant="primary" icon={MessageSquare}>
            Open in chat
          </Button>
        </form>
      )}
    </Titled>
  )
}

const ADDRESS = /(https?:\/\/[^\s<>"']+[^\s<>"'.,;:!?)\]])/g

/** The person's own lines, as text. An address in them is a link that opens in a new tab. */
function NoteBlock({ settings }: { settings: Settings }) {
  const text = String(settings.text)
  return (
    <Titled title={String(settings.title) || 'Note'} show={settings.showTitle === true}>
      {text.trim() === '' ? (
        <p className="home-empty">Write this note in the block's settings.</p>
      ) : (
        <p className={`home-note ${String(settings.size)}`}>
          {text.split(ADDRESS).map((part, i) =>
            i % 2 === 1 ? (
              <a key={i} href={part} target="_blank" rel="noopener noreferrer">
                {part}
              </a>
            ) : (
              part
            ),
          )}
        </p>
      )}
    </Titled>
  )
}

const viewAll = (to: string) => (
  <Link className="home-all" to={to}>
    View all
  </Link>
)

/** The person's latest conversations with pi. Their chat app lists them, so it must run. */
function ChatsBlock({ settings }: { settings: Settings }) {
  const chat = useChatStatus().data
  const list = useChatConversations(chat?.enabled === true)
  const shown = (list.data ?? []).slice(0, Number(settings.count))
  return (
    <Titled title={String(settings.title) || 'Recent chats'} show={settings.showTitle === true} action={viewAll('/chat')}>
      {chat && !chat.enabled ? (
        <p className="home-empty">The chat is not turned on here.</p>
      ) : list.isError ? (
        <p className="home-empty">Your chats show here once pi is ready.</p>
      ) : !list.data ? (
        <div className="home-list" aria-busy="true" />
      ) : shown.length === 0 ? (
        <p className="home-empty">
          No chats yet. <Link to="/chat">Start one</Link>.
        </p>
      ) : (
        <ul className="home-list">
          {shown.map((c) => (
            <li key={c.id}>
              <Link className="home-row" to={`/chat/${encodeURIComponent(c.id)}`}>
                <span className="home-row-name">{c.title || 'New chat'}</span>
                <span className="home-row-meta">{usedLabel(c.updatedAt)}</span>
              </Link>
            </li>
          ))}
        </ul>
      )}
    </Titled>
  )
}

/** One folder of the person's home. A file opens in a new tab, a folder in Files. */
function FilesBlock({ settings, editing }: { settings: Settings; editing: boolean }) {
  const folder = String(settings.folder).trim().replace(/^~?\/+|\/+$/g, '')
  const read = useHomeFolder(folder, !editing)
  const page = `/files${folder ? `?path=${encodeURIComponent(folder)}` : ''}`
  const entries = read.data?.kind === 'listed' ? read.data.folder.entries.filter((e) => !e.name.startsWith('.')) : undefined
  const shown = [...(entries ?? [])]
    .sort((a, b) => (settings.sort === 'name' ? a.name.localeCompare(b.name) : Date.parse(b.modified) - Date.parse(a.modified)))
    .slice(0, Number(settings.count))
  return (
    <Titled title={String(settings.title) || 'Files'} show={settings.showTitle === true} action={viewAll(page)}>
      {editing ? (
        <p className="home-empty">{folder ? `The folder ${folder} lists here when you are done arranging.` : 'Your home folder lists here when you are done arranging.'}</p>
      ) : read.isError ? (
        <p className="home-empty">{problemText(read.error)}</p>
      ) : !entries ? (
        <div className="home-list" aria-busy="true" />
      ) : shown.length === 0 ? (
        <p className="home-empty">This folder is empty.</p>
      ) : (
        <ul className="home-list">
          {shown.map((e) => {
            const path = folder ? `${folder}/${e.name}` : e.name
            const inside = (
              <>
                {e.kind === 'folder' ? <Folder size={16} aria-hidden="true" /> : <File size={16} aria-hidden="true" />}
                <span className="home-row-name">{e.name}</span>
                <span className="home-row-meta">{e.kind === 'folder' ? 'Folder' : `${formatSize(e.size)} · ${usedLabel(e.modified)}`}</span>
              </>
            )
            return (
              <li key={e.name}>
                {e.kind === 'folder' ? (
                  <Link className="home-row" to={`/files?path=${encodeURIComponent(path)}`}>
                    {inside}
                  </Link>
                ) : (
                  <Link className="home-row" to={fileViewUrl(path)}>
                    {inside}
                  </Link>
                )}
              </li>
            )
          })}
        </ul>
      )}
    </Titled>
  )
}

/** One request, to decide here: who asked and what, the two buttons, then what became of it. */
function ApprovalRow({ plan, onDecided, editing }: { plan: Plan; onDecided: (p: Plan) => void; editing: boolean }) {
  const decision = useDecision(plan, { onDecided })
  // The row has no room for what a call sends, and nobody approves what they have not seen.
  const d = decision.r.values?.length ? { ...decision, blocked: 'To approve, open Details to see what is sent.' } : decision
  return (
    <li className="home-approval">
      <p className="home-approval-q">{d.r.question}</p>
      <p className="home-approval-by">{askedLine(plan)}</p>
      {d.decided ? (
        <Result d={d} />
      ) : (
        <div className="home-approval-acts">
          <Actions d={editing ? { ...d, busy: true } : d} />
          <Link className="home-all" to={`/approvals/${encodeURIComponent(plan.id)}`}>
            Details
          </Link>
        </div>
      )}
      {d.confirm}
    </li>
  )
}

/** What the person's agents wait on, the oldest first, each approved or declined in place. */
function ApprovalsBlock({ settings, editing }: { settings: Settings; editing: boolean }) {
  const { q, plans, onDecided, waiting } = useInbox()
  const shown = plans.slice(0, Number(settings.count))
  return (
    <Titled title={String(settings.title) || 'Approvals'} show={settings.showTitle === true} action={viewAll('/approvals')}>
      {q.isError ? (
        <p className="home-empty">{problemText(q.error)}</p>
      ) : !q.data ? (
        <div className="home-list" aria-busy="true" />
      ) : shown.length === 0 ? (
        <p className="home-empty">Nothing waits for your approval.</p>
      ) : (
        <>
          <ul className="home-approvals">
            {shown.map((p) => (
              <ApprovalRow key={p.id} plan={p} onDecided={onDecided} editing={editing} />
            ))}
          </ul>
          {waiting > shown.length && <p className="home-row-meta">{waiting - shown.length} more wait on the Approvals page.</p>}
        </>
      )}
    </Titled>
  )
}

/** What one workflow's last run made. A picture shows, a page shows in a frame that cannot reach the network, and any other file is a link. */
function WorkflowResultBlock({ settings, editing }: { settings: Settings; editing: boolean }) {
  const name = String(settings.workflow)
  const jobs = useJobs()
  const job = jobs.data?.find((j) => j.name === name)
  const title = String(settings.title).trim() || job?.displayName || job?.name || 'Workflow result'
  const outputs = job?.lastRun?.outputs ?? []
  // The gateway lists the page first; else the first picture, else the first file.
  const output = outputs.find(isHtmlPage) ?? outputs.find((o) => fileKind(o) === 'image') ?? outputs[0]
  const file = output?.split('/').pop()
  let body: ReactNode
  if (!name) body = <p className="home-empty">Choose a workflow in this block's settings.</p>
  else if (!jobs.data) body = <div className="home-list" aria-busy="true" />
  else if (!job) body = <p className="home-empty">This workflow is gone. Choose another in this block's settings.</p>
  else if (!output) body = <p className="home-empty">{job.lastRun ? 'The last run made no file.' : 'This workflow has not run yet.'}</p>
  else if (editing) body = <p className="home-empty">{file} shows here when you are done arranging.</p>
  else if (isHtmlPage(output)) body = <iframe className="home-result-frame" sandbox="allow-scripts" src={rawFileUrl(output)} title={title} loading="lazy" />
  else if (fileKind(output) === 'image') body = <img className="home-result-img" src={rawFileUrl(output)} alt={`${title}: ${file}`} loading="lazy" />
  else {
    body = (
      <p className="home-empty">
        The last run made <a href={openFileUrl(output)}>{file}</a>.
      </p>
    )
  }
  return (
    <Titled title={title} show={settings.showTitle === true} action={job && viewAll(`/jobs/${encodeURIComponent(job.name)}`)}>
      {body}
    </Titled>
  )
}

/** The person's own links: on each line a name, then an address. Only http and https addresses become links. */
export function parseLinks(text: string): { name: string; href: string }[] {
  return text
    .split('\n')
    .map((line) => {
      const at = line.search(/https?:\/\/\S+\s*$/)
      if (at < 0) return undefined
      const href = line.slice(at).trim()
      let host = href
      try {
        host = new URL(href).host
      } catch {
        return undefined
      }
      return { name: line.slice(0, at).trim().replace(/[|:,-]+$/, '').trim() || host, href }
    })
    .filter((l) => l !== undefined)
}

function LinksBlock({ settings }: { settings: Settings }) {
  const links = parseLinks(String(settings.links))
  return (
    <Titled title={String(settings.title) || 'Links'} show={settings.showTitle === true}>
      {links.length === 0 ? (
        <p className="home-empty">Add links in this block's settings.</p>
      ) : (
        <ul className="home-shortcuts">
          {links.map((l, i) => (
            <li key={i}>
              <a className="home-shortcut" href={l.href} target="_blank" rel="noopener noreferrer">
                <ExternalLink size={16} aria-hidden="true" />
                {l.name}
              </a>
            </li>
          ))}
        </ul>
      )}
    </Titled>
  )
}

/** A picture from the person's home folder. */
function ImageBlock({ settings }: { settings: Settings }) {
  const path = String(settings.path).trim().replace(/^~?\/+/, '')
  const [failed, setFailed] = useState<string>()
  return (
    <Titled title={String(settings.title) || 'Image'} show={settings.showTitle === true} label={String(settings.title) || 'Image'}>
      {!path ? (
        <p className="home-empty">Choose a picture in this block's settings.</p>
      ) : failed === path ? (
        <p className="home-empty">This picture could not be shown.</p>
      ) : (
        <img className={`home-image ${String(settings.fit)}`} src={rawFileUrl(path)} alt={String(settings.alt)} decoding="async" onError={() => setFailed(path)} />
      )}
    </Titled>
  )
}

/** How much of the home folder is used, where the platform limits and measures it. */
function StorageBlock({ settings, editing }: { settings: Settings; editing: boolean }) {
  // Measuring starts the person's file pod, so it is asked once in a while and not while arranging.
  const q = useQuery({
    queryKey: ['storage', 'usage'],
    queryFn: async () => (await getStorage({ query: { usage: true }, throwOnError: true })).data,
    staleTime: 5 * 60_000,
    retry: false,
    enabled: !editing,
  })
  const d = q.data
  const part = d && d.size > 0 && d.used !== undefined ? Math.min(100, Math.round((d.used / d.size) * 100)) : undefined
  return (
    <Titled title={String(settings.title) || 'Storage'} show={settings.showTitle === true} action={viewAll('/files')}>
      {editing ? (
        <p className="home-empty">Your storage shows here when you are done arranging.</p>
      ) : q.isError ? (
        <p className="home-empty">{problemText(q.error)}</p>
      ) : !d ? (
        <div className="home-list" aria-busy="true" />
      ) : part === undefined || d.used === undefined ? (
        <p className="home-empty">{d.size > 0 ? `Your home folder holds ${formatSize(d.size)}. ` : ''}What is used is not measured here.</p>
      ) : (
        <div className="home-storage">
          <p className="home-storage-n">
            <b>{formatSize(d.used)}</b> of {formatSize(d.size)} used
          </p>
          <div className={`home-meter${part >= 90 ? ' full' : ''}`} role="meter" aria-label="Storage used" aria-valuemin={0} aria-valuemax={100} aria-valuenow={part} aria-valuetext={`${part}%`}>
            <span style={{ width: `${part}%` }} />
          </div>
          <p className="home-row-meta">{d.modeLabel}</p>
        </div>
      )}
    </Titled>
  )
}

/** What a block draws. A type this web UI does not know says so, and keeps its place. */
export function BlockBody({ block, now, embed, editing }: { block: HomeBlock } & BlockContext) {
  const def = blockType(block.type)
  if (!def) {
    return (
      <Titled title="Block not available" label="Block not available">
        <p className="home-empty">This block was made by a newer version of {shortName(brand().name)}. It is kept, and shows again after an update.</p>
      </Titled>
    )
  }
  const s = settingsOf(def, block.settings)
  switch (block.type) {
    case 'hero':
      return <Hero now={now} animate={s.animate === true && !editing} graphic={s.graphic as HeroGraphic} scene={String(s.scene)} image={String(s.image)} fit={String(s.fit)} date={s.date === true} summary={s.summary === true} greeting={String(s.greeting)} name={s.name === true} />
    case 'today':
      return <Today now={now} layout={s.layout as TodayLayout} week={s.week === true} content={s.content as TodayContent} declined={s.declined === true} title={String(s.title)} showTitle={s.showTitle === true} />
    case 'updates':
      return <Updates now={now} title={String(s.title)} showTitle={s.showTitle === true} count={Number(s.count)} columns={Number(s.columns)} />
    case 'recent-apps':
      return <RecentApps title={String(s.title)} showTitle={s.showTitle === true} shared={s.shared === true} pinned={String(s.pinned)} show={String(s.show)} perRow={Number(s.perRow)} rows={Number(s.rows)} />
    case 'app':
      return <AppBlock settings={s} embed={embed} editing={editing} />
    case 'workflows':
      return <WorkflowsBlock settings={s} />
    case 'shortcuts':
      return <ShortcutsBlock settings={s} />
    case 'ask':
      return <AskBlock settings={s} />
    case 'note':
      return <NoteBlock settings={s} />
    case 'chats':
      return <ChatsBlock settings={s} />
    case 'files':
      return <FilesBlock settings={s} editing={editing} />
    case 'approvals':
      return <ApprovalsBlock settings={s} editing={editing} />
    case 'workflow-result':
      return <WorkflowResultBlock settings={s} editing={editing} />
    case 'links':
      return <LinksBlock settings={s} />
    case 'image':
      return <ImageBlock settings={s} />
    case 'storage':
      return <StorageBlock settings={s} editing={editing} />
    default:
      return null
  }
}
