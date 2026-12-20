// Home: the person's daily brief. "Today" with the day's workflow runs, new
// updates (what changed for the person lately) and their apps, running ones first, then the most recently used. The chat app is left out of
// them: pi has its own place. A person who may chat but has no chat app yet is
// offered to create it. Meetings and the weather come later: they need data
// the gateway does not serve yet. The header that greeted the person under an
// illustration (Hero.tsx) is not shown for now; it is kept for when it returns.
import { type ReactNode, useEffect, useState } from 'react'
import { Link } from 'react-router'
import type { Workspace } from '../../api'
import { KindLogo } from '../../components/KindLogo'
import { StatusIcon } from '../../components/Pill'
import { useWorkspaces } from '../../lib/queries'
import { usePicture } from '../apps/CardThumb'
import { heldStep, openLink, pillStatus, stopNote } from '../apps/status'
import { useNewAppPath, useStartChatInBackground } from '../chat/queries'
import { ChatSetup } from './ChatSetup'
import { nextHeroChange } from './scene'
import { recentApps, usedLabel } from './recent'
import { Today } from './Today'
import { Updates } from './Updates'

/** The app's picture when it has one that loads, framed like a screen; else its kind's logo. */
function AppPicture({ app }: { app: Workspace }) {
  const [url, fail] = usePicture(app.thumbnail)
  return (
    <div className={url ? 'home-tile-pic shot' : 'home-tile-pic'} aria-hidden="true">
      {url ? (
        <img className="home-tile-shot" src={url} alt="" loading="lazy" decoding="async" onError={fail} />
      ) : (
        <KindLogo kind={app.kind} big />
      )}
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

function RecentApps() {
  const apps = useWorkspaces().data
  const newApp = useNewAppPath()
  if (!apps) return <div className="home-recent-grid" aria-busy="true" />
  const recent = recentApps(apps)
  if (recent.length === 0) {
    return (
      <p className="home-empty">
        No apps yet. <Link to={newApp}>Make your first app</Link>.
      </p>
    )
  }
  return (
    <ul className="home-recent-grid">
      {recent.map((app) => (
        <li key={app.name}>
          <RecentApp app={app} />
        </li>
      ))}
    </ul>
  )
}

/**
 * The time Home is drawn for. It moves on when the header's part of the day
 * does (noon, 6 PM, midnight), so a page left open greets the afternoon and
 * shows the new day without a reload.
 */
function useNow(): Date {
  const [now, setNow] = useState(() => new Date())
  useEffect(() => {
    // A timer that fires a moment early would land on the same part of the day and never fire again.
    const wait = Math.max(nextHeroChange(now).getTime() - Date.now(), 0) + 1000
    const timer = window.setTimeout(() => setNow(new Date()), wait)
    return () => window.clearTimeout(timer)
  }, [now])
  return now
}

export function Home() {
  // A stopped chat app starts now, so pi is ready and the conversations list.
  useStartChatInBackground(true)
  const now = useNow()
  return (
    <div className="home">
      <h1 className="sr-only">Home</h1>
      <ChatSetup />
      <Today now={now} />
      <Updates now={now} />
      <section className="home-apps home-sec" aria-labelledby="home-recent-h">
        <div className="home-sec-head">
          <h2 id="home-recent-h" className="home-sec-h">
            Recent apps
          </h2>
          <Link className="home-all" to="/apps">
            View all
          </Link>
        </div>
        <RecentApps />
      </section>
    </div>
  )
}

export default Home
