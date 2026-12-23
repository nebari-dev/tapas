import { Link, useLocation } from 'react-router'
import type { GapReportView } from '../../api'
import { ADMIN_REPORTS, YOUR_FEEDBACK } from './BackLink'
import { day, KIND_LABEL, kindOf } from './copy'

/** The issue a report was filed as, and whether it is open or closed; none is what to say when there is no issue. */
function Issue({ issue, none }: { issue: GapReportView['issue']; none: string }) {
  if (!issue) return <span className="faint">{none}</span>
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
      <div className="atable-why muted">{issue.state === 'closed' ? 'Closed' : 'Open'}</div>
    </>
  )
}

/** Reports in a table, each leading to its page; everyone adds who sent each; inAdmin opens them under Admin's tabs, and remembers the list's filters, else they open in Settings; news is how many updates the person has not seen, by report. */
export function ReportTable({ reports, caption, everyone, inAdmin, news }: { reports: GapReportView[]; caption: string; everyone?: boolean; inAdmin?: boolean; news?: Map<string, number> }) {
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
                <Link to={`${inAdmin ? ADMIN_REPORTS : YOUR_FEEDBACK}/${encodeURIComponent(r.id)}`} state={inAdmin && search ? { list: search } : undefined}>
                  {r.title}
                </Link>
                {news?.has(r.id) && <span className="pill s-pending gap-new">{`${news.get(r.id)} new`}</span>}
              </th>
              {everyone && <td>{r.reporter?.displayName || r.reporter?.username || ''}</td>}
              <td>{KIND_LABEL[kindOf(r.kind)]}</td>
              <td>{day(r.createdAt)}</td>
              <td>
                <Issue issue={r.issue} none={everyone ? 'Not filed' : 'Not yet'} />
              </td>
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  )
}
