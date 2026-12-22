import type { Update } from '../home/news'

/** A day's heading: "Today", "Yesterday", the weekday within the week, else the date. */
export function dayLabel(at: number, now: Date): string {
  const start = (d: Date) => new Date(d.getFullYear(), d.getMonth(), d.getDate()).getTime()
  const days = Math.round((start(now) - start(new Date(at))) / 86400_000)
  if (days <= 0) return 'Today'
  if (days === 1) return 'Yesterday'
  if (days < 7) return new Date(at).toLocaleDateString('en-US', { weekday: 'long' })
  const sameYear = new Date(at).getFullYear() === now.getFullYear()
  return new Date(at).toLocaleDateString('en-US', { month: 'long', day: 'numeric', ...(sameYear ? {} : { year: 'numeric' }) })
}

/** Updates, already newest first, in runs of the same day. */
export function byDay(items: Update[], now: Date): { day: string; items: Update[] }[] {
  const out: { day: string; items: Update[] }[] = []
  for (const item of items) {
    const day = item.at ? dayLabel(item.at, now) : 'Earlier'
    const last = out[out.length - 1]
    if (last?.day === day) last.items.push(item)
    else out.push({ day, items: [item] })
  }
  return out
}

/** "9:05 AM". */
export function clockOf(at: number): string {
  return new Date(at).toLocaleTimeString('en-US', { hour: 'numeric', minute: '2-digit' })
}
