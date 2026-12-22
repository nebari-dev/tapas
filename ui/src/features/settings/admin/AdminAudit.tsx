import { useCombobox } from 'downshift'
import { ChevronRight } from 'lucide-react'
import { Fragment, useEffect, useId, useMemo, useState, type FocusEvent, type KeyboardEvent, type ReactNode } from 'react'
import type { AuditAccess, AuditLogEvent, AuditLogPage, DirectoryPerson } from '../../../api'
import { Banner } from '../../../components/Banner'
import { Button } from '../../../components/Button'
import { Card } from '../../../components/Card'
import { EmptyState } from '../../../components/EmptyState'
import { Segmented } from '../../../components/Segmented'
import { ApiError, problemText } from '../../../lib/http'
import { useDirectory, useMe, useServerInfo } from '../../../lib/queries'
import { SettingsPage } from '../SettingsPage'
import { bytes } from './format'
import { useAuditAccess, useAuditEvents, useIsAdmin, type AuditQuery } from './queries'

/** What the filters hold as the person typed them: From and To are calendar days (YYYY-MM-DD). */
export interface Filters {
  app: string
  action: string
  person: string
  objectKind: string
  objectId: string
  result: '' | 'allowed' | 'refused'
  from: string
  to: string
}

const NO_FILTERS: Filters = { app: '', action: '', person: '', objectKind: '', objectId: '', result: '', from: '', to: '' }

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
    app: f.app,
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
        <TextFilter label="App" value={value.app} onCommit={set('app')} placeholder="tapas" hint="The application it happened in. Matches exactly, such as tapas." />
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

/** A number the event has, 0 included; nothing when it has none. */
const number = (n: number | undefined, show: (n: number) => string = (v) => v.toLocaleString()) => (n === undefined ? undefined : show(n))

/**
 * One event: a line, and a button that opens what else is known about it.
 * conflict: another listed event has its app and ID and other contents (two
 * versions of one event); showApp: the list holds more than Tapas's events.
 */
export function AuditRow({ event: e, conflict = false, showApp = false }: { event: AuditLogEvent; conflict?: boolean; showApp?: boolean }) {
  const [open, setOpen] = useState(false)
  const id = useId()
  const label = objectLabel(e.object)
  const columns = showApp ? 7 : 6
  const rows: [string, ReactNode][] = [
    ['Conflict', conflict ? 'Another version of this event, with the same ID and other contents, is also listed. Compare the two.' : undefined],
    ['App', e.app],
    ['Who', who(e)],
    ['Subject', e.actor.subject],
    ['How', how(e)],
    ['Object', `${e.object.kind}${label !== e.object.kind ? ` ${label}` : ''}`],
    ['Object ID', e.object.name ? e.object.id : undefined],
    ['Owner', e.object.ownerName],
    ['Owner subject', e.object.ownerSubject],
    ['Operation', e.operation && <span className="mono">{e.operation}</span>],
    ['Result', e.result === 'refused' ? 'Refused' : 'Allowed'],
    ['Outcome', e.outcome && <span className="mono">{e.outcome}</span>],
    ['Count', number(e.count)],
    ['Size', number(e.bytes, bytes)],
    ['Address', e.sourceIp && <span className="mono">{e.sourceIp}</span>],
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
        {showApp && <td className="mono aud-keep">{e.app}</td>}
        <td className="aud-break">{who(e)}</td>
        <td className="aud-keep">
          <span className="mono">{e.action}</span>
          {conflict && <span className="chip warn aud-conflict">Conflict</span>}
        </td>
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
          <td colSpan={columns}>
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

/**
 * Which events have another version among those loaded: the same app and ID.
 * The API marks two versions on one page; this also marks them across the
 * pages loaded so far, which never repeat an event.
 */
export function conflicts(items: AuditLogEvent[]): boolean[] {
  const key = (e: AuditLogEvent) => `${e.app}\u0000${e.id}`
  const seen = new Map<string, number>()
  for (const e of items) seen.set(key(e), (seen.get(key(e)) ?? 0) + 1)
  return items.map((e) => !!e.conflict || (seen.get(key(e)) ?? 0) > 1)
}

/**
 * The events so far, and the way to older ones: onMore is given while there
 * may be older events. lastEmpty: the last page found none, and searchedTo is
 * how far back that search got.
 */
export function AuditTable({
  items,
  onMore,
  loadingMore,
  lastEmpty = false,
  searchedTo,
  showApp = false,
}: {
  items: AuditLogEvent[]
  onMore?: () => void
  loadingMore?: boolean
  lastEmpty?: boolean
  searchedTo?: string
  showApp?: boolean
}) {
  const marked = useMemo(() => conflicts(items), [items])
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
              {showApp && <th scope="col">App</th>}
              <th scope="col">Who</th>
              <th scope="col">Action</th>
              <th scope="col">Object</th>
              <th scope="col">Result</th>
            </tr>
          </thead>
          <tbody>
            {/* Two versions of one event share an ID, so the key is the place in the list, which only grows. */}
            {items.map((e, i) => (
              <AuditRow key={`${i}:${e.app}:${e.id}`} event={e} conflict={marked[i]} showApp={showApp} />
            ))}
          </tbody>
        </table>
      </div>
      {onMore && <More onMore={onMore} loading={loadingMore} keepLooking={lastEmpty} searchedTo={searchedTo} found />}
    </>
  )
}

/**
 * The way to older events. keepLooking: the last page came back empty but the
 * search has not reached the end (every application's events are read a window
 * of time at a time), so it offers to keep looking, and says how far it got.
 */
function More({ onMore, loading, keepLooking, searchedTo, found }: { onMore: () => void; loading?: boolean; keepLooking: boolean; searchedTo?: string; found: boolean }) {
  return (
    <div className="aud-more">
      {searchedTo && <p className="muted small">{`Searched back to ${when(searchedTo)}.${found ? '' : ' Nothing found yet.'}`}</p>}
      <Button onClick={onMore} disabled={loading}>
        {loading ? 'Loading more' : keepLooking ? 'Keep looking' : 'Show more'}
      </Button>
    </div>
  )
}

/** The title of a failed read, by its status. The text under it is the server's own (internal/reasons). */
function failedTitle(err: unknown): string {
  switch (err instanceof ApiError ? err.status : 0) {
    case 403:
      return 'You cannot read these events'
    case 504:
      return 'The search took too long'
    case 502:
      return 'The audit log cannot be reached'
    default:
      return 'The events could not be loaded'
  }
}

/** Why an admin sees Tapas's own events and not every application's (GET /api/audit/events notice). */
const FALLBACK: Record<NonNullable<AuditLogPage['notice']>, string> = {
  not_auditor: "The audit log does not admit you as an auditor, so other applications' events are not shown. As a platform admin you still see Tapas's own.",
  sign_in_again: "Tapas needs you to sign in again before it can read other applications' events for you. Sign out, sign in, and open Admin > Audit again.",
  route_timeout: 'The audit log did not answer in time. Try again, or choose a shorter time range.',
  route_unavailable: 'The audit log cannot be read right now. Try again in a few minutes. If it keeps failing, tell the person who runs this platform.',
}

type Refusal = Exclude<AuditAccess['reason'], 'admin' | 'admitted'>

/** Why the page is not for this person (GET /api/audit/access reason), when they open it by its address. */
const REFUSED: Record<Refusal, { title: string; body: string; retry?: boolean }> = {
  not_admitted: {
    title: 'Not allowed',
    body: 'Audit events are for platform admins and auditors. To read them, ask the person who runs this platform to add you to the auditors group.',
  },
  sign_in_again: {
    title: 'Sign out and in again',
    body: 'Tapas needs you to sign in again before it can check whether you may read audit events. Sign out, sign in, and open Admin > Audit again.',
  },
  route_unavailable: {
    title: 'The audit log cannot be reached',
    body: 'Tapas could not ask the audit log whether you may read it. Try again in a few minutes. If it keeps failing, tell the person who runs this platform.',
    retry: true,
  },
}

const tryAgain = (onRetry?: () => void) =>
  onRetry && (
    <Button size="sm" onClick={onRetry}>
      Try again
    </Button>
  )

export type AuditNoticeProps =
  /** The page is off on this platform. */
  | { kind: 'off' }
  /** The person may not open the page, and why. */
  | { kind: 'access'; reason: Refusal; onRetry?: () => void }
  /** A read failed: a 403 (not an auditor, or sign in again), a 504 (the search timed out), a 502 (the audit log is unavailable), or another error. */
  | { kind: 'error'; error: unknown; onRetry?: () => void }
  /** Where the list was read, and, for every application's events, Tapas's own that are not in it yet. */
  | { kind: 'source'; page: Pick<AuditLogPage, 'source' | 'notice' | 'pending' | 'oldestPending' | 'setAside'>; onRetry?: () => void }

/** What a reader needs to know about the list: why it is not there, where it was read, and what it is missing. */
export function AuditNotice(props: AuditNoticeProps) {
  switch (props.kind) {
    case 'off':
      return (
        <Banner tone="info" title="The audit page is off">
          An admin turns it on with <code>config.audit.page.enabled: true</code>.
        </Banner>
      )
    case 'access': {
      const r = REFUSED[props.reason]
      return (
        <Banner tone={props.reason === 'not_admitted' ? 'info' : 'warn'} title={r.title} actions={r.retry && tryAgain(props.onRetry)}>
          {r.body}
        </Banner>
      )
    }
    case 'error':
      return (
        <Banner tone="err" title={failedTitle(props.error)} actions={tryAgain(props.onRetry)}>
          {problemText(props.error)}
        </Banner>
      )
    case 'source': {
      const { source, notice, pending, oldestPending, setAside } = props.page
      if (source === 'tapas') {
        if (!notice) return null
        return (
          <Banner tone={notice === 'not_auditor' ? 'info' : 'warn'} title="Only Tapas's own events" actions={notice === 'route_timeout' || notice === 'route_unavailable' ? tryAgain(props.onRetry) : undefined}>
            {FALLBACK[notice]}
          </Banner>
        )
      }
      return (
        <div className="aud-notices">
          <p className="muted small">Every application's events, read from the audit log.</p>
          {!!pending && (
            <Banner tone="info" title={`${pending.toLocaleString()} of Tapas's events ${pending === 1 ? 'is' : 'are'} not in the audit log yet`}>
              {oldestPending && `The oldest is from ${when(oldestPending)}. `}
              They show here once the audit log has them.
            </Banner>
          )}
          {!!setAside && (
            <Banner tone="warn" title={`The audit log did not take ${setAside.toLocaleString()} of Tapas's events`}>
              They are not listed here. They wait for an operator, who can retry or discard them with <code>javo audit set-aside</code>.
            </Banner>
          )}
        </div>
      )
    }
  }
}

function Events() {
  const [filters, setFilters] = useState<Filters>(NO_FILTERS)
  const bad = rangeError(filters)
  const q = useAuditEvents(queryOf(filters), !bad)
  const pages = q.data?.pages
  const items = useMemo(() => pages?.flatMap((p) => p.items ?? []), [pages])
  // Every page of one list comes from where the first was read: its cursor goes on only there.
  const first = pages?.[0]
  const last = pages?.at(-1)
  const more = q.hasNextPage && !q.isFetchNextPageError ? () => void q.fetchNextPage() : undefined
  // The last page found nothing and there may be more: say how far the search got.
  const lastEmpty = !!more && !last?.items?.length
  const searchedTo = lastEmpty ? last?.searchedTo : undefined
  let body: ReactNode
  if (bad) body = null
  else if (q.isError && !q.data) body = <AuditNotice kind="error" error={q.error} onRetry={() => void q.refetch()} />
  else if (!items) body = <div className="muted">Loading events</div>
  else if (items.length === 0 && !q.hasNextPage) {
    body = hasFilters(filters) ? (
      <EmptyState title="No events match these filters" body="Check the spelling: filters match exactly. Or widen the dates, or clear a filter." />
    ) : (
      <EmptyState title="No events yet" body="Applications write an event when someone changes something. They show here, newest first." />
    )
  } else {
    body = (
      <>
        {items.length > 0 && <AuditTable items={items} onMore={more} loadingMore={q.isFetchingNextPage} lastEmpty={lastEmpty} searchedTo={searchedTo} showApp={first?.source === 'platform'} />}
        {items.length === 0 && more && <More onMore={more} loading={q.isFetchingNextPage} keepLooking searchedTo={searchedTo} found={false} />}
        {q.isFetchNextPageError && <AuditNotice kind="error" error={q.error} onRetry={() => void q.fetchNextPage()} />}
      </>
    )
  }
  return (
    <>
      <AuditFilters value={filters} onChange={setFilters} />
      {first && !bad && <AuditNotice kind="source" page={first} onRetry={() => void q.refetch()} />}
      {body}
    </>
  )
}

/** Whether this person may read the events, and if not, why; a platform admin always may. */
function Access({ children }: { children: ReactNode }) {
  const admin = useIsAdmin()
  const access = useAuditAccess()
  if (admin || access.data?.show) return children
  if (access.isError) return <AuditNotice kind="error" error={access.error} onRetry={() => void access.refetch()} />
  if (!access.data) return <div className="muted">Loading</div>
  return <AuditNotice kind="access" reason={access.data.reason as Refusal} onRetry={() => void access.refetch()} />
}

/**
 * Admin, Audit (when audit.page.enabled is on): audit events, newest first.
 * For platform admins, and for whoever the audit route admits (the auditors):
 * every application's events where the audit route can be read, otherwise Tapas's own.
 */
export function AdminAudit() {
  const info = useServerInfo()
  const me = useMe()
  let body: ReactNode
  if (info.isPending || me.isPending) body = <div className="muted">Loading</div>
  else if (info.isError) body = <AuditNotice kind="error" error={info.error} onRetry={() => void info.refetch()} />
  else if (!info.data.audit) body = <AuditNotice kind="off" />
  else
    body = (
      <Access>
        <Events />
      </Access>
    )
  return (
    <SettingsPage label="Audit" intro="Who did what, newest first: the action, the object it was done to, and whether it was allowed.">
      {body}
    </SettingsPage>
  )
}
