import { ExternalLink } from 'lucide-react'
import { useMemo } from 'react'
import type { LinkSafetyConfig, LinkSafetyModalProps } from 'streamdown'
import { useMe } from '../lib/queries'
import { Confirm } from './Confirm'

/**
 * Whether a link in rendered Markdown goes to Tapas itself, such as an app pi
 * just started. Those open at once, in a new tab; any other address asks first.
 * An app's address (/u/<owner>/...) counts only when it is the person's own
 * app: another person's app on this host runs with the viewer's session.
 */
export function ownAddress(href: string, me: string | undefined): boolean {
  let url: URL
  let path: string
  try {
    url = new URL(href, window.location.href)
    // The gateway routes on the decoded path: /%75/bob/ is bob's app.
    path = decodeURIComponent(url.pathname)
  } catch {
    return false
  }
  if (url.origin !== window.location.origin) return false
  // An escaped slash or a dot segment once decoded is not a plain address.
  if (/%2f|%5c/i.test(url.pathname) || /(^|\/)\.\.?(\/|$)/.test(path)) return false
  if (!path.startsWith('/u/')) return true
  return me !== undefined && path.split('/')[2] === me
}

/** Any other address asks first, in the app's own confirmation, which names where it goes. */
function LinkConfirm({ isOpen, url, onConfirm, onClose, body }: LinkSafetyModalProps & { body: string }) {
  if (!isOpen) return null
  return (
    <Confirm
      title="Open this link?"
      body={body}
      details={<code className="break-all">{url}</code>}
      confirm="Open link"
      icon={ExternalLink}
      busy={false}
      onConfirm={() => {
        onConfirm()
        onClose()
      }}
      onCancel={onClose}
    />
  )
}

/** How links in rendered Markdown open, for the signed-in person; body says who wrote the link. */
export function useLinkSafety(body: string): LinkSafetyConfig {
  const me = useMe().data?.id
  return useMemo(
    () => ({ enabled: true, onLinkCheck: (href: string) => ownAddress(href, me), renderModal: (p: LinkSafetyModalProps) => <LinkConfirm {...p} body={body} /> }),
    [me, body],
  )
}
