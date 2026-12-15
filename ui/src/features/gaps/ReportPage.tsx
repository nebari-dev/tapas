import { Link, useParams } from 'react-router'
import { Banner } from '../../components/Banner'
import { Card } from '../../components/Card'
import { problemText } from '../../lib/http'
import { day, FIELDS, KIND_LABEL, kindOf } from './copy'
import { useGapReport } from './queries'

/** One report the person sent, as they wrote it. */
export function ReportPage() {
  const { id = '' } = useParams()
  const report = useGapReport(id)
  const r = report.data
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
        </>
      )}
    </>
  )
}
