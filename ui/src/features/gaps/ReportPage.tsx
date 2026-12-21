import { useEffect } from 'react'
import { Link, useParams } from 'react-router'
import type { GapUpdate } from '../../api'
import { Banner } from '../../components/Banner'
import { Card } from '../../components/Card'
import { problemText } from '../../lib/http'
import { day, FIELDS, KIND_LABEL, kindOf } from './copy'
import { useMe } from '../../lib/queries'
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
function Updates({ updates }: { updates: GapUpdate[] }) {
  if (updates.length === 0) return null
  return (
    <section className="section gap-updates" aria-labelledby="gap-updates-h">
      <div className="section-head">
        <h2 id="gap-updates-h">Updates</h2>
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

/** One report the person sent, as they wrote it. */
export function ReportPage() {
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
  return (
    <>
      <p className="small">
        <Link to="/reports">Your reports</Link>
      </p>
      {report.isError && (
        <div className="section">
          <Banner tone="err" title={problemText(report.error)} />
        </div>
      )}
      {r && (
        <>
          <div className="section-head page-head">
            <h1 className="flush">{r.title}</h1>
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
                      <Link to={`/reports/${encodeURIComponent(r.id)}/chats/${encodeURIComponent(c.id)}`}>{`${c.title}, ${c.messages} ${c.messages === 1 ? 'message' : 'messages'}`}</Link>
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
          <Updates updates={r.updates ?? []} />
        </>
      )}
    </>
  )
}
