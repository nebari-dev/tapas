// The parts of an update that Home's New updates and the Activity page both
// draw: its title as a link, its words, and the marks of what it came from.
import { Link } from 'react-router'
import { KindLogo } from '../../components/KindLogo'
import { useRunAgent } from '../jobs/queries'
import { agentSaid, type Update } from './news'
import { ConnectorLogos, JobLogos, PersonMark } from './Sources'

export const KIND_LABEL: Record<Update['kind'], string> = { run: 'Workflow', shared: 'Shared with you', approval: 'Approval', app: 'App', notice: 'Message' }

/** The update's title, linked to where it is handled: in a new tab for an app's own address. */
export function UpdateTitle({ item, className }: { item: Update; className: string }) {
  // A workflow's message with no link is a line to read, not a link to nowhere.
  if (!item.to) return <span className={className}>{item.title}</span>
  return item.external ? (
    <a className={className} href={item.to} target="_blank" rel="noopener">
      {item.title}
    </a>
  ) : (
    <Link className={className} to={item.to}>
      {item.title}
    </Link>
  )
}

/** A workflow run's agent's last words, in place of the run's own line once read. */
function RunWords({ item, className }: { item: Update; className: string }) {
  const agent = useRunAgent(item.job ?? '', item.run ?? '', false)
  const said = agentSaid(agent.data ?? [])
  return <p className={className}>{said || item.body}</p>
}

/** The update's words. A finished run's are its agent's last reply when `read`, so a long list asks for only the first few. */
export function UpdateBody({ item, className, read = true }: { item: Update; className: string; read?: boolean }) {
  if (item.kind === 'run' && read && item.succeeded && !item.hasResult) return <RunWords item={item} className={className} />
  return <p className={className}>{item.body}</p>
}

/** The connectors it used, the agent that asked, and the person it is about. */
export function UpdateMarks({ item }: { item: Update }) {
  return (
    <>
      {item.kind === 'run' && item.job && <JobLogos job={item.job} className="update-logos" />}
      {item.slugs && item.slugs.length > 0 && <ConnectorLogos slugs={item.slugs} className="update-logos" />}
      {item.agentKind && (
        <span className="update-agent" aria-hidden="true">
          <KindLogo kind={item.agentKind} inline />
        </span>
      )}
      {item.person && <PersonMark name={item.person} />}
    </>
  )
}
