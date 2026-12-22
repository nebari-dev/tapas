import type { ComponentProps } from 'react'
import { Streamdown, type Components, type ExtraProps } from 'streamdown'
import type { Plan } from '../../api'
import { useLinkSafety } from '../../components/LinkSafety'
import { visibleLines, visibleText } from '../../lib/visibleText'
import { replyRemarkPlugins } from '../chat/lineBreaks'

type Change = NonNullable<Plan['planned']['changes']>[number]

/**
 * One value a connector call sends, as the card shows it: a short one beside
 * its label, long text formatted the way the service will show it, anything
 * nested as indented JSON. The raw values are under Details.
 */
export interface Field {
  /** The argument's name as sent. */
  key: string
  /** The name in words: issue_number is "Issue number". */
  label: string
  text: string
  kind: 'short' | 'text' | 'code'
  /** The value that names the thing made or changed (a title, a subject): shown first, in bold. */
  lead: boolean
}

// A string longer than this, or of several lines, is text to read, not a value to glance at.
const SHORT = 120

// The arguments that name the thing a call makes or changes.
const LEAD = /^(title|subject|name|summary)$/i

/** An argument's name in words: issue_number and issueNumber are "Issue number". */
export function labelOf(key: string): string {
  const words = key
    .replace(/([a-z0-9])([A-Z])/g, '$1 $2')
    .replace(/[-_]+/g, ' ')
    .trim()
    .toLowerCase()
  return words ? words.charAt(0).toUpperCase() + words.slice(1) : key
}

const scalar = (v: unknown) => typeof v === 'string' || typeof v === 'number' || typeof v === 'boolean'

/** One value in words: text as it is, yes or no, a list of plain values with commas; undefined for anything nested. */
function plain(v: unknown): string | undefined {
  if (typeof v === 'string') return v === '' ? '(empty)' : v
  if (typeof v === 'number') return String(v)
  if (typeof v === 'boolean') return v ? 'Yes' : 'No'
  if (v === null) return 'None'
  if (Array.isArray(v) && v.every(scalar)) return v.length ? v.map(String).join(', ') : 'None'
  return undefined
}

/**
 * The values of a connector call (one change per argument, its value as
 * JSON), for the card: the one that names the thing first, then the short
 * ones, then long text and nested values. Hidden characters show as escapes.
 */
export function fieldsOf(changes: Change[] | null | undefined): Field[] {
  let led = false
  const fields = (changes ?? []).map((c): Field => {
    let v: unknown
    try {
      v = JSON.parse(c.to)
    } catch {
      // Not JSON: shown as it is.
      v = c.to
    }
    const base = { key: c.field, label: visibleText(labelOf(c.field)) }
    const text = plain(v)
    if (text === undefined) return { ...base, text: visibleLines(JSON.stringify(v, null, 2)), kind: 'code', lead: false }
    if (text.includes('\n') || text.length > SHORT) return { ...base, text: visibleLines(text), kind: 'text', lead: false }
    const lead = !led && typeof v === 'string' && v !== '' && LEAD.test(c.field)
    if (lead) led = true
    return { ...base, text: visibleText(text), kind: 'short', lead }
  })
  const rank = (f: Field) => (f.lead ? 0 : f.kind === 'short' ? 1 : 2)
  return fields.map((f, i) => [f, i] as const).sort(([a, i], [b, j]) => rank(a) - rank(b) || i - j).map(([f]) => f)
}

/**
 * A picture in the text is not loaded: the card is read before the person
 * decides, and fetching an address the agent wrote would tell that address
 * so. It shows as its description and where it points.
 */
function Picture({ alt, src }: ComponentProps<'img'> & ExtraProps) {
  return <span className="rq-picture">{`Picture${alt ? `: ${alt}` : ''}${typeof src === 'string' && src ? ` (${src})` : ''}`}</span>
}

const COMPONENTS: Components = { img: Picture }

/** Long text of a call, formatted as the service will show it: Markdown, with line breaks kept. */
export function Formatted({ text }: { text: string }) {
  const links = useLinkSafety('This link is in the text an agent wrote. Check where it goes before you open it in a new tab.')
  return (
    <Streamdown mode="static" className="rq-text" remarkPlugins={replyRemarkPlugins} linkSafety={links} components={COMPONENTS}>
      {text}
    </Streamdown>
  )
}

/** The values a connector call sends, in the card's summary box. */
export function Fields({ fields }: { fields: Field[] }) {
  if (fields.length === 0) return null
  return (
    <dl className="rq-fields" role="group" aria-label="Values sent">
      {fields.map((f) => (
        <div key={f.key} className={f.kind === 'short' ? (f.lead ? 'lead' : undefined) : 'wide'}>
          <dt>{f.label}</dt>
          <dd tabIndex={f.kind === 'short' ? undefined : 0}>{f.kind === 'text' ? <Formatted text={f.text} /> : f.kind === 'code' ? <pre>{f.text}</pre> : f.text}</dd>
        </div>
      ))}
    </dl>
  )
}
