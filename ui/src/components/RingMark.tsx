import ring from '../assets/brand/ring.webp'
import ringDark from '../assets/brand/ring-dark.webp'

/**
 * The brushed ring mark from the PowerShift V1 design (256px here).
 * The dark theme has its own drawing, in lighter strokes that read on dark grounds.
 */
export function RingMark({ className = 'brand-mark' }: { className?: string }) {
  return (
    <>
      <img className={`${className} brand-logo-light`} src={ring} alt="" />
      <img className={`${className} brand-logo-dark`} src={ringDark} alt="" />
    </>
  )
}
