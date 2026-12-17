import { useQuery } from '@tanstack/react-query'
import { listCalendarEvents } from '../../api'

/** How long a day's calendar is fresh, as the gateway keeps it. */
const FRESH_MS = 60_000

/** The person's local day around now, as the calendar route takes it: midnight to the next midnight. */
export function dayRange(now: Date): { from: string; to: string } {
  const from = new Date(now.getFullYear(), now.getMonth(), now.getDate())
  const to = new Date(now.getFullYear(), now.getMonth(), now.getDate() + 1)
  return { from: from.toISOString(), to: to.toISOString() }
}

/** Today's calendar: its events, or a state saying why there are none (no calendar, not connected, not allowed). */
export function useCalendarDay(now: Date, enabled = true) {
  const query = dayRange(now)
  return useQuery({
    queryKey: ['calendar', query.from, query.to],
    queryFn: async () => (await listCalendarEvents({ query, throwOnError: true })).data,
    staleTime: FRESH_MS,
    retry: false,
    enabled,
  })
}
