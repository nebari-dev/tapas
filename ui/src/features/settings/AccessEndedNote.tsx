import type { AccessEnded } from '../../api'

/** Why the access may live on at the service after a connection was removed here; nothing when the service ended it. */
function why(ended: AccessEnded, service: string): string | undefined {
  switch (ended.revoke) {
    case 'kept':
      return `Deleted here. ${service} was not asked to end the access: another connected account can be the same one, and would stop too.`
    case 'failed':
      return `Deleted here, but ${service} did not confirm that the access ended.`
    case 'none':
      return `Deleted here. ${service} has no way to end the access from here.`
    case 'skipped':
      return `Deleted here. ${service} was not asked to end the access.`
    default:
      return undefined
  }
}

/** Says, after a connection was removed, when the access may live on at the service, and where to end it. */
export function AccessEndedNote({ ended, service }: { ended: AccessEnded; service: string }) {
  const text = why(ended, service)
  if (!text) return null
  return (
    <span className="small con-status warn" role="status">
      {text}{' '}
      {ended.accessUrl ? (
        <a href={ended.accessUrl} target="_blank" rel="noreferrer">
          End it at {service}
        </a>
      ) : (
        `To end it, remove it in the account at ${service}.`
      )}
    </span>
  )
}
