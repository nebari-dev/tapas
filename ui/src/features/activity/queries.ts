import { useQueries } from '@tanstack/react-query'
import { listJobRuns, type JobRuns } from '../../api'

/** The longest range the runs route takes at once. */
const WEEK_MS = 7 * 24 * 3600 * 1000

/** How long a read of the run history is fresh. */
const FRESH_MS = 60_000

/** [from, to) ranges of at most a week that cover the span before now, newest first. */
export function weeks(now: number, span: number): { from: string; to: string }[] {
  const out: { from: string; to: string }[] = []
  for (let to = now; to > now - span; to -= WEEK_MS) {
    const from = Math.max(to - WEEK_MS, now - span)
    out.push({ from: new Date(from).toISOString(), to: new Date(to).toISOString() })
  }
  return out
}

/**
 * Every job's runs over the span before now, asked a week at a time as the
 * route takes them. Undefined until every week is read; a week that cannot
 * be read is left out, so the others still show.
 */
export function useRunHistory(now: number, span: number): JobRuns[] | undefined {
  const ranges = weeks(now, span)
  const qs = useQueries({
    queries: ranges.map((query) => ({
      queryKey: ['job-runs', query.from, query.to],
      queryFn: async () => (await listJobRuns({ query, throwOnError: true })).data.items ?? [],
      staleTime: FRESH_MS,
      retry: false,
    })),
  })
  if (qs.some((q) => q.isPending)) return undefined
  return qs.flatMap((q) => q.data ?? [])
}
