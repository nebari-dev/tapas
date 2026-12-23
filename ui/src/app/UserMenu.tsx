import { Menu as MenuPrimitive } from '@base-ui/react/menu'
import { Ellipsis, LogOut, Monitor, Moon, Settings, Sun, SunMoon } from 'lucide-react'
import { Link } from 'react-router'
import { Avatar } from '../components/Avatar'
import { DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuTrigger } from '../components/ui/dropdown-menu'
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
 * (System, Light or Dark) and Sign out. It is the app's one menu, so it looks
 * and moves as the chat's menus do.
 */
export function UserMenu({ name, detail, onSignOut, onSettings }: UserMenuProps) {
  const theme = useTheme()
  return (
    <div className="user-menu">
      <DropdownMenu>
        <DropdownMenuTrigger render={<button type="button" className="side-account" aria-label={`Account: ${name}`} title={name} />}>
          <span className="side-avatar" aria-hidden="true">
            <Avatar name={name} />
          </span>
          <span className="side-who" aria-hidden="true">
            <span className="side-name">{name}</span>
            {detail && <span className="side-detail">{detail}</span>}
          </span>
          <Ellipsis className="side-more" size={16} aria-hidden="true" />
        </DropdownMenuTrigger>
        <DropdownMenuContent side="top" align="start" sideOffset={6} className="account-menu" aria-label="Account">
          <div className="menu-head" role="presentation">
            <span className="menu-avatar" aria-hidden="true">
              <Avatar name={name} />
            </span>
            <span className="menu-name">{name}</span>
          </div>
          <DropdownMenuItem render={<Link to="/settings" />} onClick={() => onSettings?.()}>
            <Settings aria-hidden="true" />
            Settings
          </DropdownMenuItem>
          {/* Appearance: three choices in one row; the menu stays open, so the change is seen in place. */}
          <div className="menu-theme" role="group" aria-label="Appearance">
            <SunMoon size={16} aria-hidden="true" />
            <span className="menu-theme-label" aria-hidden="true">
              Appearance
            </span>
            <MenuPrimitive.RadioGroup className="menu-theme-seg" value={theme} onValueChange={(v: Theme) => setTheme(v)}>
              {THEMES.map(({ value, label, icon: Icon }) => (
                <MenuPrimitive.RadioItem key={value} value={value} aria-label={label} title={label} className="menu-theme-option">
                  <Icon size={14} aria-hidden="true" />
                </MenuPrimitive.RadioItem>
              ))}
            </MenuPrimitive.RadioGroup>
          </div>
          <DropdownMenuItem onClick={onSignOut}>
            <LogOut aria-hidden="true" />
            Sign out
          </DropdownMenuItem>
        </DropdownMenuContent>
      </DropdownMenu>
    </div>
  )
}
