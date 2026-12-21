// Home's header: the date, a greeting by first name, one line on the day and
// a brushed illustration that follows the clock and the weekday. Weather comes
// later: the gateway serves none yet.
import { useEffect, useState } from 'react'
import { useDark } from '../../lib/useDark'
import { useMe } from '../../lib/queries'
import { greeting } from '../chat/shell'
import { useJobs } from '../jobs/queries'
import { Brushed } from './Brushed'
import { dayItems } from './day'
import { heroDate, heroScene, heroSummary } from './scene'
import { useWaiting } from './Updates'

/** The illustrations, each loaded only when it is the one to show. */
const ART = import.meta.glob<string>('../../assets/home/*.svg', { query: '?raw', import: 'default' })

/** How long an illustration takes to paint in, as in the design's prototype. */
const DRAW_SECONDS = 3.9

const clock = (d: Date) => d.toLocaleTimeString(undefined, { hour: 'numeric', minute: '2-digit' })

/** The drawing of `name`, once it has loaded; nothing until then, or for a file that is missing. */
function useArt(name: string): string | undefined {
  const [art, setArt] = useState<{ name: string; svg: string }>()
  useEffect(() => {
    let live = true
    ART[`../../assets/home/${name}.svg`]?.().then(
      (svg) => live && setArt({ name, svg }),
      () => undefined,
    )
    return () => {
      live = false
    }
  }, [name])
  return art?.name === name ? art.svg : undefined
}

/** What waits on the person and what runs next, in a sentence; nothing while the lists load. */
function useSummary(now: Date): string | undefined {
  const jobs = useJobs().data
  const updates = useWaiting()
  if (!jobs) return undefined
  const items = dayItems(jobs, now)
  // The header speaks of workflows only: dayItems is given no meetings.
  const runs = items.filter((i) => i.kind === 'run')
  const next = runs.find((i) => i.status === 'next')
  return heroSummary(
    updates.length,
    next && { name: next.job.displayName || next.job.name, at: clock(next.at) },
    runs.filter((i) => i.run && i.status !== 'running').length,
  )
}

export function Hero({ now }: { now: Date }) {
  const first = useMe().data?.displayName?.split(' ')[0]
  const { time, scene } = heroScene(now)
  const svg = useArt(`${scene}-${useDark() ? 'dark' : 'light'}`)
  const summary = useSummary(now)
  return (
    <header className="hero" data-time={time} data-scene={scene}>
      <div className="hero-text">
        <time className="hero-date" dateTime={`${now.getFullYear()}-${String(now.getMonth() + 1).padStart(2, '0')}-${String(now.getDate()).padStart(2, '0')}`}>
          {heroDate(now)}
        </time>
        <h1 className="hero-title">
          <span className="hero-greet">{greeting(now)}</span>
          {first && (
            <>
              {' '}
              <span className="hero-name">{first}</span>
            </>
          )}
        </h1>
        <p className="hero-summary">{summary}</p>
      </div>
      <div className="hero-art">{svg && <Brushed key={scene} svg={svg} seconds={DRAW_SECONDS} />}</div>
    </header>
  )
}
