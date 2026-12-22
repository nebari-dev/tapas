/** The part of the day Home's header is drawn for. */
export type TimeOfDay = 'morning' | 'afternoon' | 'evening'

/** A header illustration, named as its file in src/assets/home. */
/** Every illustration, by name (src/assets/home/<name>-light.svg and -dark.svg). */
export const SCENE_NAMES = ['sunrise', 'coffee', 'tree', 'seedling', 'mountains', 'sailboat', 'clouds', 'kite', 'balloon', 'wheat', 'sunset', 'moon', 'city', 'lighthouse', 'aurora'] as const

export type Scene = (typeof SCENE_NAMES)[number]

/** The design's illustrations, Monday to Friday, for each part of the day. */
const SCENES: Record<TimeOfDay, readonly [Scene, Scene, Scene, Scene, Scene]> = {
  morning: ['sunrise', 'coffee', 'tree', 'seedling', 'mountains'],
  afternoon: ['sailboat', 'clouds', 'kite', 'balloon', 'wheat'],
  evening: ['sunset', 'moon', 'city', 'lighthouse', 'aurora'],
}

/** The hours the day's parts start at; the first runs from midnight. The greeting's words change at the same hours. */
const NOON = 12
const EVENING = 18

/** Morning until noon, afternoon until 6 PM, then evening, on the person's clock. */
export function timeOfDay(now = new Date()): TimeOfDay {
  const h = now.getHours()
  return h < NOON ? 'morning' : h < EVENING ? 'afternoon' : 'evening'
}

/**
 * The illustration for this moment: the weekday's own for the part of the day.
 * The weekend has none of its own, so Saturday borrows Friday's and Sunday
 * borrows Monday's.
 */
export function heroScene(now = new Date()): { time: TimeOfDay; scene: Scene } {
  const time = timeOfDay(now)
  const day = now.getDay()
  const column = day === 0 ? 0 : day === 6 ? 4 : day - 1
  return { time, scene: SCENES[time][column] }
}

/** When the header next changes: noon, 6 PM or midnight, whichever comes first. */
export function nextHeroChange(now = new Date()): Date {
  const h = now.getHours()
  const at = h < NOON ? NOON : h < EVENING ? EVENING : 24
  return new Date(now.getFullYear(), now.getMonth(), now.getDate(), at)
}

function ordinal(n: number): string {
  const tens = n % 100
  if (tens >= 11 && tens <= 13) return `${n}th`
  return `${n}${['th', 'st', 'nd', 'rd'][n % 10] ?? 'th'}`
}

/** The header's date as the design writes it: "26th November 2026". */
export function heroDate(now = new Date()): string {
  return `${ordinal(now.getDate())} ${now.toLocaleDateString('en-US', { month: 'long' })} ${now.getFullYear()}`
}

/** One sentence on what waits on the person and what runs next, from what Home already lists. */
export function heroSummary(updates: number, next: { name: string; at: string } | undefined, ran: number): string {
  const waiting = updates === 0 ? '' : updates === 1 ? '1 update needs you.' : `${updates} updates need you.`
  const day = next
    ? `Next up: ${next.name} at ${next.at}.`
    : ran === 0
      ? ''
      : ran === 1
        ? "Today's workflow has run."
        : `Today's ${ran} workflows have run.`
  return [waiting, day].filter(Boolean).join(' ') || 'Nothing is waiting on you.'
}
