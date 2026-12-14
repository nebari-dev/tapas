import type { Workspace } from '../../api'

/** How many apps Home shows under "Your recent apps". */
export const RECENT_COUNT = 3

/** When the app was last used, or else made: what "recent" sorts by. */
function usedAt(w: Workspace): number {
  const t = Date.parse(w.lastActiveAt ?? w.createdAt ?? '')
  return Number.isNaN(t) ? 0 : t
}

const running = (w: Workspace) => (w.phase === 'Running' ? 1 : 0)

/**
 * The person's own apps: the running ones first, and in each group the most
 * recently used first. Previews of pull requests and the chat app are left out.
 */
export function recentApps(items: Workspace[], count = RECENT_COUNT): Workspace[] {
  return items
    .filter((w) => !w.previewOf && w.kind !== 'chat')
    .sort((a, b) => running(b) - running(a) || usedAt(b) - usedAt(a))
    .slice(0, count)
}

/** Midnight at the start of d's local day. */
function startOfDay(d: Date): number {
  return new Date(d.getFullYear(), d.getMonth(), d.getDate()).getTime()
}

/**
 * When an app was last used, in words of the person's calendar: "Today",
 * "Yesterday", "This week" (since Monday), "Last 7 days", or else its date.
 * An app nobody opened yet says so.
 */
export function usedLabel(lastActiveAt: string | undefined, now = new Date()): string {
  if (!lastActiveAt) return 'Not opened yet'
  const at = new Date(lastActiveAt)
  if (Number.isNaN(at.getTime())) return 'Not opened yet'
  const today = startOfDay(now)
  const day = 86_400_000
  const then = startOfDay(at)
  if (then >= today) return 'Today'
  if (then >= today - day) return 'Yesterday'
  // Monday of this week: getDay() is 0 on Sunday.
  const monday = today - ((now.getDay() + 6) % 7) * day
  if (then >= monday) return 'This week'
  if (then >= today - 7 * day) return 'Last 7 days'
  return at.toLocaleDateString(undefined, { month: 'short', day: 'numeric', ...(at.getFullYear() === now.getFullYear() ? {} : { year: 'numeric' }) })
}
