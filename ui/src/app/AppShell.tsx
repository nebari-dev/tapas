import { House, LayoutGrid, Megaphone, Menu, PanelLeft, Plus, ScrollText, ServerCog } from 'lucide-react'
import { useEffect, useState } from 'react'
import { NavLink, Outlet, useLocation, useNavigate } from 'react-router'
import { CommandPalette } from '../features/palette/CommandPalette'
import { Banner } from '../components/Banner'
import { SideBrand } from '../components/BrandLogo'
import { useIdpOutage } from '../lib/idp'
import { ChatList } from './ChatList'
import { UserMenu } from './UserMenu'
import { features, type NavEntry } from '../features'
import { useAgentAccess, useLogout, useMe, useWarmHome } from '../lib/queries'
import { SlidingNav } from './NavHover'
import { readStored, writeStored } from '../lib/storage'
import { useAttention } from '../features/apps/Attention'
import { useIsAdmin, useIsAuditor, useIsReviewer } from '../features/settings/admin/queries'
import { useChatStatus } from '../features/chat/queries'
import { isChatPath } from '../features/chat/shell'
import { useVisibleHeight } from '../lib/viewport'

const SIDEBAR_KEY = 'javo.sidebar'

const noCount = () => 0
const alwaysShown = () => true

/** The features' sidebar items: Workflows above Apps, the rest below it. */
const navs = features.flatMap((f) => (f.nav ? [f.nav] : []))

/** The stroke of the sidebar's icons: the design's 1.33px line at 20px, in lucide's 24px grid. */
const STROKE = 1.6

/** A sidebar item, with the count of what waits there when it has one. */
function CountedNavLink({ to, label, icon: Icon, count, end }: Omit<NavEntry, 'useCount'> & { count: number; end?: boolean }) {
  const name = count > 0 ? `${label}, ${count} waiting` : label
  return (
    <NavLink to={to} end={end} aria-label={name} title={name}>
      <Icon size={20} strokeWidth={STROKE} aria-hidden="true" />
      <span className="lbl">{label}</span>
      {count > 0 && (
        <span className="nav-count" aria-hidden="true">
          {count > 99 ? '99+' : count}
        </span>
      )}
    </NavLink>
  )
}

/** A feature's sidebar item, unless the feature says it is off. */
function FeatureNavLink({ entry: { useCount = noCount, useShown = alwaysShown, ...entry } }: { entry: NavEntry }) {
  const count = useCount()
  return useShown() ? <CountedNavLink {...entry} count={count} /> : null
}

/** Apps in the sidebar, with how many apps and other items need the person: failures are seen on sign-in. */
function AppsNavLink() {
  return <CountedNavLink to="/apps" end label="Apps" icon={LayoutGrid} count={useAttention().length} />
}

/** Pages the sidebar has no item for, by their first path segment. */
const PAGE_NAMES: Record<string, string> = { '': 'Home', chat: 'Chat', apps: 'Apps', admin: 'Admin', files: 'Files', terminal: 'Terminal', device: 'Device' }

/** The name of the page at a path, for the phone's top bar: the sidebar item it sits under, or its section. */
export function pageName(pathname: string): string {
  const nav = navs.find((e) => pathname === e.to || pathname.startsWith(`${e.to}/`))
  if (nav) return nav.label
  const section = pathname.split('/')[1] ?? ''
  return PAGE_NAMES[section] ?? section.charAt(0).toUpperCase() + section.slice(1)
}

export function AppShell() {
  const navigate = useNavigate()
  const logout = useLogout()
  const agentAccess = useAgentAccess()
  const me = useMe().data
  const admin = useIsAdmin()
  const auditor = useIsAuditor()
  const reviewer = useIsReviewer()
  // Signed in: the file picker may be opened any moment.
  useWarmHome(!!me)
  const idpOutage = useIdpOutage()
  // A local account has no display name: it goes by its username, with no second line.
  const name = me ? me.displayName || me.username : ''
  const detail = me?.displayName && me.displayName !== me.username ? me.username : undefined
  const [collapsed, setCollapsed] = useState(() => readStored(SIDEBAR_KEY) === 'collapsed')
  const toggle = () => {
    setCollapsed(!collapsed)
    writeStored(SIDEBAR_KEY, collapsed ? 'open' : 'collapsed')
  }
  // On small screens the sidebar is a drawer behind the menu button; a
  // choice, Escape or the backdrop closes it.
  const [navOpen, setNavOpen] = useState(false)
  const { pathname } = useLocation()
  // The chat's page fills the height, with its composer at the foot.
  const chat = isChatPath(pathname)
  // It ends at the top of the phone's keyboard, so the composer stays in view.
  useVisibleHeight(chat)
  // New starts a chat, for whoever has one.
  const hasChat = useChatStatus().data?.enabled === true
  useEffect(() => {
    setNavOpen(false)
  }, [pathname])
  useEffect(() => {
    if (!navOpen) return
    const onKey = (e: KeyboardEvent) => {
      if (e.key === 'Escape') setNavOpen(false)
    }
    window.addEventListener('keydown', onKey)
    return () => window.removeEventListener('keydown', onKey)
  }, [navOpen])
  return (
    <div className={`app${collapsed ? ' collapsed' : ''}`}>
      <aside id="side-nav" className={`side${navOpen ? ' open' : ''}`}>
        <div className="side-head">
          <SideBrand />
          <button
            type="button"
            className="collapse-btn"
            aria-label={collapsed ? 'Expand sidebar' : 'Collapse sidebar'}
            aria-expanded={!collapsed}
            onClick={toggle}
          >
            <PanelLeft size={16} strokeWidth={STROKE} aria-hidden="true" />
          </button>
        </div>
        <SlidingNav className="nav nav-primary" label="Main">
          <NavLink to="/" end aria-label="Home" title="Home">
            <House size={20} strokeWidth={STROKE} aria-hidden="true" />
            <span className="lbl">Home</span>
          </NavLink>
          {hasChat && (
            <NavLink to="/chat" end aria-label="New chat" title="New chat">
              <Plus size={20} strokeWidth={STROKE} aria-hidden="true" />
              <span className="lbl">New</span>
            </NavLink>
          )}
          <CommandPalette />
          <hr className="side-divider" />
          <AppsNavLink />
          {navs.map((entry) => (
            <FeatureNavLink key={entry.to} entry={entry} />
          ))}
          {/* The platform's settings, for platform admins. A person's own are in the account menu. */}
          {admin && (
            <NavLink to="/admin" aria-label="Admin" title="Admin">
              <ServerCog size={20} strokeWidth={STROKE} aria-hidden="true" />
              <span className="lbl">Admin</span>
            </NavLink>
          )}
          {/* An auditor who is not an admin has the Audit page alone, under its own name. */}
          {auditor && !admin && (
            <NavLink to="/admin/audit" aria-label="Audit" title="Audit">
              <ScrollText size={20} strokeWidth={STROKE} aria-hidden="true" />
              <span className="lbl">Audit</span>
            </NavLink>
          )}
          {/* So does a reviewer of gap reports, with Feedback. */}
          {reviewer && (
            <NavLink to="/admin/feedback" aria-label="Feedback" title="Feedback">
              <Megaphone size={20} strokeWidth={STROKE} aria-hidden="true" />
              <span className="lbl">Feedback</span>
            </NavLink>
          )}
        </SlidingNav>
        {hasChat && <ChatList />}
        {/* The person at the foot: their account menu holds Settings, Dark mode and Sign out. */}
        <div className="side-foot">
          {me && (
            <UserMenu
              name={name}
              detail={detail}
              onSettings={() => setNavOpen(false)}
              onSignOut={() => {
                // Read now: signing out clears the cache. The org-wide switch, not the person's token.
                const agents = agentAccess.data?.enabled === true
                logout.mutate(undefined, { onSettled: () => navigate(agents ? '/login?signedOut=1&agents=1' : '/login?signedOut=1') })
              }}
            />
          )}
        </div>
      </aside>
      {navOpen && <div className="nav-backdrop" data-testid="nav-backdrop" aria-hidden="true" onClick={() => setNavOpen(false)} />}
      <div className="app-col">
        {/* Phones only: the bar that opens the sidebar, and says where the person is. */}
        <header className="topbar">
          <button
            type="button"
            className="icon-btn menu-btn"
            aria-label="Open menu"
            aria-controls="side-nav"
            aria-expanded={navOpen}
            onClick={() => setNavOpen(!navOpen)}
          >
            <Menu size={20} strokeWidth={1.75} aria-hidden="true" />
          </button>
          <span className="topbar-title">{pageName(pathname)}</span>
        </header>
        {idpOutage && (
          <div className="idp-banner">
            <Banner tone="warn" title={idpOutage} />
          </div>
        )}
        {/* Keyed by the top-level section, so moving between sections draws
            the page fresh and motion.css fades it in. */}
        <main key={pathname.split('/')[1]} className={chat ? 'main main-chat' : 'main'}>
          <Outlet />
        </main>
      </div>
    </div>
  )
}
