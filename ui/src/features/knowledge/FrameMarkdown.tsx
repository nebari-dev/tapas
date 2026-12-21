// A Frame's Markdown, rendered by the chat's renderer (Streamdown). A Frame
// is written by people in the organization and read here as reference, so
// nothing in it runs: Streamdown drops scripts, handlers, frames and forms,
// a link to another site asks first, and a picture is not loaded, since
// fetching an address in the text would tell that address the person read it.
import type { ComponentProps } from 'react'
import { Streamdown, type Components, type ExtraProps } from 'streamdown'
import { useLinkSafety } from '../../components/LinkSafety'
import { tapasCode } from '../chat/highlight'

const PLUGINS = { code: tapasCode }

/** A picture in the Frame, shown as its description and where it points. */
function Picture({ alt, src }: ComponentProps<'img'> & ExtraProps) {
  return <span className="rq-picture">{`Picture${alt ? `: ${alt}` : ''}${typeof src === 'string' && src ? ` (${src})` : ''}`}</span>
}

const COMPONENTS: Components = { img: Picture }

/** One Frame's Markdown, rendered, labeled with its name. */
export function FrameMarkdown({ name, text }: { name: string; text: string }) {
  const links = useLinkSafety('This link is in a Frame. Check where it goes before you open it in a new tab.')
  return (
    <article className="fv-md fr-md" aria-label={name}>
      <Streamdown mode="static" plugins={PLUGINS} linkSafety={links} components={COMPONENTS}>
        {text}
      </Streamdown>
    </article>
  )
}
