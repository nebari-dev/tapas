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
import { heroDate, heroScene, heroSummary, SCENE_NAMES, type Scene } from './scene'
import { useUpdates } from './Updates'

/** The illustrations, each loaded only when it is the one to show. */
const ART = import.meta.glob<string>('../../assets/home/*.svg', { query: '?raw', import: 'default' })

/** How long an illustration takes to paint in, as in the design's prototype. */
const DRAW_SECONDS = 3.9

const clock = (d: Date) => d.toLocaleTimeString(undefined, { hour: 'numeric', minute: '2-digit' })

/** The drawing of `name`, once it has loaded; nothing until then, or for a file that is missing. */
function useArt(name: string, wanted = true): string | undefined {
  const [art, setArt] = useState<{ name: string; svg: string }>()
  useEffect(() => {
    let live = true
    if (!wanted) return
    ART[`../../assets/home/${name}.svg`]?.().then(
      (svg) => live && setArt({ name, svg }),
      () => undefined,
    )
    return () => {
      live = false
    }
  }, [name, wanted])
  return wanted && art?.name === name ? art.svg : undefined
}

/** What waits on the person and what runs next, in a sentence; nothing while the lists load. */
function useSummary(now: Date): string | undefined {
  const jobs = useJobs().data
  const updates = useUpdates()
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

/** What the header shows beside the greeting. */
export type HeroGraphic = 'auto' | 'scene' | 'image' | 'none'

/** An image of the person's own, from their home folder; nothing when it does not load. */
function HeroImage({ path, fit }: { path: string; fit: string }) {
  const [failed, setFailed] = useState<string>()
  if (!path.trim() || failed === path) return null
  return (
    <div className="hero-art image">
      <img src={`/api/files/raw?path=${encodeURIComponent(path.trim().replace(/^~?\//, ''))}`} alt="" decoding="async" style={fit === 'contain' ? { objectFit: 'contain' } : undefined} onError={() => setFailed(path)} />
    </div>
  )
}

/**
 * graphic says what shows beside the greeting: the drawing for the time of
 * day and the weekday (auto), the drawing named by scene whatever the time, an
 * image from the person's home folder (its path), or nothing. animate false
 * shows a drawing as drawn, with nothing painting in and no rise of the
 * greeting.
 */
export function Hero({
  now,
  animate = true,
  graphic = 'auto',
  scene: chosen,
  image = '',
  date = true,
  summary: line = true,
  greeting: words = '',
  name = true,
  fit = 'cover',
}: {
  now: Date
  animate?: boolean
  graphic?: HeroGraphic
  scene?: string
  image?: string
  /** Whether the date shows over the greeting. */
  date?: boolean
  /** Whether the line on the day shows under it. */
  summary?: boolean
  /** The person's own greeting; empty for one by the time of day. */
  greeting?: string
  /** Whether the person's first name follows the greeting. */
  name?: boolean
  /** How the person's image fills its space: cover or contain. */
  fit?: string
}) {
  const first = useMe().data?.displayName?.split(' ')[0]
  const { time, scene: timed } = heroScene(now)
  const scene = graphic === 'scene' && (SCENE_NAMES as readonly string[]).includes(chosen ?? '') ? (chosen as Scene) : timed
  const drawn = graphic === 'auto' || graphic === 'scene'
  const svg = useArt(`${scene}-${useDark() ? 'dark' : 'light'}`, drawn)
  const summary = useSummary(now)
  return (
    <header className={`hero${animate ? '' : ' still'}${graphic === 'none' ? ' no-art' : ''}`} data-time={time} data-scene={drawn ? scene : undefined}>
      <div className="hero-text">
        {date && (
          <time className="hero-date" dateTime={`${now.getFullYear()}-${String(now.getMonth() + 1).padStart(2, '0')}-${String(now.getDate()).padStart(2, '0')}`}>
            {heroDate(now)}
          </time>
        )}
        <h1 className="hero-title">
          <span className="hero-greet">{words.trim() || greeting(now)}</span>
          {name && first && (
            <>
              {' '}
              <span className="hero-name">{first}</span>
            </>
          )}
        </h1>
        {line && <p className="hero-summary">{summary}</p>}
      </div>
      {drawn && <div className="hero-art">{svg && <Brushed key={scene} svg={svg} seconds={animate ? DRAW_SECONDS : 0} />}</div>}
      {graphic === 'image' && <HeroImage path={image} fit={fit} />}
    </header>
  )
}
