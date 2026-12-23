import { Link, useLocation } from 'react-router'
import type { GapReportView } from '../../api'
import { ADMIN_REPORTS } from './BackLink'
import { day, KIND_LABEL, kindOf } from './copy'

/** The issue a report was filed as; state adds whether it is open or closed. */
function Issue({ issue, state }: { issue: GapReportView['issue']; state?: boolean }) {
  if (!issue) return <span className="faint">{state ? 'Not filed' : 'Not yet'}</span>
  const name = `Issue #${issue.number}`
  return (
    <>
      {issue.url ? (
        <a href={issue.url} target="_blank" rel="noreferrer">
          {name}
        </a>
      ) : (
        name
      )}
      {state && <div className="atable-why muted">{issue.state === 'closed' ? 'Closed' : 'Open'}</div>}
    </>
  )
}

/** Reports in a table, each leading to its page; everyone adds who sent each and whether its issue is still open; inAdmin opens them under Admin's tabs, and remembers the list's filters. */
export function ReportTable({ reports, caption, everyone, inAdmin }: { reports: GapReportView[]; caption: string; everyone?: boolean; inAdmin?: boolean }) {
  const { search } = useLocation()
  return (
    <div className="card atable-wrap">
      <table className="atable">
        <caption className="sr-only">{caption}</caption>
        <thead>
          <tr>
            <th scope="col">Report</th>
            {everyone && <th scope="col">From</th>}
            <th scope="col">Kind</th>
            <th scope="col">Sent</th>
            <th scope="col">Issue</th>
          </tr>
        </thead>
        <tbody>
          {reports.map((r) => (
            <tr key={r.id}>
              <th scope="row">
                <Link to={`${inAdmin ? ADMIN_REPORTS : '/reports'}/${encodeURIComponent(r.id)}`} state={inAdmin && search ? { list: search } : undefined}>
                  {r.title}
                </Link>
              </th>
              {everyone && <td>{r.reporter?.displayName || r.reporter?.username || ''}</td>}
              <td>{KIND_LABEL[kindOf(r.kind)]}</td>
              <td>{day(r.createdAt)}</td>
              <td>
                <Issue issue={r.issue} state={everyone} />
              </td>
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  )
}
