import { useEffect, useState } from 'react'
import type { JobDetail } from '../../api'
import { useLinkSafety } from '../../components/LinkSafety'
import { problemText } from '../../lib/http'
import { visibleText } from '../../lib/visibleText'
import { Parts } from '../chat/ChatSession'
import { inWords } from './format'
import { useRunActivity, useRunAgent, useRunLog } from './queries'
import { runMessage } from './runMessage'

/** After this long with nothing new, the run's page says so beside what it waits on. */
export const QUIET_MS = 20_000

/**
 * What the run runs, as one line: its command; for a shared workflow (engine
 * workflow) the pixi task it runs in its folder; else its engine and file.
 */
export function commandOf(job: Pick<JobDetail, 'command' | 'engine' | 'source'>): string {
  if (job.engine === 'workflow' && job.command) return `pixi run --frozen ${job.command}`
  return job.command || [job.engine, job.source].filter(Boolean).join(' ')
}

/** The time since `since`, read again every second while `on`. */
function useSince(since: number, on: boolean): number {
  const [now, setNow] = useState(() => Date.now())
  useEffect(() => {
    if (!on) return
    const t = setInterval(() => setNow(Date.now()), 1000)
    return () => clearInterval(t)
  }, [on])
  return Math.max(0, now - since)
}

/**
 * One run as the chat shows a reply (runMessage, drawn by the chat's own
 * reply parts): where its time went, the command with its output, each
 * connector call, what an agent step did, and how it ended. While it goes
 * the steps come in live, the command's output streams, and a line under
 * them always says what it waits on, and for how long nothing has changed
 * once that is a while. Everything the run or the platform wrote is shown
 * as text.
 */
export function RunView({ job, run }: { job: Pick<JobDetail, 'name' | 'command' | 'engine' | 'source'>; run: string }) {
  const links = useLinkSafety('A workflow run wrote this link. Check where it goes before you open it in a new tab.')
  const activity = useRunActivity(job.name, run)
  const going = activity.data ? !activity.data.done : true
  const log = useRunLog(job.name, run, going)
  const agent = useRunAgent(job.name, run, going)
  const quiet = useSince(activity.data?.changedAt ?? Date.now(), going)

  if (activity.isError) return <p className="errmsg">{problemText(activity.error)}</p>
  if (!activity.data) return <p className="muted">Loading the run</p>
  const { message, took } = runMessage({ activity: activity.data, command: commandOf(job), log: log.data?.text ?? '', agent: agent.data })
  const result = activity.data.run.result
  return (
    <div className="run-view">
      {/* The line the run set for people (set_result), above what it did. */}
      {result && <p className="run-result">{visibleText(result)}</p>}
      <Parts message={message} streaming={going} newest links={links} took={took} open />
      {going && (
        <p className="run-waiting muted" role="status">
          {activity.data.waitingOn}
          {quiet >= QUIET_MS && ` Nothing new for ${inWords(quiet)}.`}
        </p>
      )}
      {log.error && <p className="errmsg">{problemText(log.error)}</p>}
    </div>
  )
}
