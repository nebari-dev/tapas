// The connectors something uses, by their logos, and the person it is about,
// by their initial. Each names itself on hover and to a screen reader.
import type { ReactNode } from 'react'
import { Avatar } from '../../components/Avatar'
import { ConnectorLogo } from '../../components/KindLogo'
import { useTooltip } from '../../components/Tooltip'
import { useMyConnectors } from '../../lib/queries'
import { useJob } from '../jobs/queries'

/** One mark with its name in a tooltip on hover; the name is read out in its place. */
function Named({ name, children }: { name: string; children: ReactNode }) {
  const tip = useTooltip(name)
  return (
    <li onMouseEnter={tip.handlers.onMouseEnter} onMouseLeave={tip.handlers.onMouseLeave}>
      {children}
      <span className="sr-only">{name}</span>
      {tip.node}
    </li>
  )
}

/** The connectors with these slugs that the person has, by their logos, once each and in order; nothing when none is known. */
export function ConnectorLogos({ slugs, className }: { slugs: string[]; className: string }) {
  const mine = useMyConnectors({ enabled: slugs.length > 0 }).data ?? []
  const used = [...new Set(slugs)].map((slug) => mine.find((c) => c.slug === slug)).filter((c) => c !== undefined)
  if (used.length === 0) return null
  return (
    <ul className={className} aria-label="Uses">
      {used.map((c) => (
        <Named key={c.slug} name={c.name}>
          <ConnectorLogo catalogId={c.catalogId} inline />
        </Named>
      ))}
    </ul>
  )
}

/** The connectors a workflow's approved calls use. */
export function JobLogos({ job, className }: { job: string; className: string }) {
  const calls = useJob(job).data?.connectors?.calls ?? []
  return <ConnectorLogos slugs={calls.map((c) => c.tool.split('__')[0])} className={className} />
}

/** A person by their initial, named on hover. */
export function PersonMark({ name }: { name: string }) {
  return (
    <ul className="update-people" aria-label="With">
      <Named name={name}>
        <span className="update-person">
          <Avatar name={name} />
        </span>
      </Named>
    </ul>
  )
}
