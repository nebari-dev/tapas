import { ExternalLink } from 'lucide-react'
import { useMemo, type ComponentProps } from 'react'
import { defaultComponents, type Components } from 'streamdown'
import type { Workspace } from '../../api'
import { useWorkspaces } from '../../lib/queries'

/** An address as one string to compare: whole, with no slash at its end. */
function whole(href: string): string | undefined {
  try {
    return new URL(href, window.location.href).href.replace(/\/+$/, '')
  } catch {
    return undefined
  }
}

/** Whether a link goes to one of the person's apps itself: its address, not a page under it. */
export function isAppLink(href: string | undefined, apps: Pick<Workspace, 'url'>[]): boolean {
  const to = href && whole(href)
  return !!to && apps.some((app) => app.url !== '' && whole(app.url) === to)
}

const Anchor = defaultComponents.a as (props: ComponentProps<'a'>) => React.ReactNode

/**
 * How a reply draws its links: one to an app of the person's is a button,
 * with the mark of a link that opens a new tab, so the app pi just made is
 * the thing to click and not a word in a sentence. It is the reply's own
 * link, drawn once, and opens as any link does (ChatSession's useLinks).
 * Every other link is drawn as before.
 *
 * The result changes only when the person's apps do, so a reply is drawn
 * again only then.
 */
export function useAppLinks(): Components {
  const apps = useWorkspaces().data
  const urls = (apps ?? []).map((a) => a.url).sort().join('\n')
  return useMemo(() => {
    const list = urls.split('\n').map((url) => ({ url }))
    return {
      a: ({ children, className, ...props }: ComponentProps<'a'>) =>
        isAppLink(props.href, list) ? (
          <Anchor {...props} className="app-link">
            {children}
            <ExternalLink size={14} aria-hidden="true" />
          </Anchor>
        ) : (
          <Anchor {...props} className={className}>
            {children}
          </Anchor>
        ),
    }
  }, [urls])
}
