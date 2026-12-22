import { useNavigate } from 'react-router'
import { problemText } from '../../lib/http'
import { runPath } from './format'
import type { JobPageState } from './JobDetail'
import { useRunJob } from './queries'

/**
 * Run now: start a run of a job and open the run's page at once, where it
 * shows live. `opened` runs just before the page opens; `failed` gets why a
 * run could not start (useRunJob's error says it too).
 */
export function useRunNow() {
  const navigate = useNavigate()
  const run = useRunJob()
  const start = (name: string, o: { parameters?: Record<string, string>; opened?: () => void; failed?: (err: Error) => void } = {}) =>
    run.mutate(
      { name, parameters: o.parameters },
      {
        onSuccess: (r) => {
          o.opened?.()
          void navigate(runPath(name, r.id))
        },
        onError: o.failed,
      },
    )
  return { ...run, start }
}

/**
 * Run once: start the first run of a job just made and open it. When the
 * run cannot start the job page says why. New job and the sample job card
 * both use it.
 */
export function useStartFirstRun() {
  const navigate = useNavigate()
  const run = useRunNow()
  return (name: string) => {
    run.start(name, { failed: (err) => void navigate(`/jobs/${encodeURIComponent(name)}`, { state: { runError: problemText(err) } satisfies JobPageState }) })
  }
}
