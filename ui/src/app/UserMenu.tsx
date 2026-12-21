import { Ellipsis, LayoutDashboard, LogOut, Monitor, Moon, Settings, Sun, SunMoon } from 'lucide-react'
import { useEffect, useRef, useState } from 'react'
import { Link, useLocation } from 'react-router'
import { Avatar } from '../components/Avatar'
import { setTheme, useTheme, type Theme } from '../lib/theme'

/** The appearance choices, in the order the menu shows them. */
const THEMES: { value: Theme; label: string; icon: typeof Sun }[] = [
  { value: 'system', label: 'System', icon: Monitor },
  { value: 'light', label: 'Light', icon: Sun },
  { value: 'dark', label: 'Dark', icon: Moon },
]

interface UserMenuProps {
  name: string
  /** A second line under the name, such as the username. */
  detail?: string
  onSignOut: () => void
  /** Settings was chosen. It opens over the page, so the page does not change: the phone's drawer closes on this instead. */
  onSettings?: () => void
}

/**
 * The person at the foot of the sidebar (initial, name, detail and a "more"
 * mark) and their account menu, which opens upward: Settings, Appearance
 * (System, Light or Dark), Customize Home and Sign out.
 */
export function UserMenu({ name, detail, onSignOut, onSettings }: UserMenuProps) {
  const [open, setOpen] = useState(false)
  const root = useRef<HTMLDivElement>(null)
  const trigger = useRef<HTMLButtonElement>(null)
  const first = useRef<HTMLAnchorElement>(null)
  const theme = useTheme()
  // On Home, Customize Home keeps the page that is open.
  const here = useLocation()
  const customize = new URLSearchParams(here.pathname === '/' ? here.search : '')
  customize.set('customize', '1')

  useEffect(() => {
    if (!open) return
    first.current?.focus()
    const onPointer = (e: PointerEvent) => {
      if (!root.current?.contains(e.target as Node)) setOpen(false)
    }
    const onKey = (e: KeyboardEvent) => {
      if (e.key !== 'Escape') return
      setOpen(false)
      trigger.current?.focus()
    }
    document.addEventListener('pointerdown', onPointer)
    document.addEventListener('keydown', onKey)
    return () => {
      document.removeEventListener('pointerdown', onPointer)
      document.removeEventListener('keydown', onKey)
    }
  }, [open])

  return (
    <div className="user-menu" ref={root}>
      <button
        ref={trigger}
        type="button"
        className="side-account"
        aria-label={`Account: ${name}`}
        title={name}
        aria-haspopup="menu"
        aria-expanded={open}
        onClick={() => setOpen(!open)}
      >
        <span className="side-avatar" aria-hidden="true">
          <Avatar name={name} />
        </span>
        <span className="side-who" aria-hidden="true">
          <span className="side-name">{name}</span>
          {detail && <span className="side-detail">{detail}</span>}
        </span>
        <Ellipsis className="side-more" size={16} aria-hidden="true" />
      </button>
      {open && (
        <div className="menu" role="menu" aria-label="Account">
          <div className="menu-head" role="presentation">
            <span className="menu-avatar" aria-hidden="true">
              <Avatar name={name} />
            </span>
            <span className="menu-name">{name}</span>
          </div>
          <Link
            ref={first}
            to="/settings"
            role="menuitem"
            className="menu-item"
            onClick={() => {
              setOpen(false)
              onSettings?.()
            }}
          >
            <Settings size={16} aria-hidden="true" />
            Settings
          </Link>
          {/* Appearance: three choices in one row; the menu stays open, so the change is seen in place. */}
          <div className="menu-theme" role="group" aria-label="Appearance">
            <SunMoon size={16} aria-hidden="true" />
            <span className="menu-theme-label" aria-hidden="true">
              Appearance
            </span>
            <span className="menu-theme-seg">
              {THEMES.map(({ value, label, icon: Icon }) => (
                <button
                  key={value}
                  type="button"
                  role="menuitemradio"
                  aria-checked={theme === value}
                  aria-label={label}
                  title={label}
                  className="menu-theme-option"
                  onClick={() => setTheme(value)}
                >
                  <Icon size={14} aria-hidden="true" />
                </button>
              ))}
            </span>
          </div>
          {/* Home opens arranged (Home.tsx reads ?customize and drops it). */}
          <Link
            to={`/?${customize}`}
            role="menuitem"
            className="menu-item"
            onClick={() => {
              setOpen(false)
              onSettings?.()
            }}
          >
            <LayoutDashboard size={16} aria-hidden="true" />
            Customize Home
          </Link>
          <button type="button" role="menuitem" className="menu-item" onClick={onSignOut}>
            <LogOut size={16} aria-hidden="true" />
            Sign out
          </button>
        </div>
      )}
    </div>
  )
}
