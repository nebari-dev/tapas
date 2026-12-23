import { ArrowLeft } from 'lucide-react'
import { useEffect, useRef, useState } from 'react'
import { Link, useLocation } from 'react-router'
import { Dialog, DialogContent, DialogTitle } from '@/components/ui/dialog'
import { EmptyState } from '../../components/EmptyState'
import { PartIcon } from '../../components/Section'
import { useDialogMotion } from '../../components/useDialogMotion'
import { SETTINGS, useSettingsPlaces } from './sections'

/** At this width and under, the dialog shows its list or one entry, not both (pages.css). */
const NARROW = '(max-width: 760px)'

/**
 * Settings: a dialog over the page the person was on, with a person's own
 * settings listed at its left, one entry each, and the open one at its
 * right. The address says which is open (/settings/secrets), so a link, the
 * command palette and Back all reach an entry; /settings alone opens the
 * first. On a phone the list shows first and an entry takes its place.
 */
export function SettingsDialog({ onClose }: { onClose: () => void }) {
  const { root, close } = useDialogMotion(onClose)
  const { pathname } = useLocation()
  const { places, pending } = useSettingsPlaces()
  const [, , slug, ...rest] = pathname.replace(/\/+$/, '').split('/')
  // What is open inside the entry: a report under Your feedback.
  const inside = rest.join('/')
  const place = slug ? SETTINGS.find((p) => p.slug === slug) : places[0]
  // An entry this platform does not have is still an address: say so, once it is known.
  const known = !!place && !pending.includes(place.slug)
  const missing = place && !places.includes(place)
  // Phones: the list first when Settings was opened without an entry.
  const [listing, setListing] = useState(slug === undefined)
  const title = useRef<HTMLHeadingElement>(null)
  const nav = useRef<HTMLElement>(null)
  // The link that led there or back is gone with its page: the entry's heading takes the focus.
  const was = useRef({ slug, inside })
  useEffect(() => {
    if (was.current.slug === slug && was.current.inside !== inside) title.current?.focus()
    was.current = { slug, inside }
  }, [slug, inside])
  const narrow = () => window.matchMedia?.(NARROW).matches === true
  return (
    <Dialog {...root} onOpenChange={(open) => !open && close()}>
      <DialogContent
        className={listing ? 'settings-dialog listing' : 'settings-dialog'}
        aria-modal="true"
        // The open entry in the list, not the first one.
        initialFocus={() => nav.current?.querySelector<HTMLElement>('a.active') ?? null}
      >
        <div className="settings-side">
          {/* Names the dialog; the open entry's name is the heading. */}
          <DialogTitle className="settings-title" render={<div />}>
            Settings
          </DialogTitle>
          <nav ref={nav} className="nav settings-nav" aria-label="Settings">
            {places.map((p) => (
              <Link
                key={p.slug}
                to={`/settings/${p.slug}`}
                replace
                className={p === place ? 'active' : undefined}
                aria-current={p === place ? 'page' : undefined}
                onClick={() => {
                  setListing(false)
                  // The list goes away on a phone: the entry's heading takes the focus.
                  if (narrow()) setTimeout(() => title.current?.focus())
                }}
              >
                <PartIcon part={p.icon} size={16} />
                <span className="lbl">{p.label}</span>
              </Link>
            ))}
          </nav>
        </div>
        {place && (
          <div className="settings-pane">
            <div className="settings-pane-head">
              <button
                type="button"
                className="icon-btn settings-back"
                aria-label="All settings"
                onClick={() => {
                  setListing(true)
                  setTimeout(() => nav.current?.querySelector<HTMLElement>('a.active')?.focus())
                }}
              >
                <ArrowLeft size={16} aria-hidden="true" />
              </button>
              <h2 ref={title} tabIndex={-1} className="settings-pane-title">
                {place.label}
              </h2>
            </div>
            {/* Keyed by the entry and what is open in it, so each fades in (motion.css) and starts at its top. */}
            <div key={`${place.slug}/${inside}`} className="settings-pane-body page-panel">
              {missing && known && place.off ? <EmptyState title={place.off.title} body={place.off.body} /> : place.element}
            </div>
          </div>
        )}
      </DialogContent>
    </Dialog>
  )
}
