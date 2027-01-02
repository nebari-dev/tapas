import { useSearchParams } from 'react-router'
import type { GapReportView } from '../../../api'
import { Banner } from '../../../components/Banner'
import { Button } from '../../../components/Button'
import { EmptyState } from '../../../components/EmptyState'
import { SearchBox } from '../../../components/SearchBox'
import { Select } from '../../../components/Select'
import { problemText } from '../../../lib/http'
import { kindOf } from '../../gaps/copy'
import { useAllGapReports } from '../../gaps/queries'
import { ReportTable } from '../../gaps/ReportTable'
import { SettingsPage } from '../SettingsPage'

/** The most reports the server lists (MaxListAll in internal/gateway/gaps). */
const MAX_LISTED = 500

const KINDS = ['bug', 'feature']
const ISSUES = ['any', 'open', 'closed', 'none']

const issueOf = (r: GapReportView) => (!r.issue ? 'none' : r.issue.state === 'closed' ? 'closed' : 'open')

/**
 * Admin, Feedback: every bug and feature request people sent. The filters
 * work on the list already here, because the server records each list of
 * every report in the audit log, and are kept in the page's address, so Back
 * from a report returns to the same list. Only open issues are listed until
 * another filter is picked, or every report while none was filed as an issue
 * (no repository is set up).
 */
export function AdminGapReports() {
  const reports = useAllGapReports(true)
  const [params, setParams] = useSearchParams()
  const oneOf = (name: string, known: string[]) => known.find((k) => k === params.get(name)) ?? ''
  const query = params.get('q') ?? ''
  const kind = oneOf('kind', KINDS)
  const set = (name: string, value: string) =>
    setParams(
      (p) => {
        if (value) p.set(name, value)
        else p.delete(name)
        return p
      },
      { replace: true },
    )

  const all = reports.data ?? []
  const issue = oneOf('issue', ISSUES) || (all.some((r) => r.issue) ? 'open' : 'any')
  const asked = query.trim().toLowerCase()
  const shown = all.filter(
    (r) =>
      (!kind || kindOf(r.kind) === kind) &&
      (issue === 'any' || issueOf(r) === issue) &&
      [r.title, r.reporter?.displayName, r.reporter?.username].some((s) => s?.toLowerCase().includes(asked)),
  )
  const filtered = !!(asked || kind || issue !== 'any')
  const total = `${all.length} ${all.length === 1 ? 'item' : 'items'}`

  return (
    <SettingsPage
      label="Feedback"
      intro="The bugs and feature requests people sent with Report a gap, newest first. Opening this list, or a report someone else sent, is recorded in the audit log."
    >
      {reports.isError ? (
        <Banner tone="err" title={problemText(reports.error)} />
      ) : reports.isPending ? (
        <div className="muted">Loading</div>
      ) : all.length === 0 ? (
        <EmptyState title="No feedback yet" body="Bugs and feature requests people send from the chat show here." />
      ) : (
        <>
          {all.length >= MAX_LISTED && <Banner tone="info" title={`Only the newest ${MAX_LISTED} items are listed.`} />}
          <div className="page-bar gap-bar">
            <p role="status">{filtered ? `${shown.length} of ${total}` : total}</p>
            <div className="page-tools">
              <Select aria-label="Kind" value={kind} onValueChange={(v) => set('kind', v)}>
                <option value="">All kinds</option>
                <option value="bug">Bugs</option>
                <option value="feature">Feature requests</option>
              </Select>
              <Select aria-label="Issue" value={issue} onValueChange={(v) => set('issue', v)}>
                <option value="any">Any issue</option>
                <option value="open">Open</option>
                <option value="closed">Closed</option>
                <option value="none">Not filed</option>
              </Select>
              <SearchBox label="Search feedback" value={query} onChange={(v) => set('q', v)} />
            </div>
          </div>
          {shown.length === 0 ? (
            <div className="wf-empty none">
              <h2>No feedback matches</h2>
              <p>Try another word, kind or issue.</p>
              <div className="wf-actions">
                <Button onClick={() => setParams({ issue: 'any' }, { replace: true })}>Clear filters</Button>
              </div>
            </div>
          ) : (
            <ReportTable reports={shown} caption="Feedback" everyone inAdmin />
          )}
        </>
      )}
    </SettingsPage>
  )
}
