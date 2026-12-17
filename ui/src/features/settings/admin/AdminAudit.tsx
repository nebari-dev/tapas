import { useCombobox } from 'downshift'
import { ChevronRight } from 'lucide-react'
import { Fragment, useEffect, useId, useMemo, useState, type FocusEvent, type KeyboardEvent, type ReactNode } from 'react'
import type { AuditLogEvent, DirectoryPerson } from '../../../api'
import { Banner } from '../../../components/Banner'
import { Button } from '../../../components/Button'
import { Card } from '../../../components/Card'
import { EmptyState } from '../../../components/EmptyState'
import { Segmented } from '../../../components/Segmented'
import { ApiError, problemText } from '../../../lib/http'
import { useDirectory, useMe, useServerInfo } from '../../../lib/queries'
import { SettingsPage } from '../SettingsPage'
import { useAuditEvents, useIsAdmin, type AuditQuery } from './queries'

/** What the filters hold as the person typed them: From and To are calendar days (YYYY-MM-DD). */
export interface Filters {
  action: string
  person: string
  objectKind: string
  objectId: string
  result: '' | 'allowed' | 'refused'
  from: string
  to: string
}

const NO_FILTERS: Filters = { action: '', person: '', objectKind: '', objectId: '', result: '', from: '', to: '' }

const hasFilters = (f: Filters) => Object.values(f).some(Boolean)

/** The start of a calendar day in the reader's own time zone. The next day is found by the calendar, not by adding 24 hours, which a clock change makes 23 or 25. */
function startOfDay(day: string, plus = 0): Date | undefined {
  const m = /^(\d{4})-(\d{2})-(\d{2})$/.exec(day)
  if (!m) return undefined
  return new Date(Number(m[1]), Number(m[2]) - 1, Number(m[3]) + plus)
}

/** From later than To is no range. Calendar days of one format compare as text. */
const rangeError = (f: Filters) => (f.from && f.to && f.from > f.to ? 'From is later than To. Choose a From that is not after To.' : '')

/** The filters as the API takes them: To is exclusive, so it is the start of the day after the chosen one. */
function queryOf(f: Filters): AuditQuery {
  return {
    action: f.action,
    person: f.person,
    objectKind: f.objectKind,
    objectId: f.objectId,
    result: f.result,
    from: startOfDay(f.from)?.toISOString() ?? '',
    to: startOfDay(f.to, 1)?.toISOString() ?? '',
  }
}

/** A text filter. It matches exactly, so it takes effect on Enter or on leaving the field, not per keystroke. */
function TextFilter({ label, value, onCommit, placeholder, hint }: { label: string; value: string; onCommit: (v: string) => void; placeholder?: string; hint?: string }) {
  const id = useId()
  const [draft, setDraft] = useState(value)
  useEffect(() => setDraft(value), [value])
  const commit = () => {
    const v = draft.trim()
    if (v !== value) onCommit(v)
  }
  return (
    <div className="field">
      <label htmlFor={id}>{label}</label>
      <input
        id={id}
        className="input mono"
        value={draft}
        placeholder={placeholder}
        autoComplete="off"
        spellCheck={false}
        maxLength={128}
        aria-describedby={hint ? `${id}-hint` : undefined}
        onChange={(e) => setDraft(e.target.value)}
        onBlur={commit}
        onKeyDown={(e) => e.key === 'Enter' && commit()}
      />
      {hint && (
        <span id={`${id}-hint`} className="hint">
          {hint}
        </span>
      )}
    </div>
  )
}

/**
 * The person filter: searches the directory, and also takes a name it does not return (a person who has left). Groups are not offered.
 *
 * The box always shows the applied filter after Enter, Tab, a pick, Escape or Clear filters. Downshift
 * keeps the box itself (so it is never behind what was typed) and, with selectedItem the applied person,
 * sets it to that person's name whenever the filter changes (downshift.esm.mjs, useControlledReducer,
 * 9.4.0). Enter and leaving the field read the input element, not state.
 */
function PersonFilter({ value, onCommit }: { value: string; onCommit: (v: string) => void }) {
  // What the directory is searched for: it may lag the box, which only delays the list.
  const [query, setQuery] = useState(value)
  const dir = useDirectory(query)
  const people = dir.data?.people
  const selected = useMemo<DirectoryPerson | null>(() => (value ? (people?.find((p) => p.id === value) ?? { id: value, displayName: '', email: '' }) : null), [value, people])
  const { isOpen, getInputProps, getMenuProps, getItemProps, getLabelProps, highlightedIndex, setInputValue, closeMenu } = useCombobox<DirectoryPerson>({
    items: people ?? [],
    selectedItem: selected,
    itemToKey: (p) => p?.id ?? null,
    itemToString: (p) => p?.id ?? '',
    initialInputValue: value,
    onInputValueChange: ({ inputValue }) => setQuery(inputValue ?? ''),
    onSelectedItemChange: ({ selectedItem }) => {
      if (selectedItem) onCommit(selectedItem.id)
    },
  })
  /** Apply what is in the box, and show it as applied (trimmed). */
  const commit = (el: HTMLInputElement) => {
    const v = el.value.trim()
    if (v !== value) onCommit(v)
    setInputValue(v)
  }
  const hint = useId()
  return (
    <div className="field combo aud-person">
      <label {...getLabelProps()}>Person</label>
      <input
        {...getInputProps({
          'aria-describedby': hint,
          // With a highlighted person, Enter and leaving pick them (downshift); otherwise the typed text is the filter.
          onBlur: (e: FocusEvent<HTMLInputElement>) => highlightedIndex < 0 && commit(e.currentTarget),
          onKeyDown: (e: KeyboardEvent<HTMLInputElement>) => {
            if (e.key === 'Enter' && highlightedIndex < 0) commit(e.currentTarget)
            if (e.key === 'Escape') {
              // Downshift would empty the box and the selection; the filter stays, so the box goes back to it.
              ;(e as unknown as { preventDownshiftDefault: boolean }).preventDownshiftDefault = true
              closeMenu()
              setInputValue(value)
            }
          },
        })}
        className="input mono"
        placeholder="Name or email"
        autoComplete="off"
        spellCheck={false}
        maxLength={128}
      />
      <span id={hint} className="hint">
        Pick a person, or press Enter to use exactly what you typed, such as the name of someone who has left.
      </span>
      <ul {...getMenuProps()} className="picker-menu" hidden={!isOpen || !people?.length}>
        {isOpen &&
          people?.map((p, index) => (
            <li key={p.id} {...getItemProps({ item: p, index })} className={highlightedIndex === index ? 'on' : ''}>
              <span>{p.displayName || p.id}</span>
              <span className="faint small">{p.id === p.displayName ? p.email : `${p.id} ${p.email}`.trim()}</span>
            </li>
          ))}
      </ul>
    </div>
  )
}

/** A calendar day, in the reader's own time zone. */
function DayFilter({ label, value, onChange, invalid, describedBy }: { label: string; value: string; onChange: (v: string) => void; invalid: boolean; describedBy?: string }) {
  const id = useId()
  return (
    <div className="field">
      <label htmlFor={id}>{label}</label>
      <input id={id} type="date" className={`input${invalid ? ' err' : ''}`} value={value} aria-invalid={invalid ? true : undefined} aria-describedby={describedBy} onChange={(e) => onChange(e.target.value)} />
    </div>
  )
}

const RESULTS = [
  { value: 'any', label: 'All' },
  { value: 'allowed', label: 'Allowed' },
  { value: 'refused', label: 'Refused' },
] as const

/** The filters over the events. Changing one starts again from the newest events. */
export function AuditFilters({ value, onChange }: { value: Filters; onChange: (f: Filters) => void }) {
  const set = (k: keyof Filters) => (v: string) => onChange({ ...value, [k]: v })
  const error = rangeError(value)
  const errId = useId()
  return (
    <Card className="pad">
      <form className="aud-filters" aria-label="Filters" onSubmit={(e) => e.preventDefault()}>
        <TextFilter label="Action" value={value.action} onCommit={set('action')} placeholder="app.create" hint="Matches exactly, such as app.create. Press Enter to apply." />
        <PersonFilter value={value.person} onCommit={set('person')} />
        <TextFilter label="Object kind" value={value.objectKind} onCommit={set('objectKind')} placeholder="app" hint="Matches exactly, in lowercase, such as app or job." />
        <TextFilter label="Object ID" value={value.objectId} onCommit={set('objectId')} hint="Matches exactly." />
        <div className="field">
          <span className="field-label" aria-hidden="true">
            Result
          </span>
          <Segmented label="Result" value={value.result || 'any'} options={[...RESULTS]} onChange={(v) => onChange({ ...value, result: v === 'any' ? '' : v })} />
        </div>
        <div className="aud-dates">
          <DayFilter label="From" value={value.from} onChange={set('from')} invalid={!!error} describedBy={error ? errId : undefined} />
          <DayFilter label="To" value={value.to} onChange={set('to')} invalid={!!error} describedBy={error ? errId : undefined} />
        </div>
        {error && (
          <span id={errId} className="errmsg aud-range" role="alert">
            {error}
          </span>
        )}
        {hasFilters(value) && (
          <div className="aud-clear">
            <Button variant="ghost" size="sm" onClick={() => onChange(NO_FILTERS)}>
              Clear filters
            </Button>
          </div>
        )}
      </form>
    </Card>
  )
}

/** What a person reads of an object: its name, else its ID, else its kind. */
const objectLabel = (o: AuditLogEvent['object']) => o.name || o.id || o.kind

const when = (at: string, long = false) => {
  const d = new Date(at)
  if (Number.isNaN(d.getTime())) return at
  return new Intl.DateTimeFormat(undefined, long ? { year: 'numeric', month: 'short', day: 'numeric', hour: '2-digit', minute: '2-digit', second: '2-digit', timeZoneName: 'short' } : { dateStyle: 'medium', timeStyle: 'short' }).format(d)
}

function who(e: AuditLogEvent): string {
  switch (e.actor.kind) {
    case 'system':
      return e.actor.component || 'System'
    case 'app':
      return e.actor.name ? `${e.actor.name} (an app)` : 'An app'
    default:
      return e.actor.name || e.actor.subject || 'Unknown person'
  }
}

/** How it was done: only what the event says. */
function how(e: AuditLogEvent): ReactNode {
  switch (e.via.kind) {
    case 'session':
      return 'Browser session'
    case 'token':
      return (
        <>
          API token{e.via.tokenId && ' '}
          {e.via.tokenId && <span className="mono">{e.via.tokenId}</span>}
        </>
      )
    case 'system':
      return 'System component'
    case 'trusted':
      return 'Trusted agent, acting without asking'
    default:
      return undefined
  }
}

/** One event: a line, and a button that opens what else is known about it. */
export function AuditRow({ event: e }: { event: AuditLogEvent }) {
  const [open, setOpen] = useState(false)
  const id = useId()
  const label = objectLabel(e.object)
  const rows: [string, ReactNode][] = [
    ['Who', who(e)],
    ['Subject', e.actor.subject],
    ['How', how(e)],
    ['Object', `${e.object.kind}${label !== e.object.kind ? ` ${label}` : ''}`],
    ['Object ID', e.object.name ? e.object.id : undefined],
    ['Owner', e.object.ownerName],
    ['Owner subject', e.object.ownerSubject],
    ['Result', e.result === 'refused' ? 'Refused' : 'Allowed'],
    [
      'Exact time',
      <>
        {when(e.at, true)} <time dateTime={e.at} className="mono faint small">{e.at}</time>
      </>,
    ],
    ['Event', <span className="mono">{e.id}</span>],
  ]
  return (
    <Fragment>
      <tr className={open ? 'aud-row open' : 'aud-row'}>
        <td className="aud-x">
          <button type="button" className="aud-toggle" aria-expanded={open} aria-controls={open ? id : undefined} aria-label={`${open ? 'Hide' : 'Show'} details of ${e.action}`} onClick={() => setOpen(!open)}>
            <ChevronRight size={15} aria-hidden="true" className={`more-chevron${open ? ' open' : ''}`} />
          </button>
        </td>
        <td className="aud-when">{when(e.at)}</td>
        <td className="aud-break">{who(e)}</td>
        <td className="mono aud-keep">{e.action}</td>
        <td className="aud-break">
          {label !== e.object.kind && <span className="faint small">{e.object.kind} </span>}
          <span>{label}</span>
        </td>
        <td className="aud-keep">
          <span className={e.result === 'refused' ? 'chip err' : 'chip ok'}>{e.result === 'refused' ? 'Refused' : 'Allowed'}</span>
        </td>
      </tr>
      {open && (
        <tr className="aud-detail">
          <td colSpan={6}>
            <div id={id} className="aud-box" role="region" aria-label={`Details of ${e.action}`}>
              <dl className="aud-facts">
                {rows
                  .filter(([, v]) => v)
                  .map(([k, v]) => (
                    <div key={k}>
                      <dt>{k}</dt>
                      <dd>{v}</dd>
                    </div>
                  ))}
              </dl>
            </div>
          </td>
        </tr>
      )}
    </Fragment>
  )
}

/** The events so far, and the way to older ones: onMore is given while there are older events. */
export function AuditTable({ items, onMore, loadingMore }: { items: AuditLogEvent[]; onMore?: () => void; loadingMore?: boolean }) {
  return (
    <>
      <div className="card atable-wrap">
        <table className="atable" aria-label="Audit events">
          <thead>
            <tr>
              <th scope="col">
                <span className="sr-only">Details</span>
              </th>
              <th scope="col">When</th>
              <th scope="col">Who</th>
              <th scope="col">Action</th>
              <th scope="col">Object</th>
              <th scope="col">Result</th>
            </tr>
          </thead>
          <tbody>
            {items.map((e) => (
              <AuditRow key={e.id} event={e} />
            ))}
          </tbody>
        </table>
      </div>
      {onMore && (
        <div className="aud-more">
          <Button onClick={onMore} disabled={loadingMore}>
            {loadingMore ? 'Loading more' : 'Show more'}
          </Button>
        </div>
      )}
    </>
  )
}

/** Why there are no events to show: the page is off, the reader may not see it, or they could not be read. */
export function AuditNotice({ kind, message, onRetry }: { kind: 'off' | 'refused' | 'error'; message?: string; onRetry?: () => void }) {
  if (kind === 'off') {
    return (
      <Banner tone="info" title="The audit page is off">
        An admin turns it on with <code>config.audit.page.enabled: true</code>.
      </Banner>
    )
  }
  return (
    <Banner
      tone="err"
      title={kind === 'refused' ? 'Not allowed' : 'The events could not be loaded'}
      actions={
        onRetry && (
          <Button size="sm" onClick={onRetry}>
            Try again
          </Button>
        )
      }
    >
      {message}
    </Banner>
  )
}

function Events() {
  const [filters, setFilters] = useState<Filters>(NO_FILTERS)
  const bad = rangeError(filters)
  const q = useAuditEvents(queryOf(filters), !bad)
  const items = q.data?.pages.flatMap((p) => p.items ?? [])
  let body: ReactNode
  if (bad) body = null
  else if (q.isError && !q.data) {
    const err = q.error
    body = <AuditNotice kind={err instanceof ApiError && err.status === 403 ? 'refused' : 'error'} message={problemText(err)} onRetry={() => void q.refetch()} />
  } else if (!items) body = <div className="muted">Loading events</div>
  else if (items.length === 0 && !q.hasNextPage) {
    body = hasFilters(filters) ? (
      <EmptyState title="No events match these filters" body="Check the spelling: filters match exactly. Or widen the dates, or clear a filter." />
    ) : (
      <EmptyState title="No events yet" body="Tapas writes an event when someone changes something. They show here, newest first." />
    )
  } else {
    body = (
      <>
        {items.length > 0 && <AuditTable items={items} onMore={q.hasNextPage && !q.isFetchNextPageError ? () => void q.fetchNextPage() : undefined} loadingMore={q.isFetchingNextPage} />}
        {items.length === 0 && q.hasNextPage && !q.isFetchNextPageError && (
          <div className="aud-more">
            <Button onClick={() => void q.fetchNextPage()} disabled={q.isFetchingNextPage}>
              {q.isFetchingNextPage ? 'Loading more' : 'Show more'}
            </Button>
          </div>
        )}
        {q.isFetchNextPageError && <AuditNotice kind="error" message={problemText(q.error)} onRetry={() => void q.fetchNextPage()} />}
      </>
    )
  }
  return (
    <>
      <AuditFilters value={filters} onChange={setFilters} />
      {body}
    </>
  )
}

/** Settings, Audit (platform admins, when audit.page.enabled is on): what happened in Tapas, newest first. */
export function AdminAudit() {
  const info = useServerInfo()
  const me = useMe()
  const admin = useIsAdmin()
  let body: ReactNode
  if (info.isPending || me.isPending) body = <div className="muted">Loading</div>
  else if (info.isError) body = <AuditNotice kind="error" message={problemText(info.error)} onRetry={() => void info.refetch()} />
  else if (!info.data.audit) body = <AuditNotice kind="off" />
  else if (!admin) body = <AuditNotice kind="refused" message="Only platform admins can read the audit log." />
  else body = <Events />
  return (
    <SettingsPage label="Audit" intro="What happened in Tapas, newest first: who did what to which object, and whether it was allowed.">
      {body}
    </SettingsPage>
  )
}
