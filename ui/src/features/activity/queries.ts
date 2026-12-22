import { useQueries } from '@tanstack/react-query'
import { listJobRuns, type JobRuns } from '../../api'

/** The longest range the runs route takes at once. */
const WEEK_MS = 7 * 24 * 3600 * 1000

/** How long a read of the run history is fresh. */
const FRESH_MS = 60_000

/** How the page's time is rounded for the history's ranges, so visits within it share one read. */
const ROUND_MS = 60_000

/** [from, to) ranges of at most a week that cover the span before now, newest first; now is rounded down to the minute. */
export function weeks(at: number, span: number): { from: string; to: string }[] {
  const now = Math.floor(at / ROUND_MS) * ROUND_MS
  const out: { from: string; to: string }[] = []
  for (let to = now; to > now - span; to -= WEEK_MS) {
    const from = Math.max(to - WEEK_MS, now - span)
    out.push({ from: new Date(from).toISOString(), to: new Date(to).toISOString() })
  }
  return out
}

/** The run history: each job's runs, and the first error, when a week could not be read. */
export interface RunHistory {
  runs: JobRuns[]
  error?: unknown
}

/**
 * Every job's runs over the span before now, asked a week at a time as the
 * route takes them. Undefined until every week is read. A week that cannot
 * be read is left out, so the others still show, and its error is given.
 */
export function useRunHistory(now: number, span: number): RunHistory | undefined {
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
  return { runs: qs.flatMap((q) => q.data ?? []), error: qs.find((q) => q.isError)?.error }
}

/**
 * The jobs whose kept runs start inside the span: a job keeps only its newest
 * runs, so it ran before this but those runs are gone. By name, each once.
 */
export function prunedJobs(runs: JobRuns[], now: number, span: number): string[] {
  const from = now - span
  return [...new Set(runs.filter((r) => r.runsFrom && Date.parse(r.runsFrom) > from).map((r) => r.job))]
}
