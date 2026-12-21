import type { UIMessage } from 'ai'
import { ExternalLink } from 'lucide-react'
import { useMemo } from 'react'
import { Link } from 'react-router'
import type { Workspace } from '../../api'
import { Pill } from '../../components/Pill'
import { useWorkspaces } from '../../lib/queries'
import { CardMark } from '../apps/CardThumb'
import { openLink, pillStatus } from '../apps/status'

// A call that changes something through the API, as the agents' guide writes
// it: javo-api METHOD PATH. A read has no method, or GET.
const WRITE = /\bjavo-api\s+(?:POST|PUT|PATCH)\b/

/**
 * Whether a reply made or changed something through the API: a new app, a
 * new command, a restart. A reply that only read (which apps run) did not.
 */
export function wroteToApi(parts: UIMessage['parts']): boolean {
  return parts.some((p) => {
    if (p.type !== 'dynamic-tool' || p.toolName !== 'bash') return false
    const command = (p.input as { command?: unknown } | undefined)?.command
    return typeof command === 'string' && WRITE.test(command)
  })
}

/**
 * The person's apps an answer links to, in the order it first names each. An
 * app is found by its address in the text, whole: /u/alice/click is not
 * /u/alice/click-counter.
 */
export function linkedApps(answer: string, apps: Workspace[]): Workspace[] {
  const found: { app: Workspace; at: number }[] = []
  for (const app of apps) {
    const address = app.url.replace(/\/+$/, '')
    if (!address) continue
    for (let at = answer.indexOf(address); at >= 0; at = answer.indexOf(address, at + 1)) {
      if (/[A-Za-z0-9_-]/.test(answer[at + address.length] ?? '')) continue
      found.push({ app, at })
      break
    }
  }
  return found.sort((a, b) => a.at - b.at).map((f) => f.app)
}

const escaped = (s: string) => s.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')

/**
 * An answer without its links to the given apps, which their cards stand
 * for: a link alone on its line goes with the line, and one in a sentence
 * leaves its words. So an app is on screen once, as its card.
 */
export function withoutLinks(text: string, apps: Workspace[]): string {
  let out = text
  for (const app of apps) {
    const address = escaped(app.url.replace(/\/+$/, ''))
    if (!address) continue
    // The address as written: with or without a host before it and a slash after.
    const url = `[^\\s()<>]*${address}/?`
    out = out
      .replace(new RegExp(`^[ \\t]*(?:[-*][ \\t]+)?(?:\\[[^\\]\\n]*\\]\\(${url}\\)|<?${url}>?)[ \\t]*[.]?[ \\t]*(?:\\n|$)`, 'gm'), '')
      .replace(new RegExp(`\\[([^\\]\\n]*)\\]\\(${url}\\)`, 'g'), '$1')
  }
  return out.replace(/\n{3,}/g, '\n\n').trim()
}

/**
 * The apps a finished reply made or changed and its answer links to, which
 * get a card each under the answer in place of their link (ReplyApps,
 * withoutLinks). Only for a reply that changed something through the API,
 * so an answer that lists the person's apps stays a list of links. None
 * while pi still writes, when the link is where the card will be.
 */
export function useReplyApps(parts: UIMessage['parts'], answer: string, done: boolean): Workspace[] {
  const all = useWorkspaces().data
  return useMemo(() => (done && all && answer.trim() !== '' && wroteToApi(parts) ? linkedApps(answer, all) : []), [done, all, answer, parts])
}

/**
 * Under a finished answer, last, the apps the reply made or changed, each a
 * card with a button that opens it: what the person asked for, where they
 * do not have to find it in the text.
 *
 * The app is as it is now, not as it was when pi answered: one that failed
 * or stopped since says so, and links to its page in place of Open.
 */
export function ReplyApps({ apps }: { apps: Workspace[] }) {
  if (apps.length === 0) return null
  return (
    <ul className="reply-apps" aria-label="Apps in this reply">
      {apps.map((app) => {
        const href = openLink(app)
        return (
          <li key={app.name} className="reply-app">
            <CardMark kind={app.kind} thumbnail={app.thumbnail} />
            <span className="reply-app-name">{app.displayName}</span>
            <Pill status={pillStatus(app.phase)} />
            {href ? (
              <a className="btn primary sm" href={href} target="_blank" rel="noopener noreferrer" aria-label={`Open ${app.displayName}`}>
                Open
                <ExternalLink size={14} aria-hidden="true" />
              </a>
            ) : (
              <Link className="btn sm" to={`/apps/${app.name}`} aria-label={`View ${app.displayName} in Apps`}>
                View app
              </Link>
            )}
          </li>
        )
      })}
    </ul>
  )
}
