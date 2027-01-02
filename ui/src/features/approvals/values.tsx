import type { Plan } from '../../api'
import { useFirstRows } from '../../components/FirstRows'
import { visibleLines, visibleText } from '../../lib/visibleText'

type Change = NonNullable<Plan['planned']['changes']>[number]

/**
 * One value a connector call sends, as the card shows it: a short one beside
 * its label, long text across the card. Both are plain text with every
 * character as it is sent: drawn as Markdown, a comment would be gone and a
 * link would not say where it goes.
 */
export interface Field {
  /** Where the value is, as the server names it: issue_labels › #1. */
  key: string
  /** The key to show, as it is: two names that read the same in words (send_to, sendTo) are two. */
  label: string
  text: string
  kind: 'short' | 'text'
  /** The value that names the thing made or changed (a title, a subject): shown first, in bold. */
  lead: boolean
}

// A string longer than this, or of several lines, is text to read, not a value to glance at.
const SHORT = 120

// The arguments that name the thing a call makes or changes.
const LEAD = /^(title|subject|name|summary)$/i

/**
 * The values of a connector call (one change per value, laid out by the
 * server as they are sent), for the card: the one that names the thing
 * first, then the short ones, then long text. Hidden characters show as
 * escapes.
 */
export function fieldsOf(changes: Change[] | null | undefined): Field[] {
  let led = false
  const fields = (changes ?? []).map((c): Field => {
    // Windows line endings are line breaks to read; what is sent keeps them.
    const text = c.to.replaceAll('\r\n', '\n')
    const base = { key: c.field, label: visibleText(c.field) }
    if (text.includes('\n') || text.length > SHORT) return { ...base, text: visibleLines(text), kind: 'text', lead: false }
    const lead = !led && text !== '' && LEAD.test(c.field)
    if (lead) led = true
    return { ...base, text: visibleText(text), kind: 'short', lead }
  })
  const rank = (f: Field) => (f.lead ? 0 : f.kind === 'short' ? 1 : 2)
  return fields.map((f, i) => [f, i] as const).sort(([a, i], [b, j]) => rank(a) - rank(b) || i - j).map(([f]) => f)
}

/** How much there is of a text too long for its box, which scrolls; empty for one that fits. */
function extent(text: string): string {
  const lines = text.split('\n').length
  if (lines <= 12 && text.length <= 800) return ''
  return `, ${lines > 1 ? `${lines} lines` : `${text.length} characters`}: scroll to read all of it`
}

/** The values a connector call sends, in the card's summary box. onAll as for useFirstRows. */
export function Fields({ fields, onAll }: { fields: Field[]; onAll?: () => void }) {
  const { first, more } = useFirstRows(fields, onAll)
  if (fields.length === 0) return null
  return (
    <>
      <dl className="rq-fields" role="group" aria-label="Values sent">
        {first.map((f) => (
          <div key={f.key} className={f.kind === 'short' ? (f.lead ? 'lead' : undefined) : 'wide'}>
            <dt>
              {f.label}
              {f.kind === 'text' && extent(f.text)}
            </dt>
            <dd className="rq-value" tabIndex={f.kind === 'short' ? undefined : 0}>
              {f.text}
            </dd>
          </div>
        ))}
      </dl>
      {more}
    </>
  )
}
