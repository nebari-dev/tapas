import { useEffect } from 'react'
import { Link, useParams } from 'react-router'
import type { GapUpdate } from '../../api'
import { Banner } from '../../components/Banner'
import { Card } from '../../components/Card'
import { problemText } from '../../lib/http'
import { day, FIELDS, KIND_LABEL, kindOf } from './copy'
import { useMe } from '../../lib/queries'
import { ADMIN_REPORTS, BackLink, REPORTS_AT, TITLE_AT, useListFilters, YOUR_FEEDBACK, type Place } from './BackLink'
import { useGapReport, useMarkGapSeen } from './queries'

/** One update of a report's issue, in words. */
function updateText(u: GapUpdate): string {
  switch (u.kind) {
    case 'closed':
      return u.text === 'not_planned' ? 'Closed as not planned' : 'Closed as completed'
    case 'reopened':
      return 'Reopened'
    case 'labels':
      return u.text ? `Labels: ${u.text}` : 'Labels removed'
    default:
      return u.text ?? ''
  }
}

/** What happened on the report's issue, oldest first. */
function Updates({ updates, as: Heading }: { updates: GapUpdate[]; as: 'h2' | 'h3' | 'h4' }) {
  if (updates.length === 0) return null
  return (
    <section className="section gap-updates" aria-labelledby="gap-updates-h">
      <div className="section-head">
        <Heading id="gap-updates-h">Updates</Heading>
      </div>
      <Card className="pad">
        <ol className="gap-msgs">
          {updates.map((u, i) => (
            <li key={i} className="gap-msg">
              <span className="gap-msg-who">
                {u.kind === 'comment' ? `${u.author || 'Someone'} commented` : 'On GitHub'}, {day(u.at)}
                {!u.seen && <span className="pill s-pending gap-new">New</span>}
              </span>
              <p className="gap-msg-text">{updateText(u)}</p>
            </li>
          ))}
        </ol>
      </Card>
    </section>
  )
}

/** The list a report leads back to: everyone's, as it was left, from Admin or from another person's report; in Settings, or for their own, the person's own. */
function ToList({ at, mine, list }: { at: Place; mine: boolean; list: string }) {
  return at === 'admin' || (at === 'page' && !mine) ? <BackLink to={ADMIN_REPORTS + list}>All feedback</BackLink> : <BackLink to={YOUR_FEEDBACK}>{at === 'settings' ? 'All your feedback' : 'Your feedback'}</BackLink>
}

/** One report, as its reporter wrote it: a page of its own, or inside Admin or Settings, whose title is above it. */
export function ReportPage({ at = 'page' }: { at?: Place }) {
  const list = useListFilters()
  const base = REPORTS_AT[at]
  const Title = TITLE_AT[at]
  const { id = '' } = useParams()
  const report = useGapReport(id)
  const r = report.data
  // The reporter has seen the updates once the page shows them; a
  // reviewer's visit marks nothing.
  const me = useMe().data
  const seen = useMarkGapSeen()
  const mine = !!r?.reporter && r.reporter.username === me?.username
  const unseen = (r?.updates ?? []).some((u) => !u.seen)
  useEffect(() => {
    if (mine && unseen) seen.mutate(id)
  }, [mine, unseen, id])
  const page = (
    <>
      {/* The person's own list until the report says whose it is. */}
      <ToList at={at} mine={mine || !me || !r?.reporter} list={list} />
      {at !== 'page' && report.isPending && <div className="muted">Loading</div>}
      {report.isError && (
        <div className="section">
          <Banner tone="err" title={problemText(report.error)} />
        </div>
      )}
      {r && (
        <>
          <div className="section-head page-head">
            <Title className="flush">{r.title}</Title>
          </div>
          <p className="sub">
            {KIND_LABEL[kindOf(r.kind)]}, sent {day(r.createdAt)}
            {r.reporter && ` by ${r.reporter.displayName || r.reporter.username}${r.reporter.email ? ` (${r.reporter.email})` : ''}`}
            {r.issue && (
              <>
                {', filed as '}
                {r.issue.url ? (
                  <a href={r.issue.url} target="_blank" rel="noreferrer">{`issue #${r.issue.number}`}</a>
                ) : (
                  `issue #${r.issue.number}`
                )}
              </>
            )}
          </p>
          <section className="section">
            <Card className="pad">
              <dl className="gap-fields">
                {FIELDS[kindOf(r.kind)]
                  .filter((f) => r[f.name])
                  .map((f) => (
                    <div key={f.name}>
                      <dt>{f.label}</dt>
                      <dd>{r[f.name]}</dd>
                    </div>
                  ))}
              </dl>
              {(r.chats ?? []).length > 0 && (
                <ul className="gap-chat-links">
                  {(r.chats ?? []).map((c) => (
                    <li key={c.id}>
                      <Link to={`${base}/${encodeURIComponent(r.id)}/chats/${encodeURIComponent(c.id)}`} state={list ? { list } : undefined}>{`${c.title}, ${c.messages} ${c.messages === 1 ? 'message' : 'messages'}`}</Link>
                    </li>
                  ))}
                </ul>
              )}
              {(r.files ?? []).length > 0 && (
                <div className="gap-shots">
                  {(r.files ?? []).map((f) => {
                    const src = `/api/gaps/${encodeURIComponent(r.id)}/files/${encodeURIComponent(f.id)}`
                    return (
                      <a key={f.id} href={src} target="_blank" rel="noreferrer">
                        <img src={src} alt={f.name} loading="lazy" />
                      </a>
                    )
                  })}
                </div>
              )}
            </Card>
          </section>
          <Updates updates={r.updates ?? []} as={({ page: 'h2', admin: 'h3', settings: 'h4' } as const)[at]} />
        </>
      )}
    </>
  )
  return at === 'page' ? (
    page
  ) : (
    <section className="section gap-inside" aria-label="Gap report">
      {page}
    </section>
  )
}
