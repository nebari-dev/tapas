import { Link } from 'react-router'
import { brand, shortName } from '../lib/brand'
import { HubMark, type MarkState } from './HubMark'
import { RingMark } from './RingMark'

/**
 * The install's logo, with the dark theme's own when it has one. Without
 * branding it is the ring mark, or the animated Hub mark in `mark`'s state.
 */
export function BrandLogo({ mark }: { mark?: MarkState }) {
  const { logoLight, logoDark } = brand()
  if (!logoLight) return mark ? <HubMark state={mark} /> : <RingMark />
  if (!logoDark) return <img className="brand-logo" src={logoLight} alt="" />
  return (
    <>
      <img className="brand-logo brand-logo-light" src={logoLight} alt="" />
      <img className="brand-logo brand-logo-dark" src={logoDark} alt="" />
    </>
  )
}

/**
 * The sidebar's header: the ring and the short name ("PowerShift"), or the
 * install's own logo, which carries its name, with the name for screen readers.
 * It is a link back to Home.
 */
export function SideBrand() {
  const { name, logoLight, logoDark } = brand()
  return (
    <Link to="/" className="side-brand" title={name}>
      {logoLight ? (
        <>
          <img className={`side-brand-logo${logoDark ? ' brand-logo-light' : ''}`} src={logoLight} alt="" />
          {logoDark && <img className="side-brand-logo brand-logo-dark" src={logoDark} alt="" />}
          <span className="sr-only">{name}</span>
        </>
      ) : (
        <>
          <RingMark className="side-brand-mark" />
          <span className="side-brand-name">{shortName(name)}</span>
        </>
      )}
    </Link>
  )
}

/**
 * The install's short name ("PowerShift") beside its logo, as the sidebar
 * shows it. A custom logo carries the name itself, so then the name is kept
 * for screen readers only and not shown twice.
 */
export function BrandName() {
  const { name, logoLight } = brand()
  return <div className={logoLight ? 'brand-name sr-only' : 'brand-name'}>{shortName(name)}</div>
}
