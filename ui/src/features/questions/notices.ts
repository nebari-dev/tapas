import type { PersonNotice } from '../../api'
import { visibleText } from '../../lib/visibleText'
import type { Update } from '../home/news'

/** What workflows told the person, as lines of the Activity feed: the line itself, and who sent it. */
export function noticeUpdates(notices: PersonNotice[]): Update[] {
  return notices.map((n) => ({
    key: `notice:${n.id}`,
    kind: 'notice',
    at: Date.parse(n.sentAt) || 0,
    title: visibleText(n.text),
    body: n.ownerIsYou ? `From your workflow ${visibleText(n.workflow)}` : `From ${visibleText(n.owner)}'s workflow ${visibleText(n.workflow)}`,
    // A path inside the platform, or none: a notice with no link is a line to read, not a link.
    to: n.link ?? '',
  }))
}
