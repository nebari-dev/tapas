import mark from '../assets/brand/mark-light.svg'
import markDark from '../assets/brand/mark-dark.svg'

/**
 * The PowerShift mark: the two-color "P" on light grounds, the white one on
 * dark grounds. Only the current theme's drawing shows.
 */
export function BrandMark({ className = 'brand-mark' }: { className?: string }) {
  return (
    <>
      <img className={`${className} brand-logo-light`} src={mark} alt="" />
      <img className={`${className} brand-logo-dark`} src={markDark} alt="" />
    </>
  )
}
