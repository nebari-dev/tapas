import { Link } from 'react-router'
import type { Template } from '../../api'
import { KindLogo } from '../../components/KindLogo'

/** Kinds shown first, in this order; every other kind follows by display name. */
const POPULAR_KINDS = ['jupyterlab', 'streamlit', 'panel', 'dash', 'gradio', 'voila']

/** Templates in POPULAR_KINDS order, then the rest by display name. */
export function popularFirst(templates: Template[]): Template[] {
  const rank = (t: Template) => {
    const i = POPULAR_KINDS.indexOf(t.kind)
    return i < 0 ? POPULAR_KINDS.length : i
  }
  return [...templates].sort((a, b) => rank(a) - rank(b) || a.displayName.localeCompare(b.displayName))
}

/** The templates that ship a sample and are not hidden, popular kinds first. */
export const appSamples = (templates: Template[]): Template[] => popularFirst(templates.filter((t) => t.sample && !t.hidden))

/**
 * One template's sample on the Apps page's Discover tab. It opens New app with
 * that template, its sample (for an image template, the sample's image, port
 * and command) and a default name filled in, so Create is the only other
 * click. Nothing is made until then.
 */
export function AppSampleCard({ template: t }: { template: Template }) {
  return (
    <li className="wf-card app-sample" data-template={t.name}>
      <KindLogo kind={t.kind} />
      <h3>
        <Link to={`/apps/new?template=${encodeURIComponent(t.name)}${t.userImage ? '&sample=1' : ''}`} aria-label={`${t.displayName} sample: ${t.sample?.title}`}>
          {t.displayName}
        </Link>
      </h3>
      <p className="wf-body">{t.sample?.title}</p>
    </li>
  )
}
