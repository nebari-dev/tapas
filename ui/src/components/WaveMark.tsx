import inner from '../assets/home/wave-inner.svg?raw'
import outer from '../assets/home/wave-outer.svg?raw'

/** Thinking runs a current round the rings, done leaves them still, idle rests them. */
export type MarkState = 'idle' | 'thinking' | 'done'

// A path one unit long lets one dash pattern run round either ring, whatever its length.
const unit = (svg: string) => svg.replace('<path ', '<path pathLength="1" ')
const OUTER = unit(outer)
const INNER = unit(inner)

/** The two rings, one inside the other. The markup is our own files. */
function Rings() {
  return (
    <>
      <span className="wave-ring wave-outer" dangerouslySetInnerHTML={{ __html: OUTER }} />
      <span className="wave-ring wave-inner" dangerouslySetInnerHTML={{ __html: INNER }} />
    </>
  )
}

/**
 * The waveform ring from the design: two wavy rings, one inside the other.
 * Home draws it round today (`draw` paints it in once). In the chat it is the
 * agent's mark beside its words: while the agent works a current runs round
 * both rings, in opposite ways, and when it is done the rings are still.
 * components.css places and colors it, motion.css moves it, and a person who
 * asks for less motion gets the still rings.
 */
export function WaveMark({ className = 'wave-mark', state = 'done', draw = false }: { className?: string; state?: MarkState; draw?: boolean }) {
  return (
    <span className={draw ? `${className} wave-draw` : className} data-state={state} aria-hidden="true">
      <Rings />
      {state === 'thinking' && (
        <span className="wave-current">
          <Rings />
        </span>
      )}
    </span>
  )
}
