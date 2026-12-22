// A Markdown file of the home, rendered by the chat's renderer (Streamdown)
// with the Tapas code highlighter. The file may have been written by an agent
// or copied from somewhere else, so nothing in it runs here: Streamdown drops
// scripts, handlers, frames and forms, a link to another site asks first, and
// pictures load only from the home.
import { useMemo, type ComponentProps, type ReactNode } from 'react'
import { Link } from 'react-router'
import { defaultComponents, defaultRehypePlugins, Streamdown, type Components, type ExtraProps } from 'streamdown'
import { useLinkSafety } from '../../components/LinkSafety'
import { tapasCode } from '../chat/highlight'
import { markdownUrl } from './markdownLinks'

const PLUGINS = { code: tapasCode }

/** An element of the parsed file, and the steps Streamdown runs over them, in its own types. */
type Element = NonNullable<ExtraProps['node']>
type Steps = NonNullable<ComponentProps<typeof Streamdown>['rehypePlugins']>

/** Points every address of the tree at where it goes for a file in dir (markdownUrl). */
function homeAddresses(dir: string) {
  const walk = (node: Pick<Element, 'children'>) => {
    for (const child of node.children) {
      if (child.type !== 'element') continue
      const p = child.properties
      for (const key of ['href', 'src']) if (typeof p[key] === 'string') p[key] = markdownUrl(p[key], key, dir)
      // A second list of pictures the browser may fetch instead of src.
      delete p.srcSet
      walk(child)
    }
  }
  return () => walk
}

/**
 * Streamdown's own steps (raw HTML read, then cleaned of everything but plain
 * formatting), with the file's addresses resolved before the last step checks
 * them. That step refuses a relative address unless it knows the site, so it
 * is told: by then every relative address is one of Tapas's own pages.
 */
function rehypeFor(dir: string): Steps {
  const { raw, sanitize, undoubleClobberPrefix, harden } = defaultRehypePlugins
  const [hardenUrls, options] = harden as [Steps[number], object]
  return [raw, sanitize, undoubleClobberPrefix, homeAddresses(dir), [hardenUrls, { ...options, defaultOrigin: window.location.origin }] as Steps[number]]
}

/** The address within Tapas of a page of the file browser or the file view, which a link opens in this tab; else null. */
function inFiles(href: string): string | null {
  try {
    const url = new URL(href, window.location.origin)
    const own = url.origin === window.location.origin && (url.pathname === '/files' || url.pathname === '/files/view')
    return own ? url.pathname + url.search : null
  } catch {
    return null
  }
}

/** A link to a file or folder of the home opens here; any other is Streamdown's, which opens a new tab and may ask first. */
function FileLink({ href, children, node, ...rest }: ComponentProps<'a'> & ExtraProps) {
  const to = href ? inFiles(href) : null
  if (to)
    return (
      <Link to={to} className="wrap-anywhere font-medium text-primary underline" data-streamdown="link">
        {children}
      </Link>
    )
  const Other = defaultComponents.a as (p: ComponentProps<'a'> & ExtraProps) => ReactNode
  return (
    <Other href={href} node={node} {...rest}>
      {children}
    </Other>
  )
}

const COMPONENTS: Components = { a: FileLink }

/** The text of a Markdown file, rendered; dir is the file's folder, which its relative links and pictures start from. */
export function MarkdownView({ name, text, dir }: { name: string; text: string; dir: string }) {
  const links = useLinkSafety('This link is in the file. Check where it goes before you open it in a new tab.')
  const rehype = useMemo(() => rehypeFor(dir), [dir])
  return (
    <article className="fv-md" aria-label={name}>
      <Streamdown mode="static" plugins={PLUGINS} linkSafety={links} rehypePlugins={rehype} components={COMPONENTS}>
        {text}
      </Streamdown>
    </article>
  )
}
